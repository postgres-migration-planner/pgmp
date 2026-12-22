package diff

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/go-cmp/cmp"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

type materializedViewDiff struct {
	oldAndNew[schema.MaterializedView]
	privilegesDiff listDiff[schema.TablePrivilege, privilegeDiff]
}

func buildMaterializedViewDiff(
	deletedTablesByName map[string]schema.Table,
	tableDiffsByName map[string]tableDiff,
	old, new schema.MaterializedView) (materializedViewDiff, bool, error) {
	// Assuming the materialized view's outputted columns do not change, there are few situations where the materialized view
	// needs to be totally recreated (delete then re-add):
	//- One of its dependent columns is deleted then added. As in, a column that it depends on in the old and new is recreated.
	//- Same as above but for the table itself.
	//- "Outputted" columns of the materialized view change (remove or type altered)
	//
	// It does not need to be recreated in the following situations:
	// - The recreated column/table is only just becoming a dependency: In this case, it can rely on being altered.
	// --> A column "foobar" is added to the table, and "foobar" is being added to the materialized view.
	// - The recreated column/table is no longer a dependency: In this case, it can rely on being altered.
	// --> A column "foobar" is removed to the table, and "foobar" is being removed from the materialized view.
	//
	// For now, we will go with the simplest behavior and always recreate the materialized view if a dependent column/table,
	// and that column/table is deleted/recreated. In part, this is because we cannot depend on individual column
	// changes...all added and removes columns are combined into the same SQL vertex.
	// - See https://github.com/postgres-migration-planner/pgmp/issues/135#issuecomment-2357382217 for details.
	// - For some table X, it is currently not possible to create a SQL statement outside the table sql generator
	// that comes before a column Y's delete statement but after a column Z's add statement.
	for _, t := range old.TableDependencies {
		if !t.Kind.IsTable() {
			// A materialized view reads other views and materialized views too, but only a table's
			// columns are modelled per column, and a non-table dependency's recreation is not
			// cascaded yet.
			continue
		}
		if _, ok := deletedTablesByName[t.GetName()]; ok {
			// Recreate if a dependent table was deleted (or recreated).
			return materializedViewDiff{}, true, nil
		}
		// It's possible a dependent column was deleted (or recreated).
		td, ok := tableDiffsByName[t.GetName()]
		if !ok {
			return materializedViewDiff{}, false, fmt.Errorf("processing materialized view table dependencies: expected a table diff to exist for %q. have=\n%s", t.GetName(),
				slices.Sorted(maps.Keys(tableDiffsByName)),
			)
		}
		deletedColumnsByName := buildSchemaObjByNameMap(td.columnsDiff.deletes)
		retypedColumnsByName := retypedColumnNames(td)
		for _, c := range t.Columns {
			if _, ok := deletedColumnsByName[c]; ok {
				// Recreate if a dependent column was deleted (or recreated).
				return materializedViewDiff{}, true, nil
			}
			if retypedColumnsByName[c] {
				// PostgreSQL refuses to change the type or collation of a column a materialized view
				// reads.
				return materializedViewDiff{}, true, nil
			}
		}
	}

	privilegesDiff, err := diffLists(
		old.Privileges,
		new.Privileges,
		func(old, new schema.TablePrivilege, _, _ int) (privilegeDiff, bool, error) {
			// Recreate the privilege if IsGrantable changes
			recreate := old.IsGrantable != new.IsGrantable
			return privilegeDiff{oldAndNew[schema.TablePrivilege]{old: old, new: new}}, recreate, nil
		},
	)
	if err != nil {
		return materializedViewDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
	}

	// Recreate if the materialized view SQL generator cannot alter the materialized view.
	d := materializedViewDiff{
		oldAndNew:      oldAndNew[schema.MaterializedView]{old: old, new: new},
		privilegesDiff: privilegesDiff,
	}
	if _, err := newMaterializedViewSQLVertexGenerator(nil, "").Alter(d); err != nil {
		if errors.Is(err, ErrNotImplemented) {
			// The SQL generator cannot alter the materialized view, so add and delete it.
			return materializedViewDiff{}, true, nil
		}
		return materializedViewDiff{}, false, fmt.Errorf("generating materialized view alter statements: %w", err)
	}
	return d, false, nil
}

type materializedViewSQLGenerator struct {
	// defaultPrivileges are the new schema's default privileges; they are part of the ACL a
	// newly created materialized view comes out of CREATE with.
	defaultPrivileges []schema.DefaultPrivilege
	// applyingRole is the role the plan runs as; a default privilege scoped to another role
	// does not affect a materialized view the plan creates.
	applyingRole string
}

func newMaterializedViewSQLVertexGenerator(
	defaultPrivileges []schema.DefaultPrivilege,
	applyingRole string,
) sqlVertexGenerator[schema.MaterializedView, materializedViewDiff] {
	return &materializedViewSQLGenerator{defaultPrivileges: defaultPrivileges, applyingRole: applyingRole}
}

func (mvsg *materializedViewSQLGenerator) Add(mv schema.MaterializedView) (partialSQLGraph, error) {
	materializedViewSb := strings.Builder{}
	materializedViewSb.WriteString(fmt.Sprintf("CREATE MATERIALIZED VIEW %s", mv.GetFQEscapedName()))
	if len(mv.Options) > 0 {
		materializedViewSb.WriteString(fmt.Sprintf(" WITH (%s)", buildTableOptionsClause(mv.Options)))
	}
	if len(mv.Tablespace) > 0 {
		materializedViewSb.WriteString(fmt.Sprintf(" TABLESPACE %s", schema.EscapeIdentifier(mv.Tablespace)))
	}
	materializedViewSb.WriteString(" AS\n")
	// pg_get_viewdef() may include a trailing semicolon in the view definition. Strip it so
	// that WITH NO DATA is part of the same CREATE MATERIALIZED VIEW statement.
	materializedViewSb.WriteString(strings.TrimRight(mv.ViewDefinition, "; \n\t"))
	// Prevent the materialized view's stored query from being executed during schema
	// reconstruction. Without WITH NO DATA, Postgres defaults to WITH DATA, which populates
	// the view by running the query with the current connection's privileges. A low-privileged
	// user could exploit this by planting a materialized view whose body escalates privileges.
	materializedViewSb.WriteString("\nWITH NO DATA")

	addVertexId := buildMaterializedViewVertexId(mv.SchemaQualifiedName, diffTypeAddAlter)

	var deps []dependency

	// Run after re-create (if recreated).
	deps = append(deps, mustRun(addVertexId).after(buildMaterializedViewVertexId(mv.SchemaQualifiedName, diffTypeDelete)))

	// Run after any dependent tables are added/altered.
	for _, t := range mv.TableDependencies {
		deps = append(deps, mustRun(addVertexId).after(buildDependencyVertexId(t, diffTypeDelete)))
		deps = append(deps, mustRun(addVertexId).after(buildDependencyVertexId(t, diffTypeAddAlter)))
	}
	// Run after the functions the definition calls exist.
	for _, f := range mv.DependsOnFunctions {
		deps = append(deps, mustRun(addVertexId).after(buildFunctionVertexId(f, diffTypeAddAlter)))
	}

	stmts := []Statement{{
		DDL:         materializedViewSb.String(),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}}
	if mv.IsPopulated {
		// The view holds data in the target schema, and the CREATE above deliberately left it
		// empty. Populate it in the same plan so it comes back in the state it had. REFRESH runs
		// before ownership moves to mv.Owner: the plan's applying role owns the new view at this
		// point, so it can read the relations the query reads. Not CONCURRENTLY: PostgreSQL refuses
		// that for a materialized view that is not already populated.
		stmts = append(stmts, Statement{
			DDL:         fmt.Sprintf("REFRESH MATERIALIZED VIEW %s", mv.GetFQEscapedName()),
			Timeout:     statementTimeoutMaterializedViewRefresh,
			LockTimeout: lockTimeoutDefault,
		})
	}
	privilegeStmts, err := exactPrivilegeStatements(
		newPrivilegeSQLVertexGenerator(mv.SchemaQualifiedName),
		mv.Privileges,
		createTimePrivileges(mvsg.defaultPrivileges, mvsg.applyingRole, "TABLES", mv.SchemaName),
	)
	if err != nil {
		return partialSQLGraph{}, fmt.Errorf("generating materialized view privilege statements: %w", err)
	}
	// Remove hazards from statements since the materialized view is brand new
	stmts = append(stmts, privilegeStmts...)
	stmts = append(stmts, ownerDDLForAdd(ownershipTarget("MATERIALIZED VIEW", mv.SchemaQualifiedName), mv.Owner)...)
	stmts = append(stmts, commentDDLForAdd(commentTargetMaterializedView(mv.SchemaQualifiedName), mv.Description)...)
	stmts = append(stmts, viewColumnCommentDDLForAdd(mv.SchemaQualifiedName, mv.Columns)...)

	return partialSQLGraph{
		vertices: []sqlVertex{{
			id:         addVertexId,
			priority:   sqlPrioritySooner,
			statements: stmts,
		}},
		dependencies: deps,
	}, nil
}

func (mvsg *materializedViewSQLGenerator) Delete(mv schema.MaterializedView) (partialSQLGraph, error) {
	deleteVertexId := buildMaterializedViewVertexId(mv.SchemaQualifiedName, diffTypeDelete)

	// Run before any dependent tables are deleted or added/altered.
	var deps []dependency
	for _, t := range mv.TableDependencies {
		deps = append(deps, mustRun(deleteVertexId).before(buildDependencyVertexId(t, diffTypeDelete)))
		deps = append(deps, mustRun(deleteVertexId).before(buildDependencyVertexId(t, diffTypeAddAlter)))
	}
	// Run before the functions the definition calls are dropped.
	for _, f := range mv.DependsOnFunctions {
		deps = append(deps, mustRun(deleteVertexId).before(buildFunctionVertexId(f, diffTypeDelete)))
	}

	return partialSQLGraph{
		vertices: []sqlVertex{{
			id:       deleteVertexId,
			priority: sqlPriorityLater,
			statements: []Statement{{
				DDL:         fmt.Sprintf("DROP MATERIALIZED VIEW %s", mv.GetFQEscapedName()),
				Timeout:     statementTimeoutDefault,
				LockTimeout: lockTimeoutDefault,
			}},
		}},
		dependencies: deps,
	}, nil
}

func (mvsg *materializedViewSQLGenerator) Alter(mvd materializedViewDiff) (partialSQLGraph, error) {
	// Mask Description and Owner (altered via explicit statements below), Privileges (handled
	// by the privilege generator below) and the output columns (they follow from the definition;
	// their comments are altered below).
	//
	// The definition is compared through its canonical form; see
	// viewSQLGenerator.Alter.
	oldCopy := mvd.old
	oldCopy.Description = mvd.new.Description
	oldCopy.Owner = mvd.new.Owner
	oldCopy.Privileges = nil
	oldCopy.Columns = nil
	maskViewDefinition(&oldCopy.ViewDefinition, &oldCopy.ViewDefinitionCanonical)
	newCopy := mvd.new
	newCopy.Privileges = nil
	newCopy.Columns = nil
	maskViewDefinition(&newCopy.ViewDefinition, &newCopy.ViewDefinitionCanonical)
	if !cmp.Equal(oldCopy, newCopy) {
		// In the initial MVP, we don't support altering anything other than the comment, the owner
		// and the grants.
		return partialSQLGraph{}, ErrNotImplemented
	}

	privilegesPartialGraph, err := generatePartialGraph(newPrivilegeSQLVertexGenerator(mvd.new.SchemaQualifiedName), mvd.privilegesDiff)
	if err != nil {
		return partialSQLGraph{}, fmt.Errorf("resolving privilege sql: %w", err)
	}

	stmts := ownerDDLForAlter(ownershipTarget("MATERIALIZED VIEW", mvd.new.SchemaQualifiedName), mvd.old.Owner, mvd.new.Owner)
	stmts = append(stmts, commentDDLForAlter(commentTargetMaterializedView(mvd.new.SchemaQualifiedName), mvd.old.Description, mvd.new.Description)...)
	stmts = append(stmts, viewColumnCommentDDLForAlter(mvd.new.SchemaQualifiedName, mvd.old.Columns, mvd.new.Columns)...)
	if len(stmts) > 0 {
		privilegesPartialGraph.vertices = append(privilegesPartialGraph.vertices, sqlVertex{
			id:         buildMaterializedViewVertexId(mvd.new.SchemaQualifiedName, diffTypeAddAlter),
			priority:   sqlPrioritySooner,
			statements: stmts,
		})
	}
	return privilegesPartialGraph, nil
}

func buildMaterializedViewVertexId(n schema.SchemaQualifiedName, d diffType) sqlVertexId {
	return buildSchemaObjVertexId("materialized_view", n.GetFQEscapedName(), d)
}
