package diff

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/postgres-migration-planner/pgmp/internal/graph"
	"github.com/postgres-migration-planner/pgmp/internal/pgidentifier"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

const (
	maxPostgresIdentifierSize = 63

	statementTimeoutDefault = 3 * time.Second
	lockTimeoutDefault      = statementTimeoutDefault

	// statementTimeoutConcurrentIndexBuild is the statement timeout for index builds. It may take a while to build
	// the index. Since it doesn't take out locks, this shouldn't be a concern
	statementTimeoutConcurrentIndexBuild = 20 * time.Minute
	// statementTimeoutConcurrentIndexDrop is the statement timeout for concurrent index drops. This operation shouldn't
	// take out locks except when changing table metadata, but it may take a while to complete, so give it a long
	// timeout
	statementTimeoutConcurrentIndexDrop = 20 * time.Minute
	// statementTimeoutTableDrop is the statement timeout for table drops. It may a take a while to delete the data
	// Since the table is being dropped, locks shouldn't be a concern
	statementTimeoutTableDrop = 20 * time.Minute
	// statementTimeoutAnalyzeColumn is the statement timeout for analyzing the column of a table
	statementTimeoutAnalyzeColumn = 20 * time.Minute
	// statementTimeoutMaterializedViewRefresh is the statement timeout for populating a materialized
	// view. REFRESH runs the view's query over every row of its relations and may take a while. It
	// takes an ACCESS EXCLUSIVE lock on the view, so the lock timeout stays at the default.
	statementTimeoutMaterializedViewRefresh = 20 * time.Minute

	tmpObjNamePrefix = "pgmp_tmp"
)

var (
	// ErrColumnOrderingChanged is returned when the ordering of columns changes and column ordering is not ignored.
	// It is recommended to ignore column ordering changes to column order
	ErrColumnOrderingChanged = fmt.Errorf("column ordering changed: %w", ErrNotImplemented)

	migrationHazardIndexDroppedQueryPerf = MigrationHazard{
		Type: MigrationHazardTypeIndexDropped,
		Message: "Dropping this index means queries that use this index might perform worse because " +
			"they will no longer will be able to leverage it.",
	}
	migrationHazardIndexCreateAcquiresLock = MigrationHazard{
		Type:    MigrationHazardTypeAcquiresShareLock,
		Message: "Non-concurrent index creates will lock out writes to the table during the duration of the index build.",
	}
	migrationHazardIndexDroppedAcquiresLock = MigrationHazard{
		Type:    MigrationHazardTypeAcquiresAccessExclusiveLock,
		Message: "Index drops will lock out all accesses to the table. They should be fast.",
	}
	migrationHazardSequenceCannotTrackDependencies = MigrationHazard{
		Type:    MigrationHazardTypeHasUntrackableDependencies,
		Message: "This sequence has no owner, so it cannot be tracked. It may be in use by a table or function.",
	}
	migrationHazardExtensionDroppedCannotTrackDependencies = MigrationHazard{
		Type:    MigrationHazardTypeHasUntrackableDependencies,
		Message: "This extension may be in use by tables, indexes, functions, triggers, etc. This statement will be ran last, so this may be OK.",
	}
	migrationHazardExtensionAlteredVersionUpgraded = MigrationHazard{
		Type:    MigrationHazardTypeExtensionVersionUpgrade,
		Message: "This extension's version is being upgraded. Be sure the newer version is backwards compatible with your use case.",
	}
	migrationHazardNewColumnFullTableRewrite = MigrationHazard{
		Type:    MigrationHazardTypeAcquiresAccessExclusiveLock,
		Message: "Adding a new column with a volatile default value will result in a full table rewrite.",
	}
)

type oldAndNew[S any] struct {
	old S
	new S
}

func (o oldAndNew[S]) GetNew() S {
	return o.new
}

func (o oldAndNew[S]) GetOld() S {
	return o.old
}

type (
	namedSchemaDiff struct {
		oldAndNew[schema.NamedSchema]
		privilegesDiff listDiff[schema.Privilege, privilegeDiff]
	}

	defaultPrivilegeDiff struct {
		oldAndNew[schema.DefaultPrivilege]
	}

	enumDiff struct {
		oldAndNew[schema.Enum]
		privilegesDiff listDiff[schema.Privilege, privilegeDiff]
	}

	compositeTypeDiff struct {
		oldAndNew[schema.CompositeType]
		privilegesDiff listDiff[schema.Privilege, privilegeDiff]
	}

	domainDiff struct {
		oldAndNew[schema.Domain]
		privilegesDiff listDiff[schema.Privilege, privilegeDiff]
	}

	extensionDiff struct {
		oldAndNew[schema.Extension]
	}

	columnDiff struct {
		oldAndNew[schema.Column]
		oldOrdering int
		newOrdering int
	}

	checkConstraintDiff struct {
		oldAndNew[schema.CheckConstraint]
	}

	privilegeDiff struct {
		oldAndNew[schema.TablePrivilege]
	}

	columnPrivilegeDiff struct {
		oldAndNew[schema.ColumnPrivilege]
	}

	tableDiff struct {
		oldAndNew[schema.Table]
		columnsDiff          listDiff[schema.Column, columnDiff]
		checkConstraintDiff  listDiff[schema.CheckConstraint, checkConstraintDiff]
		policiesDiff         listDiff[schema.Policy, policyDiff]
		privilegesDiff       listDiff[schema.TablePrivilege, privilegeDiff]
		columnPrivilegesDiff listDiff[schema.ColumnPrivilege, columnPrivilegeDiff]
	}

	indexDiff struct {
		oldAndNew[schema.Index]
	}

	extendedStatisticsDiff struct {
		oldAndNew[schema.ExtendedStatistics]
	}

	foreignKeyConstraintDiff struct {
		oldAndNew[schema.ForeignKeyConstraint]
	}

	sequenceDiff struct {
		oldAndNew[schema.Sequence]
		privilegesDiff listDiff[schema.Privilege, privilegeDiff]
	}

	functionDiff struct {
		oldAndNew[schema.Function]
		privilegesDiff listDiff[schema.Privilege, privilegeDiff]
	}

	procedureDiff struct {
		oldAndNew[schema.Procedure]
		privilegesDiff listDiff[schema.Privilege, privilegeDiff]
	}
)

type schemaDiff struct {
	oldAndNew[schema.Schema]
	namedSchemaDiffs          listDiff[schema.NamedSchema, namedSchemaDiff]
	defaultPrivilegeDiffs     listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff]
	extensionDiffs            listDiff[schema.Extension, extensionDiff]
	enumDiffs                 listDiff[schema.Enum, enumDiff]
	compositeTypeDiffs        listDiff[schema.CompositeType, compositeTypeDiff]
	domainDiffs               listDiff[schema.Domain, domainDiff]
	tableDiffs                listDiff[schema.Table, tableDiff]
	indexDiffs                listDiff[schema.Index, indexDiff]
	extendedStatisticsDiffs   listDiff[schema.ExtendedStatistics, extendedStatisticsDiff]
	foreignKeyConstraintDiffs listDiff[schema.ForeignKeyConstraint, foreignKeyConstraintDiff]
	sequenceDiffs             listDiff[schema.Sequence, sequenceDiff]
	functionDiffs             listDiff[schema.Function, functionDiff]
	proceduresDiffs           listDiff[schema.Procedure, procedureDiff]
	triggerDiffs              listDiff[schema.Trigger, triggerDiff]
	viewDiff                  listDiff[schema.View, viewDiff]
	materializedViewDiffs     listDiff[schema.MaterializedView, materializedViewDiff]
	// functionDependentsRebinds are the policies and column defaults that call a function the
	// plan drops, taken out of their tables' diffs (see detachFunctionDependents).
	functionDependentsRebinds []functionDependentsRebind
}

// The procedure for DIFFING schemas and GENERATING/RESOLVING the SQL required to migrate the old schema to the new schema is
// described below:
//
// A schema follows a hierarchy: Schemas -> Tables -> Columns and Indexes
// Every level of the hierarchy can depend on other items at the same level (indexes depend on columns).
// A similar idea applies with constraints, including Foreign key constraints. Because constraints can have cross-table
// dependencies, they can be viewed at the same level as tables. This hierarchy becomes interwoven with partitions
//
// Diffing two sets of schema objects follows a common pattern:
// (DIFFING)
// 1. Diff two lists of schema objects (e.g., schemas, tables). An item is new if it's name is not present in the old list.
// An item is deleted if it's name is not present in the new list. Otherwise, an item might have been altered
// 2. For each potentially altered item, generate the diff between the old and new. This might involve diffing lists if they have
// nested items (recursing into step 1)
// (GENERATING/RESOLVING)
// 3. Generate the SQL required for the deleted items (ADDS), the new items, and the altered items.
// These items might have interwoven dependencies
// 4. Topologically sort the diffed items
//
// The diffing is handled by diffLists. Diffs lists takes two lists of schema objects identifies which are
// added, deleted, or potentially altered. If the items are potentially altered, it will pass the items
// to a callback which handles diffing the old and new versions. This callback might call into diff lists
// for items nested inside its hierarchy
//
// Generating the SQL for the resulting diff from the two lists of items is handled by the SQL(Vertex)Generators.
// Every schema object defines a SQL(Vertex)Generator. A SQL(Vertex)Generator generates the SQL required to add, delete,
// or alter a schema object. If altering a schema object, the SQL(Vertex)Generator is passed the diff generated by the callback in diffLists.
// The sqlGenerator just generates SQL, while the sqlVertexGenerator also defines dependencies that a schema object has
// on other schema objects

// buildSchemaDiff diffs two schemas. The views named in recreatedViews are dropped and created
// again even where they could be replaced in place (see generateMigrationStatements).
func buildSchemaDiff(old, new schema.Schema, recreatedViews map[string]bool) (schemaDiff, bool, error) {
	// Normalize the schemas, so we get a consistent ordering for statements.
	old = old.Normalize()
	new = new.Normalize()

	// The tool does not support partitioned tables (see the README): refuse them explicitly
	// instead of emitting a plan for a shape the project does not use and does not test.
	if err := refusePartitionedTables(old, new); err != nil {
		return schemaDiff{}, false, err
	}

	schemaDiffs, err := diffLists(
		old.NamedSchemas,
		new.NamedSchemas,
		func(old, new schema.NamedSchema, _, _ int) (namedSchemaDiff, bool, error) {
			privilegesDiff, err := buildPrivilegeDiffs(schemaPrivilegesOfOthers(old), schemaPrivilegesOfOthers(new))
			if err != nil {
				return namedSchemaDiff{}, false, fmt.Errorf("diffing schema privileges: %w", err)
			}

			return namedSchemaDiff{
				oldAndNew[schema.NamedSchema]{
					old: old,
					new: new,
				},
				privilegesDiff,
			}, false, nil
		})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing schemas: %w", err)
	}

	defaultPrivilegeDiffs, err := diffLists(
		old.DefaultPrivileges,
		new.DefaultPrivileges,
		func(old, new schema.DefaultPrivilege, _, _ int) (defaultPrivilegeDiff, bool, error) {
			// Re-create the privilege if its grant option changes: there is no ALTER for it.
			recreate := old.Effect != new.Effect
			return defaultPrivilegeDiff{oldAndNew[schema.DefaultPrivilege]{old: old, new: new}}, recreate, nil
		})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing default privileges: %w", err)
	}

	extensionDiffs, err := diffLists(
		old.Extensions,
		new.Extensions,
		func(old, new schema.Extension, _, _ int) (extensionDiff, bool, error) {
			return extensionDiff{
				oldAndNew[schema.Extension]{
					old: old,
					new: new,
				},
			}, false, nil
		})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing extensions: %w", err)
	}

	enumDiffs, err := diffLists(old.Enums, new.Enums, func(old, new schema.Enum, _, _ int) (enumDiff, bool, error) {
		privilegesDiff, err := buildPrivilegeDiffs(old.Privileges, new.Privileges)
		if err != nil {
			return enumDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
		}
		return enumDiff{
			oldAndNew: oldAndNew[schema.Enum]{
				old: old,
				new: new,
			},
			privilegesDiff: privilegesDiff,
		}, false, nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing enums: %w", err)
	}

	// domainsBeingRecreated tracks the domains whose base type or collation is changing.
	// Neither can be altered in place, so those domains are dropped and re-created, and every
	// function, procedure, or composite type whose signature/attributes are typed with one of
	// them must be re-created too: their definitions cannot change in place.
	domainsBeingRecreated, err := identifyDomainsToRecreate(old, new)
	if err != nil {
		return schemaDiff{}, false, err
	}
	domainDiffs, err := diffLists(old.Domains, new.Domains, func(old, new schema.Domain, _, _ int) (domainDiff, bool, error) {
		privilegesDiff, err := buildPrivilegeDiffs(old.Privileges, new.Privileges)
		if err != nil {
			return domainDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
		}
		return domainDiff{
			oldAndNew:      oldAndNew[schema.Domain]{old: old, new: new},
			privilegesDiff: privilegesDiff,
		}, domainsBeingRecreated[new.GetName()], nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing domains: %w", err)
	}

	// compositeTypesBeingRecreated tracks types whose attribute layout is changing in
	// another way than by attributes added at the end, including composite types that must be recreated because one of their
	// attribute types is being recreated. Functions and procedures that reference
	// any of these must be force-recreated so they pick up the new layout —
	// `CREATE OR REPLACE FUNCTION` cannot change a function's argument or return type.
	compositeTypesBeingRecreated, err := identifyCompositeTypesToRecreate(old.CompositeTypes, new.CompositeTypes, domainsBeingRecreated)
	if err != nil {
		return schemaDiff{}, false, err
	}
	compositeTypeDiffs, err := diffLists(old.CompositeTypes, new.CompositeTypes, func(old, new schema.CompositeType, _, _ int) (compositeTypeDiff, bool, error) {
		privilegesDiff, err := buildPrivilegeDiffs(old.Privileges, new.Privileges)
		if err != nil {
			return compositeTypeDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
		}
		return compositeTypeDiff{
			oldAndNew:      oldAndNew[schema.CompositeType]{old: old, new: new},
			privilegesDiff: privilegesDiff,
		}, compositeTypesBeingRecreated[new.GetName()], nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing composite types: %w", err)
	}

	tableDiffs, err := diffLists(old.Tables, new.Tables, buildTableDiff)
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing tables: %w", err)
	}

	addedTablesByName := buildSchemaObjByNameMap(tableDiffs.adds)
	deletedTablesByName := buildSchemaObjByNameMap(tableDiffs.deletes)
	tableDiffsByName := buildDiffByNameMap[schema.Table, tableDiff](tableDiffs.alters)

	fsg := newForeignKeyConstraintSQLVertexGenerator(oldAndNew[schema.Schema]{old: old, new: new}, tableDiffs)
	foreignKeyConstraintDiffs, err := diffLists(old.ForeignKeyConstraints, new.ForeignKeyConstraints, func(old, new schema.ForeignKeyConstraint, _, _ int) (foreignKeyConstraintDiff, bool, error) {
		return buildForeignKeyConstraintDiff(fsg, addedTablesByName, tableDiffsByName, old, new)
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing foreign key constraints: %w", err)
	}

	sequencesDiffs, err := diffLists(old.Sequences, new.Sequences, func(old, new schema.Sequence, oldIndex, newIndex int) (diff sequenceDiff, requiresRecreation bool, error error) {
		if old.IsIdentity != new.IsIdentity {
			return sequenceDiff{}, false, fmt.Errorf("changing whether a sequence belongs to an identity column: %w", ErrNotImplemented)
		}
		privilegesDiff, err := buildPrivilegeDiffs(old.Privileges, new.Privileges)
		if err != nil {
			return sequenceDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
		}
		seqDiff := sequenceDiff{
			oldAndNew[schema.Sequence]{
				old: old,
				new: new,
			},
			privilegesDiff,
		}
		if new.IsIdentity {
			// The identity column's declaration creates and drops the sequence; only its
			// privileges are planned.
			return seqDiff, false, nil
		}
		if new.Owner != nil && cmp.Equal(old.Owner, new.Owner) {
			if _, isOnNewTable := addedTablesByName[new.Owner.TableName.GetName()]; isOnNewTable {
				// Recreate the sequence if the owning table is recreated. This simplifies ownership changes, since we
				// don't need to change the owner to none and then change it back to the new owner
				// We could alternatively move this into the Alter block of the SequenceSQLVertexGenerator
				return sequenceDiff{}, true, nil
			}
		}
		return seqDiff, false, nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing sequences: %w", err)
	}

	functionDiffs, err := diffLists(old.Functions, new.Functions, func(old, new schema.Function, _, _ int) (functionDiff, bool, error) {
		// If the new function references a composite type whose attributes are being
		// recreated, or a domain whose base type is being re-created, the function must be
		// dropped and recreated alongside it (CREATE OR REPLACE cannot change a function's
		// argument or return type).
		if dependsOnAnyRecreatedType(new.DependsOnCompositeTypes, compositeTypesBeingRecreated) ||
			dependsOnAnyRecreatedDomain(new.DependsOnDomains, domainsBeingRecreated) {
			return functionDiff{
				oldAndNew[schema.Function]{old: old, new: new},
				listDiff[schema.Privilege, privilegeDiff]{},
			}, true, nil
		}
		// The identity arguments include neither the result type nor the parameters'
		// defaults, so two functions that differ only in these are matched as one
		// alterable object here. `CREATE OR REPLACE` can neither change a function's
		// result type nor remove a parameter's default (PostgreSQL raises SQLSTATE
		// 42P13), so such a change has to be a drop-and-recreate of the same signature.
		if old.ResultType != new.ResultType || new.ParameterDefaultCount < old.ParameterDefaultCount {
			return functionDiff{
				oldAndNew[schema.Function]{old: old, new: new},
				listDiff[schema.Privilege, privilegeDiff]{},
			}, true, nil
		}
		// A SQL-standard body (`BEGIN ATOMIC`) resolves the columns it reads at CREATE time and
		// PostgreSQL refuses to alter or drop such a column while the function exists. Re-create the
		// function around the change; the delete dependency orders its drop before the column change
		// and the add dependency orders its create after.
		if functionDependsOnAlteredColumn(old, tableDiffsByName, deletedTablesByName) {
			return functionDiff{
				oldAndNew[schema.Function]{old: old, new: new},
				listDiff[schema.Privilege, privilegeDiff]{},
			}, true, nil
		}
		privilegesDiff, err := buildPrivilegeDiffs(old.Privileges, new.Privileges)
		if err != nil {
			return functionDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
		}
		return functionDiff{
			oldAndNew:      oldAndNew[schema.Function]{old: old, new: new},
			privilegesDiff: privilegesDiff,
		}, false, nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing functions: %w", err)
	}
	functionDiffs = cascadeRecreatedFunctions(functionDiffs)

	procedureDiffs, err := diffLists(old.Procedures, new.Procedures, func(old, new schema.Procedure, _, _ int) (procedureDiff, bool, error) {
		if dependsOnAnyRecreatedType(new.DependsOnCompositeTypes, compositeTypesBeingRecreated) ||
			dependsOnAnyRecreatedDomain(new.DependsOnDomains, domainsBeingRecreated) {
			return procedureDiff{
				oldAndNew[schema.Procedure]{old: old, new: new},
				listDiff[schema.Privilege, privilegeDiff]{},
			}, true, nil
		}
		privilegesDiff, err := buildPrivilegeDiffs(old.Privileges, new.Privileges)
		if err != nil {
			return procedureDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
		}
		return procedureDiff{
			oldAndNew:      oldAndNew[schema.Procedure]{old: old, new: new},
			privilegesDiff: privilegesDiff,
		}, false, nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing procedures: %w", err)
	}

	viewDiffs, err := diffLists(old.Views, new.Views, func(old, new schema.View, _, _ int) (diff viewDiff, requiresRecreation bool, error error) {
		if recreatedViews[new.GetName()] {
			return viewDiff{}, true, nil
		}
		return buildViewDiff(deletedTablesByName, tableDiffsByName, old, new)
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing views: %w", err)
	}

	materializedViewDiffs, err := diffLists(old.MaterializedViews, new.MaterializedViews, func(old, new schema.MaterializedView, _, _ int) (diff materializedViewDiff, requiresRecreation bool, error error) {
		return buildMaterializedViewDiff(deletedTablesByName, tableDiffsByName, old, new)
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing materialized views: %w", err)
	}

	// A relation the plan re-creates (a view or materialized view dropped and created again, or a
	// table that becomes one of them under its name) cannot be dropped while a SQL-standard function
	// body reads it: PostgreSQL records that dependency and refuses the DROP. Such functions are
	// re-created around the relation too (their generator orders the drop before, and the create
	// after, every relation they read). Re-creating a function can make the views that call it need
	// re-creation, and a re-created view can in turn require more functions, so repeat until nothing
	// changes.
	replacedTables := tablesReplacedByViews(tableDiffs.deletes, new)
	for {
		viewDiffs, materializedViewDiffs = cascadeRecreatedRelationViews(viewDiffs, materializedViewDiffs, functionDiffs)

		var progressed bool
		recreatedRelations := recreatedRelationNames(viewDiffs, materializedViewDiffs)
		maps.Copy(recreatedRelations, replacedTables)
		functionDiffs, progressed = cascadeRecreatedRelationFunctions(functionDiffs, recreatedRelations)
		if !progressed {
			break
		}
		functionDiffs = cascadeRecreatedFunctions(functionDiffs)
	}

	// Snapshot the dropped functions only now: the cascade above can add functions to the
	// dropped set, and a policy or a column default that calls one of them has to be detached
	// and restored like for any other dropped function.
	droppedFunctions := droppedFunctionNames(functionDiffs)
	if err := refuseUnrebindableFunctionDependents(tableDiffs, domainDiffs, old.Indexes, droppedFunctions); err != nil {
		return schemaDiff{}, false, err
	}
	tableDiffs, functionDependentsRebinds := detachFunctionDependents(tableDiffs, droppedFunctions, droppedRelationNames(tableDiffs, viewDiffs, materializedViewDiffs))

	triggerDiffs, err := diffLists(old.Triggers, new.Triggers, func(old, new schema.Trigger, _, _ int) (triggerDiff, bool, error) {
		if _, isOnNewTable := addedTablesByName[new.OwningTable.GetName()]; isOnNewTable {
			// If the table is new, then it must be re-created (this occurs if the base table has been
			// re-created). In other words, a trigger must be re-created if the owning table is re-created
			return triggerDiff{}, true, nil
		}
		if namesAnyColumn(string(old.GetTriggerDefStmt), recreatedColumns(tableDiffsByName[new.OwningTable.GetName()].columnsDiff.alters)) {
			return triggerDiff{}, true, nil
		}
		if keepsCallingDroppedFunction(old.DependsOnFunctions, new.DependsOnFunctions, droppedFunctions) {
			// A trigger that keeps calling a function the plan drops cannot be replaced in place
			// between the drop and the create, so it is dropped before the function and created
			// again after the functions it calls, with its comment and enabled state.
			return triggerDiff{}, true, nil
		}
		return triggerDiff{
			oldAndNew[schema.Trigger]{
				old: old,
				new: new,
			},
		}, false, nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing triggers: %w", err)
	}

	// Diff the indexes last: an index on a materialized view that this diff re-creates must be
	// re-created too, and which materialized views are re-created is only final after the cascade
	// above has moved the ones that read a re-created relation or a dropped function into adds.
	addedMaterializedViewsByName := buildSchemaObjByNameMap(materializedViewDiffs.adds)
	indexesDiff, err := diffLists(old.Indexes, new.Indexes, func(oldIndex, newIndex schema.Index, _, _ int) (indexDiff, bool, error) {
		return buildIndexDiff(indexDiffConfig{
			addedTablesByName:            addedTablesByName,
			addedMaterializedViewsByName: addedMaterializedViewsByName,
			tableDiffsByName:             tableDiffsByName,
		}, oldIndex, newIndex)
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing indexes: %w", err)
	}

	extendedStatisticsDiffs, err := diffLists(old.ExtendedStatistics, new.ExtendedStatistics, func(old, new schema.ExtendedStatistics, _, _ int) (extendedStatisticsDiff, bool, error) {
		_, isOnNewTable := addedTablesByName[new.OwningRelName.GetName()]
		_, isOnNewMaterializedView := addedMaterializedViewsByName[new.OwningRelName.GetName()]
		return extendedStatisticsDiff{oldAndNew[schema.ExtendedStatistics]{old: old, new: new}},
			// Dropping the relation drops the statistics; a definition has no ALTER; and a function the
			// statistics keep calling cannot be dropped while they exist.
			// PostgreSQL drops the statistics with a column they read.
			isOnNewTable || isOnNewMaterializedView || old.Def != new.Def ||
				namesAnyColumn(old.Def, recreatedColumns(tableDiffsByName[old.OwningRelName.GetName()].columnsDiff.alters)) ||
				keepsCallingDroppedFunction(old.DependsOnFunctions, new.DependsOnFunctions, droppedFunctions),
			nil
	})
	if err != nil {
		return schemaDiff{}, false, fmt.Errorf("diffing extended statistics: %w", err)
	}

	return schemaDiff{
		oldAndNew: oldAndNew[schema.Schema]{
			old: old,
			new: new,
		},
		namedSchemaDiffs:          schemaDiffs,
		defaultPrivilegeDiffs:     defaultPrivilegeDiffs,
		extensionDiffs:            extensionDiffs,
		enumDiffs:                 enumDiffs,
		compositeTypeDiffs:        compositeTypeDiffs,
		domainDiffs:               domainDiffs,
		tableDiffs:                tableDiffs,
		indexDiffs:                indexesDiff,
		extendedStatisticsDiffs:   extendedStatisticsDiffs,
		foreignKeyConstraintDiffs: foreignKeyConstraintDiffs,
		sequenceDiffs:             sequencesDiffs,
		functionDiffs:             functionDiffs,
		proceduresDiffs:           procedureDiffs,
		triggerDiffs:              triggerDiffs,
		viewDiff:                  viewDiffs,
		materializedViewDiffs:     materializedViewDiffs,
		functionDependentsRebinds: functionDependentsRebinds,
	}, false, nil
}

// refusePartitionedTables returns an error when either schema contains a partitioned table or one
// of its partitions. The tool does not support partitioned tables, so a plan against such a schema
// is refused explicitly instead of being generated and validated for a shape the project does not
// use.
func refusePartitionedTables(schemas ...schema.Schema) error {
	for _, s := range schemas {
		for _, t := range s.Tables {
			if t.IsPartitioned() || t.IsPartition() {
				return fmt.Errorf("table %s is partitioned: partitioned tables are not supported: %w",
					t.GetFQEscapedName(), ErrNotImplemented)
			}
		}
	}
	return nil
}

// schemaPrivilegesOfOthers returns the privileges on a schema without the ones of its owner, which are
// never planned.
func schemaPrivilegesOfOthers(s schema.NamedSchema) []schema.Privilege {
	var privileges []schema.Privilege
	for _, p := range s.Privileges {
		if s.Owner == "" || p.Grantee != s.Owner {
			privileges = append(privileges, schema.Privilege(p))
		}
	}
	return privileges
}

func buildTableDiff(oldTable, newTable schema.Table, _, _ int) (diff tableDiff, requiresRecreation bool, err error) {
	if oldTable.IsPartitioned() != newTable.IsPartitioned() {
		return tableDiff{}, true, nil
	} else if oldTable.PartitionKeyDef != newTable.PartitionKeyDef {
		// We won't support changing partition key def due to issues with requiresRecreation.
		//
		// BLUF of the problem: If you have a flattened hierarchy (partitions, materialized views) and the parent
		// is re-created but the children are unchanged, the children need to be re-created.
		//
		// If we want to add support, then we need diffLists to identify if a parent has been re-created (or if parents have changed),
		// so it knows to re-create the child. This problem becomes more acute when a child can belong to
		// multiple parents, e.g., materialized views. Ultimately, it's a graph problem in diffLists that can
		// be solved through a `getParents` function
		//
		// Until the above is implemented, we can't support requiresRecreation on any flattened hierarchies
		return tableDiff{}, false, fmt.Errorf("changing partition key def: %w", ErrNotImplemented)
	}

	if !cmp.Equal(oldTable.ParentTable, newTable.ParentTable) {
		// Since diffLists doesn't handle re-creating hierarchies that change, we need to manually
		// identify if the hierarchy has changed. This approach will NOT work if we support multiple layers
		// of partitioning because it's possible the parent's parent changed but the parent remained the same
		return tableDiff{}, true, nil
	}

	columnsDiff, err := diffLists(
		oldTable.Columns,
		newTable.Columns,
		func(old, new schema.Column, oldIndex, newIndex int) (columnDiff, bool, error) {
			return columnDiff{
				oldAndNew:   oldAndNew[schema.Column]{old: old, new: new},
				oldOrdering: oldIndex,
				newOrdering: newIndex,
			}, false, nil
		},
	)
	if err != nil {
		return tableDiff{}, false, fmt.Errorf("diffing columns: %w", err)
	}
	recreated := recreatedColumns(columnsDiff.alters)

	checkConsDiff, err := diffLists(
		oldTable.CheckConstraints,
		newTable.CheckConstraints,
		func(old, new schema.CheckConstraint, _, _ int) (checkConstraintDiff, bool, error) {
			recreateConstraint := (old.Expression != new.Expression) ||
				(old.IsValid && !new.IsValid) ||
				(old.IsInheritable != new.IsInheritable) ||
				readsAnyColumn(old.KeyColumns, recreated)
			return checkConstraintDiff{oldAndNew[schema.CheckConstraint]{old: old, new: new}},
				recreateConstraint,
				nil
		},
	)
	if err != nil {
		return tableDiff{}, false, fmt.Errorf("diffing check cons: %w", err)
	}

	policiesDiff, err := buildPolicyDiffs(newTable.SchemaQualifiedName, oldTable.Policies, newTable.Policies, recreated)
	if err != nil {
		return tableDiff{}, false, fmt.Errorf("diffing policies: %w", err)

	}

	privilegesDiff, err := buildPrivilegeDiffs(oldTable.Privileges, newTable.Privileges)
	if err != nil {
		return tableDiff{}, false, fmt.Errorf("diffing privileges: %w", err)
	}

	columnPrivilegesDiff, err := diffLists(
		// A column that is added again starts without the privileges of the one that is dropped.
		slices.DeleteFunc(slices.Clone(oldTable.ColumnPrivileges), func(p schema.ColumnPrivilege) bool {
			return readsAnyColumn([]string{p.ColumnName}, recreated)
		}),
		newTable.ColumnPrivileges,
		func(old, new schema.ColumnPrivilege, _, _ int) (columnPrivilegeDiff, bool, error) {
			// Recreate the privilege if IsGrantable changes
			recreate := old.IsGrantable != new.IsGrantable
			return columnPrivilegeDiff{oldAndNew[schema.ColumnPrivilege]{old: old, new: new}}, recreate, nil
		},
	)
	if err != nil {
		return tableDiff{}, false, fmt.Errorf("diffing column privileges: %w", err)
	}
	columnPrivilegesDiff.deletes = pruneColumnPrivilegesForDroppedColumns(columnPrivilegesDiff.deletes, newTable)

	return tableDiff{
		oldAndNew: oldAndNew[schema.Table]{
			old: oldTable,
			new: newTable,
		},
		columnsDiff:          columnsDiff,
		checkConstraintDiff:  checkConsDiff,
		policiesDiff:         policiesDiff,
		privilegesDiff:       privilegesDiff,
		columnPrivilegesDiff: columnPrivilegesDiff,
	}, false, nil
}

func buildPrivilegeDiffs(oldPrivileges, newPrivileges []schema.Privilege) (listDiff[schema.Privilege, privilegeDiff], error) {
	return diffLists(
		oldPrivileges,
		newPrivileges,
		func(old, new schema.Privilege, _, _ int) (privilegeDiff, bool, error) {
			// Recreate the privilege if IsGrantable changes.
			recreate := old.IsGrantable != new.IsGrantable
			return privilegeDiff{oldAndNew[schema.Privilege]{old: old, new: new}}, recreate, nil
		},
	)
}

// pruneColumnPrivilegesForDroppedColumns removes privileges belonging to columns that are absent from the
// new schema. Such privileges are dropped together with their column, so emitting a REVOKE for them would
// be unnecessary (and would fail, since the column no longer exists at that point).
func pruneColumnPrivilegesForDroppedColumns(deletes []schema.ColumnPrivilege, newTable schema.Table) []schema.ColumnPrivilege {
	if len(deletes) == 0 {
		return deletes
	}
	columnsInNewTable := make(map[string]bool, len(newTable.Columns))
	for _, column := range newTable.Columns {
		columnsInNewTable[column.Name] = true
	}
	var kept []schema.ColumnPrivilege
	for _, p := range deletes {
		if columnsInNewTable[p.ColumnName] {
			kept = append(kept, p)
		}
	}
	return kept
}

type indexDiffConfig struct {
	addedTablesByName map[string]schema.Table
	// addedMaterializedViewsByName is a map of materialized view name to the materialized views
	// that are new or re-created. A re-created materialized view loses its indexes with the DROP,
	// so they must be re-created just like the indexes of a re-created table.
	addedMaterializedViewsByName map[string]schema.MaterializedView
	tableDiffsByName             map[string]tableDiff
}

// buildIndexDiff builds the index diff
func buildIndexDiff(deps indexDiffConfig, old, new schema.Index) (diff indexDiff, requiresRecreation bool, err error) {
	updatedOld := old

	if _, isOnNewTable := deps.addedTablesByName[new.OwningRelName.GetName()]; isOnNewTable {
		// If the table is new, then it must be re-created (this occurs if the base table has been
		// re-created). In other words, an index must be re-created if the owning table is re-created
		return indexDiff{}, true, nil
	}

	if _, isOnNewMaterializedView := deps.addedMaterializedViewsByName[new.OwningRelName.GetName()]; isOnNewMaterializedView &&
		new.OwningRelKind == schema.RelKindMaterializedView {
		// DROP MATERIALIZED VIEW drops the view's indexes, so an index must be re-created if the
		// owning materialized view is re-created, even when its definition is unchanged.
		return indexDiff{}, true, nil
	}

	recreated := recreatedColumns(deps.tableDiffsByName[old.OwningRelName.GetName()].columnsDiff.alters)
	if slices.ContainsFunc(old.Columns, func(c schema.IndexColumn) bool { return readsAnyColumn([]string{c.Name}, recreated) }) {
		// PostgreSQL drops the index with the column.
		return indexDiff{}, true, nil
	}

	if old.Constraint == nil && new.Constraint != nil && !new.IsCreatedByItsConstraint() {
		// Attach the constraint using the existing index.
		updatedOld.Constraint = new.Constraint
	}

	// Description-only diffs are emitted as a COMMENT ON ... statement by the index Alter
	// generator, so they must not force recreation here.
	updatedOld.Description = new.Description
	// The columns follow from the definition, and from the table's when an expression reads the whole row.
	updatedOld.Columns = new.Columns
	if updatedOld.Constraint != nil && new.Constraint != nil {
		updatedConstraint := *updatedOld.Constraint
		updatedConstraint.Description = new.Constraint.Description
		updatedOld.Constraint = &updatedConstraint
	}

	recreateIndex := !cmp.Equal(updatedOld, new)
	return indexDiff{
		oldAndNew: oldAndNew[schema.Index]{
			old: old, new: new,
		},
	}, recreateIndex, nil
}

type schemaSQLGenerator struct {
	randReader  io.Reader
	planOptions *planOptions
}

func newSchemaSQLGenerator(randReader io.Reader, planOpts *planOptions) *schemaSQLGenerator {
	return &schemaSQLGenerator{
		randReader:  randReader,
		planOptions: planOpts,
	}
}

func (s schemaSQLGenerator) Alter(diff schemaDiff) ([]Statement, error) {
	tablesInNewSchemaByName := buildSchemaObjByNameMap(diff.new.Tables)
	deletedTablesByName := buildSchemaObjByNameMap(diff.tableDiffs.deletes)
	addedTablesByName := buildSchemaObjByNameMap(diff.tableDiffs.adds)
	functionsInNewSchemaByName := buildSchemaObjByNameMap(diff.new.Functions)

	materializedViewsInNewSchemaByName := buildSchemaObjByNameMap(diff.new.MaterializedViews)
	deletedMaterializedViewsByName := buildSchemaObjByNameMap(diff.materializedViewDiffs.deletes)
	addedMaterializedViewsByName := buildSchemaObjByNameMap(diff.materializedViewDiffs.adds)

	startingPrivileges := newStartingPrivileges(diff.old, diff.new)

	namedSchemaStatements, err := diff.namedSchemaDiffs.resolveToSQLGroupedByEffect(&namedSchemaSQLGenerator{
		startingPrivileges: startingPrivileges,
	})
	if err != nil {
		return nil, fmt.Errorf("resolving named schema sql statements: %w", err)
	}

	var partialGraph partialSQLGraph

	droppedRelations := droppedRelationNames(diff.tableDiffs, diff.viewDiff, diff.materializedViewDiffs)
	addedFunctionNames := make(map[string]bool)
	for _, f := range diff.functionDiffs.adds {
		addedFunctionNames[f.GetName()] = true
	}
	droppedFunctions := droppedFunctionNames(diff.functionDiffs)

	tablePartialGraph, err := generatePartialGraph(legacyToNewSqlVertexGenerator[schema.Table, tableDiff](&tableSQLVertexGenerator{
		randReader:              s.randReader,
		deletedTablesByName:     deletedTablesByName,
		tablesInNewSchemaByName: tablesInNewSchemaByName,
		tableDiffsByName:        buildDiffByNameMap[schema.Table, tableDiff](diff.tableDiffs.alters),
		droppedRelationsByName:  droppedRelations,
		startingPrivileges:      startingPrivileges,
		serverVersionNum:        diff.old.ServerVersionNum,
		addedFunctionNames:      addedFunctionNames,
		droppedFunctionNames:    droppedFunctions,

		droppedIndexesByTableName: indexesByTableName(diff.indexDiffs.deletes),
		targetSequences:           diff.new.Sequences,
		targetDomains:             diff.new.Domains,
		notNullNames:              newNotNullConstraintNames(diff.old, diff.new),
	}), diff.tableDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving table diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, tablePartialGraph)

	tablePoliciesGenerator := newTablePoliciesSQLVertexGenerator(droppedRelations)
	newTablePoliciesPartialGraph, err := tablePoliciesGenerator.AddAll(diff.tableDiffs.adds)
	if err != nil {
		return nil, fmt.Errorf("resolving new table policies: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, newTablePoliciesPartialGraph)
	alteredTablePoliciesPartialGraph, err := tablePoliciesGenerator.AlterAll(diff.tableDiffs.alters)
	if err != nil {
		return nil, fmt.Errorf("resolving altered table policies: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, alteredTablePoliciesPartialGraph)
	functionCheckConstraintsGraph, err := functionCheckConstraintsPartialGraph(diff.tableDiffs, droppedFunctions)
	if err != nil {
		return nil, fmt.Errorf("resolving check constraints that call functions: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, functionCheckConstraintsGraph)
	tableContractGraph, err := tableContractPartialGraph(diff.tableDiffs.alters, diff.old.ServerVersionNum)
	if err != nil {
		return nil, fmt.Errorf("resolving table column drops: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, tableContractGraph)

	rulesForSchemas, otherRules := splitDefaultPrivilegeDiffs(diff.defaultPrivilegeDiffs)
	schemaDefaultPrivilegeStatements, err := defaultPrivilegeStatements(rulesForSchemas)
	if err != nil {
		return nil, fmt.Errorf("resolving default privilege sql statements for schemas: %w", err)
	}
	otherDefaultPrivilegeStatements, err := defaultPrivilegeStatements(otherRules)
	if err != nil {
		return nil, fmt.Errorf("resolving default privilege sql statements: %w", err)
	}

	extensionStatements, err := diff.extensionDiffs.resolveToSQLGroupedByEffect(&extensionSQLGenerator{})
	if err != nil {
		return nil, fmt.Errorf("resolving extension diff: %w", err)
	}

	enumStatements, err := diff.enumDiffs.resolveToSQLGroupedByEffect(&enumSQLGenerator{
		startingPrivileges: startingPrivileges,
	})
	if err != nil {
		return nil, fmt.Errorf("resolving enum diff: %w", err)
	}

	attachPartitionGenerator := newAttachPartitionSQLVertexGenerator(diff.new.Indexes, diff.tableDiffs.adds)
	attachPartitionsPartialGraph, err := generatePartialGraph(legacyToNewSqlVertexGenerator[schema.Table, tableDiff](attachPartitionGenerator), diff.tableDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving attach partition diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, attachPartitionsPartialGraph)

	renameConflictingIndexesGenerator := newRenameConflictingIndexSQLVertexGenerator(s.randReader, buildSchemaObjByNameMap(diff.old.Indexes))
	renameConflictingIndexesPartialGraph, err := generatePartialGraph(legacyToNewSqlVertexGenerator[schema.Index, indexDiff](renameConflictingIndexesGenerator), diff.indexDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving renaming conflicting indexes diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, renameConflictingIndexesPartialGraph)

	indexGenerator := legacyToNewSqlVertexGenerator[schema.Index, indexDiff](&indexSQLVertexGenerator{
		deletedTablesByName:     deletedTablesByName,
		addedTablesByName:       addedTablesByName,
		tablesInNewSchemaByName: tablesInNewSchemaByName,
		tableDiffsByName:        buildDiffByNameMap[schema.Table, tableDiff](diff.tableDiffs.alters),
		addedIndexesByTableName: indexesByTableName(diff.indexDiffs.adds),

		deletedMaterializedViewsByName:     deletedMaterializedViewsByName,
		addedMaterializedViewsByName:       addedMaterializedViewsByName,
		materializedViewsInNewSchemaByName: materializedViewsInNewSchemaByName,

		indexesInNewSchemaByName: buildSchemaObjByNameMap(diff.new.Indexes),

		renameSQLVertexGenerator:          renameConflictingIndexesGenerator,
		attachPartitionSQLVertexGenerator: attachPartitionGenerator,
		planOptions:                       s.planOptions,
	})
	indexesPartialGraph, err := generatePartialGraph(indexGenerator, diff.indexDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving index diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, indexesPartialGraph)

	partialGraph = concatPartialGraphs(partialGraph, replicaIdentityIndexPartialGraph(diff))

	extendedStatisticsPartialGraph, err := generatePartialGraph(newExtendedStatisticsSQLVertexGenerator(droppedRelations), diff.extendedStatisticsDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving extended statistics diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, extendedStatisticsPartialGraph)

	foreignKeyGenerator := newForeignKeyConstraintSQLVertexGenerator(diff.oldAndNew, diff.tableDiffs)
	fkConsPartialGraph, err := generatePartialGraph(foreignKeyGenerator, diff.foreignKeyConstraintDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving foreign key constraint diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, fkConsPartialGraph)

	sequenceGenerator := legacyToNewSqlVertexGenerator[schema.Sequence, sequenceDiff](&sequenceSQLVertexGenerator{
		oldTablesByName:     buildSchemaObjByNameMap(diff.old.Tables),
		deletedTablesByName: deletedTablesByName,
		tableDiffsByName:    buildDiffByNameMap[schema.Table, tableDiff](diff.tableDiffs.alters),
		startingPrivileges:  startingPrivileges,
	})
	sequencesPartialGraph, err := generatePartialGraph(sequenceGenerator, diff.sequenceDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving sequence diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, sequencesPartialGraph)

	sequenceOwnershipGenerator := legacyToNewSqlVertexGenerator[schema.Sequence, sequenceDiff](&sequenceOwnershipSQLVertexGenerator{})
	sequenceOwnershipsPartialGraph, err := generatePartialGraph(sequenceOwnershipGenerator, diff.sequenceDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving sequence ownership diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, sequenceOwnershipsPartialGraph)
	partialGraph = concatPartialGraphs(partialGraph, sequencePersistencePartialGraph(diff))

	domainsBeingRecreated, err := identifyDomainsToRecreate(diff.old, diff.new)
	if err != nil {
		return nil, fmt.Errorf("identifying domains to recreate: %w", err)
	}
	domainGenerator := newDomainSQLVertexGenerator(diff.old, diff.new, domainsBeingRecreated)
	domainsPartialGraph, err := generatePartialGraph(domainGenerator, diff.domainDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving domain diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, domainsPartialGraph)

	compositeTypesBeingRecreated, err := identifyCompositeTypesToRecreate(diff.old.CompositeTypes, diff.new.CompositeTypes, domainsBeingRecreated)
	if err != nil {
		return nil, fmt.Errorf("identifying composite types to recreate: %w", err)
	}
	compositeTypeGenerator := newCompositeTypeSQLVertexGenerator(diff.old, diff.new, compositeTypesBeingRecreated)
	compositeTypesPartialGraph, err := generatePartialGraph(compositeTypeGenerator, diff.compositeTypeDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving composite type diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, compositeTypesPartialGraph)

	functionGenerator := newFunctionSqlVertexGenerator(functionsInNewSchemaByName, keptCheckConstraintsByFunction(diff.tableDiffs, diff.new.Functions),
		startingPrivileges)
	functionsPartialGraph, err := generatePartialGraph(functionGenerator, diff.functionDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving function diff: %w", err)
	}
	functionsPartialGraph = orderFunctionDropsBeforeFunctionCreates(functionsPartialGraph, diff.functionDiffs)
	partialGraph = concatPartialGraphs(partialGraph, functionsPartialGraph)

	functionDependentsGraph, err := functionDependentsPartialGraph(diff.functionDependentsRebinds)
	if err != nil {
		return nil, fmt.Errorf("resolving the objects that call a dropped function: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, functionDependentsGraph)

	procedureGenerator := newProcedureSqlVertexGenerator(diff.new, startingPrivileges)
	proceduresPartialGraph, err := generatePartialGraph(procedureGenerator, diff.proceduresDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving procedure diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, proceduresPartialGraph)

	triggerGenerator := newTriggerSqlVertexGenerator(functionsInNewSchemaByName)
	triggersPartialGraph, err := generatePartialGraph(triggerGenerator, diff.triggerDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving trigger diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, triggersPartialGraph)

	viewGenerator := newViewSQLVertexGenerator(startingPrivileges)
	viewPartialGraph, err := generatePartialGraph(viewGenerator, diff.viewDiff)
	if err != nil {
		return nil, fmt.Errorf("resolving view diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, viewPartialGraph)

	materializedViewGenerator := newMaterializedViewSQLVertexGenerator(startingPrivileges)
	materializedViewPartialGraph, err := generatePartialGraph(materializedViewGenerator, diff.materializedViewDiffs)
	if err != nil {
		return nil, fmt.Errorf("resolving materialized view diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, materializedViewPartialGraph)
	partialGraph.dependencies = append(partialGraph.dependencies, orderRelationDropsBeforeOtherKindCreates(diff)...)

	sqlGraph, err := graphFromPartials(partialGraph)
	if err != nil {
		return nil, fmt.Errorf("converting to graph: %w", err)
	}

	graphStatements, err := sqlGraph.toOrderedStatements()
	if err != nil {
		return nil, fmt.Errorf("getting ordered statements: %w", err)
	}

	// We migrate schemas and extensions first and disable them last since their dependencies may span across
	// all other entities in the database.
	var statements []Statement
	// Initially to support views, we will leverage a very naive ordering, where we delete, add, alter. This will
	// ensure that (1) no dependencies are dropped before the views are dropped (will lead to an error), and (2)
	// that all dependencies exist before the view is created.
	// Default privileges only affect objects created after them, so they change before anything they
	// apply to is created: the ones for schemas first of all, and the others once every schema exists.
	statements = append(statements, schemaDefaultPrivilegeStatements...)
	statements = append(statements, namedSchemaStatements.Adds...)
	statements = append(statements, namedSchemaStatements.Alters...)
	statements = append(statements, otherDefaultPrivilegeStatements...)
	statements = append(statements, extensionStatements.Adds...)
	statements = append(statements, extensionStatements.Alters...)
	statements = append(statements, enumStatements.Adds...)
	statements = append(statements, enumStatements.Alters...)
	statements = append(statements, graphStatements...)
	statements = append(statements, enumStatements.Deletes...)
	statements = append(statements, extensionStatements.Deletes...)
	statements = append(statements, namedSchemaStatements.Deletes...)
	return statements, nil
}

func buildIndexesByTableNameMap(indexes []schema.Index) map[string][]schema.Index {
	var output = make(map[string][]schema.Index)
	for _, idx := range indexes {
		output[idx.OwningRelName.GetName()] = append(output[idx.OwningRelName.GetName()], idx)
	}
	return output
}

// buildChildrenByPartitionedIndexNameMap builds a map of indexes by their parent index name. This map will include
// all descendents, not just direct descendents. For example, if foobar idx  has 5 children and each of those children
// has 5 children, the slice for foobar index will contain 30 indexes (the 5 direct children and the 25 "grandchildren")
func buildChildrenByPartitionedIndexNameMap(indexes []schema.Index) map[string][]schema.Index {
	// Build a map of children by their direct parent index
	var childrenByDirectParentIdxName = make(map[string][]schema.Index)
	for _, idx := range indexes {
		parentIdxName := ""
		if idx.ParentIdx != nil {
			parentIdxName = idx.ParentIdx.GetName()
		}
		childrenByDirectParentIdxName[parentIdxName] = append(childrenByDirectParentIdxName[parentIdxName], idx)
	}

	// Use this map to build a map of root index by child index name
	var rootsByChildIdxName = make(map[string]schema.Index)
	// We need to calculate this level by level. We will start with the roots.
	var currentNodes = childrenByDirectParentIdxName[""]
	for len(currentNodes) > 0 {
		var idx = currentNodes[0]
		currentNodes = currentNodes[1:]

		rootIdx := idx
		if idx.ParentIdx != nil {
			rootIdx = rootsByChildIdxName[idx.ParentIdx.GetName()]
		}
		rootsByChildIdxName[idx.GetName()] = rootIdx

		// We can now calculate the next level of children for this node
		currentNodes = append(currentNodes, childrenByDirectParentIdxName[idx.GetName()]...)
	}

	// Build a map of all children by the root index name using the result of the previous step
	var allChildrenByRootIndexName = make(map[string][]schema.Index)
	for _, idx := range indexes {
		if idx.ParentIdx == nil {
			// Skip nodes without parents
			continue
		}
		rootIdx := rootsByChildIdxName[idx.GetName()]
		allChildrenByRootIndexName[rootIdx.GetName()] = append(allChildrenByRootIndexName[rootIdx.GetName()], idx)
	}

	return allChildrenByRootIndexName
}

func buildSchemaObjByNameMap[S schema.Object](s []S) map[string]S {
	return buildMap(s, func(s S) string {
		return s.GetName()
	})
}

func identifyCompositeTypesToRecreate(old, new []schema.CompositeType, recreatedDomains map[string]bool) (map[string]bool, error) {
	oldByName := buildSchemaObjByNameMap(old)
	recreated := make(map[string]bool)

	for _, newType := range new {
		oldType, ok := oldByName[newType.GetName()]
		if !ok {
			continue
		}
		if _, ok := appendedAttributes(oldType.Attributes, newType.Attributes); !ok {
			if oldType.IsUsedByTable {
				return nil, fmt.Errorf("changing attributes of composite type %s used by a table column: %w", newType.GetFQEscapedName(), ErrNotImplemented)
			}
			recreated[newType.GetName()] = true
		}
	}

	for changed := true; changed; {
		changed = false
		for _, newType := range new {
			if recreated[newType.GetName()] {
				continue
			}
			oldType, ok := oldByName[newType.GetName()]
			if !ok {
				continue
			}
			if dependsOnAnyRecreatedType(newType.DependsOnCompositeTypes, recreated) ||
				dependsOnAnyRecreatedDomain(newType.DependsOnDomains, recreatedDomains) {
				if oldType.IsUsedByTable {
					return nil, fmt.Errorf("recreating composite type %s used by a table column because one of its attribute types changed: %w", newType.GetFQEscapedName(), ErrNotImplemented)
				}
				recreated[newType.GetName()] = true
				changed = true
			}
		}
	}

	return recreated, nil
}

// identifyDomainsToRecreate returns the domains whose base type or collation changed. Postgres
// has no `ALTER DOMAIN ... TYPE`, so such a domain must be dropped and re-created. If a table
// column is typed with one of them, the re-creation is refused: dropping the domain would require
// dropping the column.
func identifyDomainsToRecreate(old, new schema.Schema) (map[string]bool, error) {
	oldByName := buildSchemaObjByNameMap(old.Domains)
	recreated := make(map[string]bool)

	for _, newDomain := range new.Domains {
		oldDomain, ok := oldByName[newDomain.GetName()]
		if !ok {
			continue
		}
		if oldDomain.BaseType == newDomain.BaseType && cmp.Equal(oldDomain.Collation, newDomain.Collation) {
			continue
		}
		for _, table := range old.Tables {
			if dependsOnDomain(table.DependsOnDomains, newDomain.GetName()) {
				return nil, fmt.Errorf("changing the base type or collation of domain %s used by a column of table %s: %w", newDomain.GetFQEscapedName(), table.GetFQEscapedName(), ErrNotImplemented)
			}
		}
		recreated[newDomain.GetName()] = true
	}

	return recreated, nil
}

func dependsOnAnyRecreatedDomain(deps []schema.SchemaQualifiedName, recreated map[string]bool) bool {
	for _, dep := range deps {
		if recreated[dep.GetName()] {
			return true
		}
	}
	return false
}

// functionDependsOnAlteredColumn reports whether the function reads a relation column that is being
// altered or dropped (or whose relation is being re-created). `CREATE OR REPLACE FUNCTION` leaves
// the body's column references as they are, and PostgreSQL refuses to change such a column while
// the function exists, so the function has to be dropped before the change and created again after.
func functionDependsOnAlteredColumn(function schema.Function, tableDiffsByName map[string]tableDiff, deletedTablesByName map[string]schema.Table) bool {
	for _, dep := range function.DependsOnRelationColumns {
		if _, deleted := deletedTablesByName[dep.GetName()]; deleted {
			return true
		}
		td, ok := tableDiffsByName[dep.GetName()]
		if !ok {
			continue
		}
		for _, deletedColumn := range td.columnsDiff.deletes {
			if deletedColumn.Name == dep.Column {
				return true
			}
		}
		for _, columnDiff := range td.columnsDiff.alters {
			if columnDiff.new.Name == dep.Column &&
				(columnDiff.old.Type != columnDiff.new.Type || isRecreated(columnDiff.old, columnDiff.new)) {
				return true
			}
		}
	}
	return false
}

func buildDiffByNameMap[S schema.Object, D diff[S]](d []D) map[string]D {
	return buildMap(d, func(d D) string {
		return d.GetNew().GetName()
	})
}

func buildMap[K comparable, V any](v []V, getKey func(V) K) map[K]V {
	output := make(map[K]V)
	for _, obj := range v {
		output[getKey(obj)] = obj
	}
	return output
}

type tableSQLVertexGenerator struct {
	randReader              io.Reader
	deletedTablesByName     map[string]schema.Table
	tablesInNewSchemaByName map[string]schema.Table
	tableDiffsByName        map[string]tableDiff
	// droppedRelationsByName holds every table, view and materialized view the plan drops,
	// re-created ones included: the relations whose delete vertex actually runs a DROP.
	droppedRelationsByName map[string]bool
	startingPrivileges     startingPrivileges
	// serverVersionNum is the version of the server the plan runs on.
	serverVersionNum int
	// addedFunctionNames holds the names of the functions the plan creates, including functions
	// re-created under the same signature: a column default calling one of them is resolved when
	// the table or column is created, so the table must wait for it. A function the plan leaves
	// alone, or alters in place, already exists under that signature.
	addedFunctionNames map[string]bool
	// droppedFunctionNames holds the names of the functions the plan drops: a check constraint that
	// calls one is not dropped among the table's own statements (see buildTableCheckConstraintChanges).
	droppedFunctionNames map[string]bool
	// droppedIndexesByTableName holds the old indexes the plan drops or replaces, by their table.
	droppedIndexesByTableName map[string][]schema.Index
	targetSequences           []schema.Sequence
	targetDomains             []schema.Domain
	notNullNames              notNullConstraintNames
}

func (t *tableSQLVertexGenerator) Add(table schema.Table) ([]Statement, error) {
	if table.IsPartition() {
		if table.IsPartitioned() {
			return nil, fmt.Errorf("partitioned partitions: %w", ErrNotImplemented)
		}
		if len(table.CheckConstraints) > 0 {
			return nil, fmt.Errorf("check constraints on partitions: %w", ErrNotImplemented)
		}
		if len(table.Policies) > 0 {
			return nil, fmt.Errorf("policies on partitions: %w", ErrNotImplemented)
		}
		if len(table.Privileges) > 0 {
			return nil, fmt.Errorf("privileges on partitions: %w", ErrNotImplemented)
		}
		if len(table.ColumnPrivileges) > 0 {
			return nil, fmt.Errorf("column privileges on partitions: %w", ErrNotImplemented)
		}
		// We attach the partitions separately. So the partition must have all the same check constraints
		// as the original table
		table.CheckConstraints = append(table.CheckConstraints, t.tablesInNewSchemaByName[table.ParentTable.GetName()].CheckConstraints...)
	}

	var stmts []Statement

	stmts = append(stmts, keepsStoredData(Statement{
		DDL:         createTableDDL(table, t.notNullNames),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}))
	stmts = append(stmts, ownerDDLForAdd(ownershipTarget("TABLE", table.SchemaQualifiedName), table.Owner)...)

	// Emit COMMENT ON TABLE / COMMENT ON COLUMN immediately after CREATE TABLE so that
	// metadata travels with the structural DDL. PG drops these along with the table on
	// failure rollback, so no hazards are needed.
	stmts = append(stmts, commentDDLForAdd(commentTargetTable(table.SchemaQualifiedName), table.Description)...)
	for _, c := range table.Columns {
		stmts = append(stmts, commentDDLForAdd(commentTargetColumn(table.SchemaQualifiedName, c.Name), c.Description)...)
	}

	csg := checkConstraintSQLVertexGenerator{
		tableName:  table.SchemaQualifiedName,
		isNewTable: true,
	}
	for _, checkCon := range table.CheckConstraints {
		if callsFunction(checkCon) {
			continue // see functionCheckConstraintsPartialGraph
		}
		addConStmts, err := csg.Add(checkCon)
		if err != nil {
			return nil, fmt.Errorf("generating add check constraint statements for check constraint %s: %w", checkCon.Name, err)
		}
		// Remove hazards from statements since the table is brand new
		stmts = append(stmts, stripMigrationHazards(addConStmts...)...)
	}

	if table.ReplicaIdentity != schema.ReplicaIdentityDefault && !table.ReplicaIdentity.IsIndex() {
		// We don't need to set the replica identity if it's the default. One that is an index is set once
		// the index exists (see replicaIdentityIndexPartialGraph).
		// Remove hazards from statements since the table is brand new
		stmts = append(stmts, stripMigrationHazards(alterReplicaIdentityStatement(table.SchemaQualifiedName, table.ReplicaIdentity))...)
	}

	// A new table's policies are emitted by tablePoliciesSQLVertexGenerator as a vertex separate
	// from the table's own. See the generator for why. RLS enable/force stays in this vertex, before
	// that one, because enabling RLS first is harmless on a table that has just been created.

	if table.RLSEnabled {
		stmts = append(stmts, stripMigrationHazards(enableRLSForTable(table))...)
	}
	if table.RLSForced {
		stmts = append(stmts, stripMigrationHazards(forceRLSForTable(table))...)
	}

	privilegeStmts, err := t.startingPrivileges.statementsToReach(table.Privileges, newPrivilegeSQLVertexGenerator(table.SchemaQualifiedName),
		createdObject{objectType: "TABLES", schemaName: table.SchemaName, owner: table.Owner})
	if err != nil {
		return nil, fmt.Errorf("generating table privilege statements: %w", err)
	}
	// Remove hazards from statements since the table is brand new
	stmts = append(stmts, privilegeStmts...)

	columnPrivilegeGenerator := &columnPrivilegeSQLVertexGenerator{tableName: table.SchemaQualifiedName}
	for _, privilege := range table.ColumnPrivileges {
		addPrivilegeStmts, err := columnPrivilegeGenerator.Add(privilege)
		if err != nil {
			return nil, fmt.Errorf("generating add column privilege statements for privilege %s: %w", privilege.GetName(), err)
		}
		// Remove hazards from statements since the table is brand new
		stmts = append(stmts, stripMigrationHazards(addPrivilegeStmts...)...)
	}

	return stmts, nil
}

func createTableDDL(table schema.Table, notNullNames notNullConstraintNames) string {
	var columnDefs []string
	for _, column := range table.Columns {
		columnDefs = append(columnDefs, "\t"+buildColumnDefinition(column, notNullNames.toWrite(table.SchemaQualifiedName, column.Name)))
	}
	createTableSb := strings.Builder{}
	tableKind := "TABLE"
	if table.IsUnlogged {
		tableKind = "UNLOGGED TABLE"
	}
	createTableSb.WriteString(fmt.Sprintf("CREATE %s %s (\n%s\n)",
		tableKind,
		table.GetFQEscapedName(),
		strings.Join(columnDefs, ",\n"),
	))
	if table.IsPartitioned() {
		createTableSb.WriteString(fmt.Sprintf(" PARTITION BY %s", table.PartitionKeyDef))
	}
	if len(table.Options) > 0 {
		createTableSb.WriteString(fmt.Sprintf(" WITH (%s)", buildTableOptionsClause(table.Options)))
	}
	return createTableSb.String()
}

func (t *tableSQLVertexGenerator) Delete(table schema.Table) ([]Statement, error) {
	if table.IsPartition() {
		// Don't support dropping partitions without dropping the base table. This would be easy to implement, but we
		// would need to add tests for it.
		//
		// The base table might be recreated, so check if its deleted rather than just checking if it does not exist in
		// the new schema
		if _, baseTableDropped := t.deletedTablesByName[table.ParentTable.GetName()]; !baseTableDropped {
			return nil, fmt.Errorf("deleting partitions without dropping parent table: %w", ErrNotImplemented)
		}
		// It will be dropped when the parent table is dropped
		return nil, nil
	}
	return []Statement{stopFor(droppedTable{table: table, drop: Statement{
		DDL:         fmt.Sprintf("DROP TABLE %s", table.GetFQEscapedName()),
		Timeout:     statementTimeoutTableDrop,
		LockTimeout: lockTimeoutDefault,
	}})}, nil
}

func (t *tableSQLVertexGenerator) Alter(diff tableDiff) ([]Statement, error) {
	if diff.old.IsPartition() != diff.new.IsPartition() {
		return nil, fmt.Errorf("changing a partition to no longer be a partition (or vice versa): %w", ErrNotImplemented)
	}

	var stmts []Statement
	stmts = append(stmts, ownerDDLForAlter(ownershipTarget("TABLE", diff.new.SchemaQualifiedName), diff.old.Owner, diff.new.Owner)...)
	stmts = append(stmts, commentDDLForAlter(commentTargetTable(diff.new.SchemaQualifiedName), diff.old.Description, diff.new.Description)...)
	// Only handle disabling RLS if it was previously enabled.
	// We want to disable RLS before we do any other operations on the table, e.g., delete policies, to avoid creating an
	// outage while RLS is being disabled
	if !diff.new.RLSEnabled && diff.old.RLSEnabled {
		stmts = append(stmts, disableRLSForTable(diff.new))
	}
	if !diff.new.RLSForced && diff.old.RLSForced {
		stmts = append(stmts, unforceRLSForTable(diff.new))
	}

	if diff.new.IsPartition() {
		alterPartitionStmts, err := t.alterPartition(diff)
		if err != nil {
			return nil, fmt.Errorf("altering partition: %w", err)
		}
		stmts = append(stmts, alterPartitionStmts...)
	} else {
		alterBaseTableStmts, err := t.alterBaseTable(diff)
		if err != nil {
			return nil, fmt.Errorf("altering base table: %w", err)
		}
		stmts = append(stmts, alterBaseTableStmts...)
	}

	if optionsToSet, optionsToReset := diffTableOptions(diff.old.Options, diff.new.Options); len(optionsToSet) > 0 || len(optionsToReset) > 0 {
		tableName := diff.new.SchemaQualifiedName
		if len(optionsToSet) > 0 {
			stmts = append(stmts, keepsStoredData(Statement{
				DDL:         fmt.Sprintf("%s SET (%s)", alterTablePrefix(tableName), buildTableOptionsClause(optionsToSet)),
				Timeout:     statementTimeoutDefault,
				LockTimeout: lockTimeoutDefault,
			}))
		}
		if len(optionsToReset) > 0 {
			stmts = append(stmts, keepsStoredData(Statement{
				DDL:         fmt.Sprintf("%s RESET (%s)", alterTablePrefix(tableName), strings.Join(optionsToReset, ", ")),
				Timeout:     statementTimeoutDefault,
				LockTimeout: lockTimeoutDefault,
			}))
		}
	}

	if diff.old.IsUnlogged != diff.new.IsUnlogged {
		setPersistence := alterTablePersistenceStatement(diff.new.SchemaQualifiedName, diff.new.IsUnlogged)
		if diff.new.IsUnlogged {
			setPersistence = stopFor(unloggedRelation{name: tableObject(diff.new.SchemaQualifiedName), set: setPersistence})
		} else {
			setPersistence = keepsStoredData(setPersistence)
		}
		stmts = append(stmts, setPersistence)
	}

	if diff.old.ReplicaIdentity != diff.new.ReplicaIdentity && !diff.new.ReplicaIdentity.IsIndex() {
		stmts = append(stmts, alterReplicaIdentityStatement(diff.new.SchemaQualifiedName, diff.new.ReplicaIdentity))
	}

	// RLS is enabled and forced after the table's policies are created, by the table's policy
	// vertex (tablePoliciesSQLVertexGenerator.AlterAll), to avoid an outage while RLS is enabled.

	return stmts, nil
}

func (t *tableSQLVertexGenerator) alterBaseTable(diff tableDiff) ([]Statement, error) {
	if diff.old.PartitionKeyDef != diff.new.PartitionKeyDef {
		return nil, fmt.Errorf("changing partition key def: %w", ErrNotImplemented)
	}

	var tempCCs []schema.CheckConstraint
	for _, colDiff := range getDangerousNotNullAlters(diff.columnsDiff.alters, diff.new.CheckConstraints, diff.old.CheckConstraints) {
		tempCC, err := buildTempNotNullConstraint(t.randReader, colDiff)
		if err != nil {
			return nil, fmt.Errorf("building temp check constraint: %w", err)
		}
		diff.checkConstraintDiff.adds = append(diff.checkConstraintDiff.adds, tempCC)
		tempCCs = append(tempCCs, tempCC)
	}

	var partialGraph partialSQLGraph

	columnGenerator, err := newColumnSQLVertexGenerator(diff, t.serverVersionNum, t.droppedIndexesByTableName[diff.new.GetName()], t.targetSequences, t.targetDomains, t.notNullNames)
	if err != nil {
		return nil, err
	}
	// The column drops are not the table's own statements: they run in the table's contract vertex,
	// after its policy vertex (see tableContractPartialGraph).
	columnsPartialGraph, err := generatePartialGraph(columnGenerator, listDiff[schema.Column, columnDiff]{
		adds:   diff.columnsDiff.adds,
		alters: diff.columnsDiff.alters,
	})
	if err != nil {
		return nil, fmt.Errorf("resolving index diff: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, columnsPartialGraph)

	checkConGenerator := legacyToNewSqlVertexGenerator[schema.CheckConstraint, checkConstraintDiff](&checkConstraintSQLVertexGenerator{
		tableName:                       diff.new.SchemaQualifiedName,
		newSchemaColumnsByName:          buildSchemaObjByNameMap(diff.new.Columns),
		oldSchemaColumnsByName:          buildSchemaObjByNameMap(diff.old.Columns),
		nullnessChangedColumnsByName:    buildSchemaObjByNameMap(slices.Concat(expressionChangedColumns(diff), recreatedColumns(diff.columnsDiff.alters), diff.columnsDiff.adds)),
		expressionChangedVirtualColumns: expressionChangedVirtualColumns(diff),
		deletedColumnsByName:            buildSchemaObjByNameMap(diff.columnsDiff.deletes),
		isNewTable:                      false,
	})
	checkConsPartialGraph, err := generatePartialGraph(checkConGenerator, buildTableCheckConstraintChanges(diff, t.droppedFunctionNames).own)
	if err != nil {
		return nil, fmt.Errorf("resolving check constraints sql: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, checkConsPartialGraph)

	var dropTempCCs []Statement
	for _, tempCC := range tempCCs {
		dropTempCCsPartialGraph, err := checkConGenerator.Delete(tempCC)
		if err != nil {
			return nil, fmt.Errorf("deleting temp check constraint: %w", err)
		}
		dropTempCCs = append(dropTempCCs, dropTempCCsPartialGraph.statements()...)
	}

	// Only some policy drops are the table's own statements (see tablePolicyChanges.dropped); its
	// policy creates and replacements are emitted by tablePoliciesSQLVertexGenerator.
	partialGraph = concatPartialGraphs(partialGraph, dropPoliciesPartialGraph(diff.new.SchemaQualifiedName, buildTablePolicyChanges(diff).dropped))

	privilegeGenerator := newPrivilegeSQLVertexGenerator(diff.new.SchemaQualifiedName)
	privilegesPartialGraph, err := generatePartialGraph(privilegeGenerator, diff.privilegesDiff)
	if err != nil {
		return nil, fmt.Errorf("resolving privilege sql: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, privilegesPartialGraph)

	columnPrivilegeGenerator := newColumnPrivilegeSQLVertexGenerator(diff.new.SchemaQualifiedName)
	columnPrivilegesPartialGraph, err := generatePartialGraph(columnPrivilegeGenerator, diff.columnPrivilegesDiff)
	if err != nil {
		return nil, fmt.Errorf("resolving column privilege sql: %w", err)
	}
	partialGraph = concatPartialGraphs(partialGraph, columnPrivilegesPartialGraph)

	graph, err := graphFromPartials(partialGraph)
	if err != nil {
		return nil, fmt.Errorf("converting to graph")
	}
	graphStmts, err := graph.toOrderedStatements()
	if err != nil {
		return nil, fmt.Errorf("getting ordered statements from columnGraphs: %w", err)
	}

	var stmts []Statement
	stmts = append(stmts, graphStmts...)
	// Drop the temporary check constraints that were added to make changing columns to "NOT NULL" not require an
	// extended table lock
	stmts = append(stmts, dropTempCCs...)

	return stmts, nil
}

// tableContractPartialGraph returns, for every table the plan keeps that loses columns, the vertex
// that drops them: after the table's own statements (which add and alter its columns) and after
// the table's policy vertex (tablePoliciesSQLVertexGenerator). A changed policy is thereby changed
// in one place, between the columns its new expression reads appearing and the columns only its old
// expression reads going away. Everything else a dropped column takes with it — an index, a check
// constraint, a policy dropped among the table's statements, a routine that reads it — is already
// ordered before the table's own statements, and so before this vertex.
func tableContractPartialGraph(diffs []tableDiff, serverVersionNum int) (partialSQLGraph, error) {
	var graph partialSQLGraph
	for _, diff := range diffs {
		if len(diff.columnsDiff.deletes) == 0 {
			continue
		}
		columnGenerator, err := newColumnSQLVertexGenerator(diff, serverVersionNum, nil, nil, nil, notNullConstraintNames{})
		if err != nil {
			return partialSQLGraph{}, err
		}
		dropsPartialGraph, err := generatePartialGraph(columnGenerator, listDiff[schema.Column, columnDiff]{deletes: diff.columnsDiff.deletes})
		if err != nil {
			return partialSQLGraph{}, fmt.Errorf("resolving column drops of table %s: %w", diff.new.GetFQEscapedName(), err)
		}
		stmts, err := graphStatements(dropsPartialGraph)
		if err != nil {
			return partialSQLGraph{}, fmt.Errorf("ordering column drops of table %s: %w", diff.new.GetFQEscapedName(), err)
		}
		vertexId := buildTableContractVertexId(diff.new.SchemaQualifiedName)
		graph = concatPartialGraphs(graph, partialSQLGraph{
			vertices: []sqlVertex{{
				id:         vertexId,
				priority:   sqlPrioritySooner,
				statements: stmts,
			}},
			dependencies: []dependency{
				mustRun(vertexId).after(buildTableVertexId(diff.new.SchemaQualifiedName, diffTypeAddAlter)),
			},
		})
	}
	return graph, nil
}

// buildTableContractVertexId is the vertex that drops a kept table's columns (see
// tableContractPartialGraph).
func buildTableContractVertexId(tableName schema.SchemaQualifiedName) sqlVertexId {
	return buildSchemaObjVertexId("table_contract", tableName.GetFQEscapedName(), diffTypeAddAlter)
}

// buildTableOptionsClause renders a relation's storage parameters as the inside of a WITH (...)
// or SET (...) clause. Keys are sorted so the generated DDL is deterministic.
func buildTableOptionsClause(options map[string]string) string {
	kvs := make([]string, 0, len(options))
	for k, v := range options {
		kvs = append(kvs, fmt.Sprintf("%s=%s", k, v))
	}
	slices.Sort(kvs)
	return strings.Join(kvs, ", ")
}

// diffTableOptions returns the storage parameters to set (added or changed) and the names of those
// to reset (removed). Both are deterministic.
func diffTableOptions(oldOptions, newOptions map[string]string) (map[string]string, []string) {
	toSet := make(map[string]string)
	var toReset []string
	for k, newVal := range newOptions {
		if oldVal, ok := oldOptions[k]; !ok || oldVal != newVal {
			toSet[k] = newVal
		}
	}
	for k := range oldOptions {
		if _, ok := newOptions[k]; !ok {
			toReset = append(toReset, k)
		}
	}
	slices.Sort(toReset)
	return toSet, toReset
}

func alterTablePersistenceStatement(table schema.SchemaQualifiedName, isUnlogged bool) Statement {
	persistence := "LOGGED"
	if isUnlogged {
		persistence = "UNLOGGED"
	}
	return Statement{
		DDL:         fmt.Sprintf("%s SET %s", alterTablePrefix(table), persistence),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards: []MigrationHazard{{
			Type:    MigrationHazardTypeAcquiresAccessExclusiveLock,
			Message: "Changing table persistence requires an ACCESS EXCLUSIVE lock and rewrites the table",
		}},
	}
}

func (t *tableSQLVertexGenerator) alterPartition(diff tableDiff) ([]Statement, error) {
	if diff.old.ForValues != diff.new.ForValues {
		return nil, fmt.Errorf("altering partition FOR VALUES: %w", ErrNotImplemented)
	}
	if !diff.checkConstraintDiff.isEmpty() {
		return nil, fmt.Errorf("check constraints on partitions: %w", ErrNotImplemented)
	}
	if !diff.policiesDiff.isEmpty() {
		// Policy diffing on individual partitions cannot be supported until where a SQL statement is generated is
		// _independent_ of how it is ordered.
		return nil, fmt.Errorf("policies on partitions: %w", ErrNotImplemented)
	}
	if !diff.privilegesDiff.isEmpty() {
		// Privilege diffing on individual partitions cannot be supported until where a SQL statement is generated is
		// _independent_ of how it is ordered.
		return nil, fmt.Errorf("privileges on partitions: %w", ErrNotImplemented)
	}
	if !diff.columnPrivilegesDiff.isEmpty() {
		// Column privilege diffing on individual partitions cannot be supported until where a SQL statement is
		// generated is _independent_ of how it is ordered.
		return nil, fmt.Errorf("column privileges on partitions: %w", ErrNotImplemented)
	}

	var alteredParentColumnsByName map[string]columnDiff
	if parentDiff, ok := t.tableDiffsByName[diff.new.ParentTable.GetName()]; ok {
		alteredParentColumnsByName = buildDiffByNameMap[schema.Column, columnDiff](parentDiff.columnsDiff.alters)
	}

	var stmts []Statement
	// ColumnsDiff should only have nullability changes. Partitioned tables
	// aren't concerned about old/new columns added
	for _, colDiff := range diff.columnsDiff.alters {
		if colDiff.old.IsNullable == colDiff.new.IsNullable {
			continue
		}

		if parentCol, ok := alteredParentColumnsByName[colDiff.new.Name]; ok {
			if colDiff.new.IsNullable == parentCol.new.IsNullable && parentCol.new.IsNullable != parentCol.old.IsNullable {
				// If the parent column's new nullability matches the child column, and the parent column's nullability
				// is being altered, then we don't need to alter the child column's nullability because the DDL required
				// to alter the parent's nullability will alter the child's nullability as well.
				continue
			}
		}

		alterColumnPrefix := fmt.Sprintf("%s ALTER COLUMN %s", alterTablePrefix(diff.new.SchemaQualifiedName), schema.EscapeIdentifier(colDiff.new.Name))
		if colDiff.new.IsNullable {
			stmts = append(stmts, keepsStoredData(Statement{
				DDL:         fmt.Sprintf("%s DROP NOT NULL", alterColumnPrefix),
				Timeout:     statementTimeoutDefault,
				LockTimeout: lockTimeoutDefault,
			}))
		} else {
			stmts = append(stmts, keepsStoredData(Statement{
				DDL:         fmt.Sprintf("%s SET NOT NULL", alterColumnPrefix),
				Timeout:     statementTimeoutDefault,
				LockTimeout: lockTimeoutDefault,
				Hazards: []MigrationHazard{
					{
						Type: MigrationHazardTypeAcquiresAccessExclusiveLock,
						Message: "Marking a column as not null requires a full table scan, which will lock out " +
							"writes on the partition",
					},
				},
			}))
		}
	}

	return stmts, nil
}

func alterReplicaIdentityStatement(table schema.SchemaQualifiedName, identity schema.ReplicaIdentity) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s REPLICA IDENTITY %s", alterTablePrefix(table), identity),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards: []MigrationHazard{{
			Type:    MigrationHazardTypeCorrectness,
			Message: "Changing replica identity may change the behavior of processes dependent on logical replication",
		}},
	})
}

func (t *tableSQLVertexGenerator) GetSQLVertexId(table schema.Table, diffType diffType) sqlVertexId {
	return buildTableVertexId(table.SchemaQualifiedName, diffType)
}

func buildTableVertexId(name schema.SchemaQualifiedName, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("table", name.GetFQEscapedName(), diffType)
}

// buildRelationKindVertexId maps a relation kind to the vertex of the generator that emits that
// relation's statement, so a dependency edge can point at the right statement. The view generator
// emits CREATE VIEW under the table vertex id (so a view is ordered with the tables it reads) and
// DROP VIEW under the view vertex id; a materialized view uses its own vertex id throughout.
func buildRelationKindVertexId(kind schema.RelationKind, name schema.SchemaQualifiedName, diffType diffType) sqlVertexId {
	switch kind {
	case schema.RelationKindView:
		if diffType == diffTypeDelete {
			return buildViewVertexId(name, diffType)
		}
		return buildTableVertexId(name, diffType)
	case schema.RelationKindMaterializedView:
		return buildMaterializedViewVertexId(name, diffType)
	default:
		// Ordinary and partitioned tables share the table generator.
		return buildTableVertexId(name, diffType)
	}
}

// buildRelationVertexId maps a relation referenced by a routine's signature to its SQL vertex.
func buildRelationVertexId(relation schema.RelationDependency, diffType diffType) sqlVertexId {
	return buildRelationKindVertexId(relation.Kind, relation.SchemaQualifiedName, diffType)
}

// buildDependencyVertexId maps a view/materialized-view dependency to its SQL vertex.
func buildDependencyVertexId(dep schema.TableDependency, diffType diffType) sqlVertexId {
	return buildRelationKindVertexId(dep.Kind, dep.SchemaQualifiedName, diffType)
}

func (t *tableSQLVertexGenerator) GetAddAlterDependencies(table, oldTable schema.Table) ([]dependency, error) {
	deps := []dependency{
		mustRun(t.GetSQLVertexId(table, diffTypeAddAlter)).after(t.GetSQLVertexId(table, diffTypeDelete)),
	}

	if table.ParentTable != nil {
		deps = append(deps,
			mustRun(t.GetSQLVertexId(table, diffTypeAddAlter)).after(buildTableVertexId(*table.ParentTable, diffTypeAddAlter)),
		)
	}
	// A column default or generation expression is resolved when the table or column is created/altered:
	// a function it calls must exist first. Re-emitting a default that already exists would make an
	// unchanged table (whose add/alter vertex carries no statements) wait for a function that
	// reads it, closing a cycle through both no-op vertices.
	isNewTable := cmp.Equal(oldTable, schema.Table{})
	oldColumnsByName := buildSchemaObjByNameMap(oldTable.Columns)
	for _, column := range table.Columns {
		emitsDefaultOrDefinition := isNewTable
		if !emitsDefaultOrDefinition {
			oldColumn, columnExisted := oldColumnsByName[column.GetName()]
			emitsDefaultOrDefinition = !columnExisted ||
				(oldColumn.Default != column.Default && column.Default != "") ||
				writesExpression(oldColumn, column) || isRecreated(oldColumn, column)
		}
		if !emitsDefaultOrDefinition {
			continue
		}
		for _, function := range column.DefaultDependsOnFunctions {
			if !t.addedFunctionNames[function.GetName()] {
				continue
			}
			deps = append(deps,
				mustRun(t.GetSQLVertexId(table, diffTypeAddAlter)).after(buildFunctionVertexId(function, diffTypeAddAlter)),
			)
		}
	}
	newColumnsByName := buildSchemaObjByNameMap(table.Columns)
	for _, old := range oldTable.Columns {
		if new, isKept := newColumnsByName[old.Name]; !isKept || old.GeneratedColumnType == "" || new.GeneratedColumnType != "" {
			continue
		}
		// The expression goes before a function that only it calls.
		for _, function := range old.DefaultDependsOnFunctions {
			if t.droppedFunctionNames[function.GetName()] {
				deps = append(deps, mustRun(t.GetSQLVertexId(table, diffTypeAddAlter)).before(buildFunctionVertexId(function, diffTypeDelete)))
			}
		}
	}
	// A table's policy creates and replacements are not its statements and add no dependency here:
	// they have their own vertex (tablePoliciesSQLVertexGenerator), so what they name does not hold
	// back the table, nor anything ordered after it.
	return deps, nil
}

func getDangerousNotNullAlters(alteredCols []columnDiff, newSchemaCCs []schema.CheckConstraint, oldSchemaCCs []schema.CheckConstraint) []columnDiff {
	var ccs []schema.CheckConstraint
	ccs = append(ccs, newSchemaCCs...)
	ccs = append(ccs, oldSchemaCCs...)

	// A dangerous not null alter is an alter that changes a column from nullable to not null, but does not have a
	// valid NOT NULL check constraint backing it
	safeColsByName := make(map[string]bool)
	for _, cc := range ccs {
		if isValidNotNullCC(cc) {
			safeColsByName[cc.KeyColumns[0]] = true
		}
	}

	var dangerousNotNullAlters []columnDiff
	for _, colDiff := range alteredCols {
		if changesGenerationExpression(colDiff.old, colDiff.new) || isRecreated(colDiff.old, colDiff.new) {
			// A check constraint added before the alter would test the old values.
			continue
		}
		if colDiff.old.IsNullable && !colDiff.new.IsNullable && !safeColsByName[colDiff.new.Name] {
			dangerousNotNullAlters = append(dangerousNotNullAlters, colDiff)
		}
	}

	return dangerousNotNullAlters
}

var (
	// isValidNotNullCCRegex is a regex that matches a valid NOT NULL check constraint. It's covers the simplest case,
	// so we might have to improve it in the future.
	// Notably, a false positive is much worse than a false negative because a false negative will result in an unnecessary
	// check constraint being built, but a false positive will result in a column being changed to `NOT NULL` without
	// a backing check constraint or a warning to the user. We should be very conservative with this regex: it accepts
	// one column name, quoted or not, and nothing else. A function of the column can hold for a NULL column.
	isNotNullCCRegex = regexp.MustCompile(`^\(*("([^"]|"")+"|[a-z_][a-z0-9_]*) IS NOT NULL\)*$`)
)

func isValidNotNullCC(cc schema.CheckConstraint) bool {
	if len(cc.KeyColumns) != 1 {
		return false
	}
	if !cc.IsValid {
		return false
	}
	return isNotNullCCRegex.MatchString(cc.Expression)
}

func buildTempNotNullConstraint(randReader io.Reader, colDiff columnDiff) (schema.CheckConstraint, error) {
	uuid, err := pgidentifier.RandomUUID(randReader)
	if err != nil {
		return schema.CheckConstraint{}, fmt.Errorf("generating uuid: %w", err)
	}
	return schema.CheckConstraint{
		Name:               fmt.Sprintf("%snn_%s", tmpObjNamePrefix, uuid),
		KeyColumns:         []string{colDiff.new.Name},
		Expression:         fmt.Sprintf("%s IS NOT NULL", schema.EscapeIdentifier(colDiff.new.Name)),
		IsValid:            true,
		IsInheritable:      true,
		DependsOnFunctions: nil,
	}, nil
}

func (t *tableSQLVertexGenerator) GetDeleteDependencies(table schema.Table) ([]dependency, error) {
	var deps []dependency
	if table.ParentTable != nil {
		deps = append(deps,
			mustRun(t.GetSQLVertexId(table, diffTypeDelete)).after(buildTableVertexId(*table.ParentTable, diffTypeDelete)),
		)
	}
	deps = append(deps, policyFunctionDeleteDependencies(table, t.droppedRelationsByName)...)
	return deps, nil
}

// policyFunctionDeleteDependencies orders a table's drop before the drop of every function its
// policies call and of every relation they read that the plan drops: a policy lives and dies with
// its table, so what it reads may only be dropped after the policy is gone. A relation the plan
// keeps is left out: its delete vertex drops nothing, and since it precedes the relation's own
// alter, an edge to it would hold that alter back behind this drop for no reason.
func policyFunctionDeleteDependencies(table schema.Table, droppedRelationsByName map[string]bool) []dependency {
	var deps []dependency
	for _, policy := range table.Policies {
		for _, depFunction := range policy.DependsOnFunctions {
			deps = append(deps, mustRun(buildTableVertexId(table.SchemaQualifiedName, diffTypeDelete)).before(buildFunctionVertexId(depFunction, diffTypeDelete)))
		}
		for _, depRelation := range policy.DependsOnRelations {
			if depRelation.GetName() == table.GetName() || !droppedRelationsByName[depRelation.GetName()] {
				continue
			}
			deps = append(deps, mustRun(buildTableVertexId(table.SchemaQualifiedName, diffTypeDelete)).before(buildRelationVertexId(depRelation, diffTypeDelete)))
		}
	}
	return deps
}

// droppedRelationNames returns the names of the tables, views and materialized views the plan drops,
// including the ones it drops to re-create.
func droppedRelationNames(
	tableDiffs listDiff[schema.Table, tableDiff],
	viewDiffs listDiff[schema.View, viewDiff],
	materializedViewDiffs listDiff[schema.MaterializedView, materializedViewDiff],
) map[string]bool {
	dropped := make(map[string]bool)
	for _, t := range tableDiffs.deletes {
		dropped[t.GetName()] = true
	}
	for _, v := range viewDiffs.deletes {
		dropped[v.GetName()] = true
	}
	for _, mv := range materializedViewDiffs.deletes {
		dropped[mv.GetName()] = true
	}
	return dropped
}

type columnSQLVertexGenerator struct {
	tableName schema.SchemaQualifiedName
	// serverVersionNum is the version of the server the plan runs on.
	serverVersionNum int
	// hasCheckConstraint is whether the table has a check constraint before the plan. One the plan adds
	// comes after the expression of a virtual column (see checkConstraintSQLVertexGenerator).
	hasCheckConstraint bool
	// isNamedByPublication is whether a publication names the table.
	isNamedByPublication bool
	// addedColumnsByName holds the columns the plan adds to the table.
	addedColumnsByName map[string]schema.Column
	// alteredColumnsByName holds the columns that stay.
	alteredColumnsByName map[string]columnDiff
	// previousAddedColumnByName maps each column the plan adds to the added column that runs right
	// before it (see addedColumnsInAddOrder).
	previousAddedColumnByName map[string]string
	// unprovenIndexesByColumn holds the old indexes that stay while a column they read changes and that
	// might refuse its new values (see unprovenIndexesByColumn).
	unprovenIndexesByColumn map[string][]string
	targetSequences         []schema.Sequence
	// domainDefaultCanDraw is whether a domain that the table uses has a default that is not known to draw from no
	// sequence. A column without a default of its own takes the one of its domain.
	domainDefaultCanDraw bool
	notNullNames         notNullConstraintNames
}

// newColumnSQLVertexGenerator builds the column generator of a table the plan keeps.
func newColumnSQLVertexGenerator(diff tableDiff, serverVersionNum int, droppedIndexes []schema.Index, targetSequences []schema.Sequence, targetDomains []schema.Domain, notNullNames notNullConstraintNames) (sqlVertexGenerator[schema.Column, columnDiff], error) {
	addOrder, err := addedColumnsInAddOrder(diff.new, diff.columnsDiff.adds)
	if err != nil {
		return nil, fmt.Errorf("ordering the columns added to %s: %w", diff.new.GetFQEscapedName(), err)
	}
	previousAddedColumnByName := make(map[string]string)
	for i := 1; i < len(addOrder); i++ {
		previousAddedColumnByName[addOrder[i]] = addOrder[i-1]
	}
	return legacyToNewSqlVertexGenerator[schema.Column, columnDiff](&columnSQLVertexGenerator{
		tableName:                 diff.new.SchemaQualifiedName,
		serverVersionNum:          serverVersionNum,
		hasCheckConstraint:        len(diff.old.CheckConstraints) > 0,
		isNamedByPublication:      diff.old.IsNamedByPublication,
		addedColumnsByName:        buildSchemaObjByNameMap(diff.columnsDiff.adds),
		alteredColumnsByName:      buildDiffByNameMap[schema.Column, columnDiff](diff.columnsDiff.alters),
		previousAddedColumnByName: previousAddedColumnByName,
		unprovenIndexesByColumn:   unprovenIndexesByColumn(diff, droppedIndexes),
		targetSequences:           targetSequences,
		domainDefaultCanDraw: slices.ContainsFunc(targetDomains, func(d schema.Domain) bool {
			return d.Default != "" && !d.DefaultDrawsNothing && dependsOnDomain(diff.new.DependsOnDomains, d.GetName())
		}),
		notNullNames: notNullNames,
	}), nil
}

// addedColumnVertex is a column the plan adds to an existing table, placed by its position in the
// target table.
type addedColumnVertex struct {
	name     string
	position int
}

func (v addedColumnVertex) GetId() string {
	return v.name
}

// addedColumnsInAddOrder returns the names of the columns the plan adds to an existing table in the
// order their ADD COLUMN statements run. A column comes after every added column its generation
// expression reads, since PostgreSQL refuses the ADD COLUMN before they exist; among the columns
// those dependencies leave free, the one declared first in the target goes first. ADD COLUMN
// appends, so this keeps the target's physical order wherever the dependencies allow it, and the
// target order never outranks a dependency.
func addedColumnsInAddOrder(newTable schema.Table, addedColumns []schema.Column) ([]string, error) {
	added := buildSchemaObjByNameMap(addedColumns)
	g := graph.NewGraph[addedColumnVertex]()
	for position, c := range newTable.Columns {
		if _, ok := added[c.GetName()]; ok {
			g.AddVertex(addedColumnVertex{name: c.GetName(), position: position})
		}
	}
	for _, c := range addedColumns {
		for _, read := range c.GenerationDependsOnColumns {
			if !g.HasVertexWithId(read) {
				// The column already exists, so nothing orders the add against it.
				continue
			}
			if err := g.AddEdge(read, c.GetName()); err != nil {
				return nil, fmt.Errorf("ordering %q after the column %q it reads: %w", c.GetName(), read, err)
			}
		}
	}
	vertices, err := g.TopologicallySortWithPriority(func(v1, v2 addedColumnVertex) bool {
		return v1.position > v2.position
	})
	if err != nil {
		return nil, err
	}
	var names []string
	for _, v := range vertices {
		names = append(names, v.name)
	}
	return names, nil
}

func (csg *columnSQLVertexGenerator) Add(column schema.Column) ([]Statement, error) {
	stmt := keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s ADD COLUMN %s", alterTablePrefix(csg.tableName), buildColumnDefinition(column, csg.notNullNames.toWrite(csg.tableName, column.Name))),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
	if newColumnRequiresFullTableRewrite(column) {
		stmt.Hazards = append(stmt.Hazards, migrationHazardNewColumnFullTableRewrite)
	}
	stmts := []Statement{stmt}
	stmts = append(stmts, commentDDLForAdd(commentTargetColumn(csg.tableName, column.Name), column.Description)...)
	return stmts, nil
}

func newColumnRequiresFullTableRewrite(column schema.Column) bool {
	// A stored generated column requires computing the expression for every existing row, causing a
	// full table rewrite. A virtual one is computed on read, so adding it does not rewrite the
	// table.
	if column.GeneratedColumnType == schema.GeneratedColumnTypeStored {
		return true
	}
	// Columns with defaults use PostgreSQL's "fast default" optimization (PostgreSQL 11+) for
	// constant defaults, which avoids a full table rewrite. We can't reliably detect volatile
	// defaults (e.g., now()) from schema comparison, but they're rare. Identity columns also
	// don't require a full table rewrite.
	return false
}

func (csg *columnSQLVertexGenerator) Delete(column schema.Column) ([]Statement, error) {
	return []Statement{stopFor(droppedColumn{table: csg.tableName, column: column, drop: csg.dropStatement(column)})}, nil
}

func (csg *columnSQLVertexGenerator) dropStatement(column schema.Column) Statement {
	return Statement{
		DDL:         fmt.Sprintf("%s DROP COLUMN %s", alterTablePrefix(csg.tableName), schema.EscapeIdentifier(column.Name)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}
}

func (csg *columnSQLVertexGenerator) Alter(diff columnDiff) ([]Statement, error) {
	if diff.oldOrdering != diff.newOrdering {
		return nil, fmt.Errorf("old=%d; new=%d: %w", diff.oldOrdering, diff.newOrdering, ErrColumnOrderingChanged)
	}
	oldColumn, newColumn := diff.old, diff.new
	if isRecreated(oldColumn, newColumn) {
		add, err := csg.Add(newColumn)
		if err != nil {
			return nil, err
		}
		return []Statement{stopFor(recreatedColumn{table: csg.tableName, old: oldColumn, new: newColumn, drop: csg.dropStatement(oldColumn), add: add})}, nil
	}
	if err := csg.refuseUnplannedChange(oldColumn, newColumn); err != nil {
		return nil, err
	}
	var stmts []Statement
	alterColumnPrefix := fmt.Sprintf("%s ALTER COLUMN %s", alterTablePrefix(csg.tableName), schema.EscapeIdentifier(newColumn.Name))

	// The new expression comes before a "NOT NULL" that only it satisfies, and after dropping one that only
	// the old expression satisfies.
	if losesExpression(oldColumn, newColumn) {
		if csg.serverVersionNum < dropExpressionMinServerVersion {
			return nil, fmt.Errorf("making generated column %s of table %s a plain one: after DROP EXPRESSION, PostgreSQL 14 "+
				"drops the column together with a function or a type that the expression used. PostgreSQL 15 does not: %w",
				schema.EscapeIdentifier(newColumn.Name), csg.tableName.GetFQEscapedName(), ErrNotImplemented)
		}
		// Every other property of a generated column is fixed until then.
		stmts = append(stmts, keepsStoredData(Statement{
			DDL:         fmt.Sprintf("%s DROP EXPRESSION", alterColumnPrefix),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}))
	}
	becomesNullable := !oldColumn.IsNullable && newColumn.IsNullable
	var setExpressionStmts []Statement
	if changesGenerationExpression(oldColumn, newColumn) {
		var err error
		setExpressionStmts, err = csg.setExpressionStatements(newColumn)
		if err != nil {
			return nil, err
		}
	}
	if !becomesNullable {
		stmts = append(stmts, setExpressionStmts...)
	}

	// Adding a "NOT NULL" constraint must come before updating a column to be an identity column, otherwise
	// the add statement will fail because a column must be non-nullable to become an identity column.
	if oldColumn.IsNullable != newColumn.IsNullable && !newColumn.IsNullable {
		setNotNull := fmt.Sprintf("%s SET NOT NULL", alterColumnPrefix)
		if name := csg.notNullNames.toWrite(csg.tableName, newColumn.Name); name != "" {
			setNotNull = fmt.Sprintf("%s NOT NULL %s", addConstraintPrefix(csg.tableName, name), schema.EscapeIdentifier(newColumn.Name))
		}
		stmts = append(stmts, keepsStoredData(Statement{
			DDL:         setNotNull,
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}))
	}

	// Drop the default before type conversion. This will allow type conversions
	// between incompatible types if the previous column has a default and the new column is dropping its default.
	// It also must be dropped before an identity is added to the column, otherwise adding the identity errors
	// with "a default already exists."
	//
	// To keep the code simpler, put dropping the default before updating the column identity AND dropping the default.
	// There is an argument to drop the default after removing the not null constraint, since writes will continue to succeed
	// on columns migrating from not-null and a default to nullable with no default; however, this would not work
	// for the case where an identity is being added to the column.
	//
	// PostgreSQL converts a default together with the type and only by a cast. Where the values need more than
	// that, a default that changes goes first.
	convertsDefault := !changesColumnType(oldColumn, newColumn) || preservesValues(oldColumn, newColumn) || oldColumn.Default == newColumn.Default
	if len(oldColumn.Default) > 0 && (len(newColumn.Default) == 0 || !convertsDefault) {
		dropDefault := Statement{
			DDL:         fmt.Sprintf("%s DROP DEFAULT", alterColumnPrefix),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}
		if newColumn.Default == "" && newColumn.Identity == nil && newColumn.HasUserDefinedType && csg.domainDefaultCanDraw {
			dropDefault = stopFor(unprovenDefault{holder: columnObject(csg.tableName, newColumn.Name), option: optionDropDefault, set: dropDefault})
		} else {
			dropDefault = keepsStoredData(dropDefault)
		}
		stmts = append(stmts, dropDefault)
	}

	stmts = append(stmts, csg.buildUpdateIdentityStatements(oldColumn, newColumn)...)

	// Removing a "NOT NULL" constraint must come after updating a column to no longer be an identity column, otherwise
	// the "DROP NOT NULL" statement will fail because the column will still be an identity column.
	if becomesNullable {
		stmts = append(stmts, keepsStoredData(Statement{
			DDL:         fmt.Sprintf("%s DROP NOT NULL", alterColumnPrefix),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}))
		stmts = append(stmts, setExpressionStmts...)
	}

	if changesColumnType(oldColumn, newColumn) {
		var hazards []MigrationHazard
		if indexes := csg.unprovenIndexesByColumn[newColumn.Name]; len(indexes) > 0 {
			hazards = append(hazards, migrationHazardNewValuesMightBeRefused(indexes))
		}
		changeType := typeChangeStatement(csg.tableName, newColumn, fmt.Sprintf("%s::%s", schema.EscapeIdentifier(newColumn.Name), newColumn.Type))
		changeType.Hazards = append(changeType.Hazards, hazards...)
		if preservesValues(oldColumn, newColumn) {
			changeType = keepsStoredData(changeType)
		} else {
			changeType = stopFor(changedType{table: csg.tableName, old: oldColumn, new: newColumn, hazards: hazards})
		}
		stmts = append(stmts,
			[]Statement{
				changeType,
				// When "SET TYPE" is used to alter a column, that column's statistics are removed, which could
				// affect query plans. In order to mitigate the effect on queries, re-generate the statistics for the
				// column before continuing with the migration.
				csg.analyzeStatement(newColumn),
			}...)
	}

	if oldColumn.Default != newColumn.Default && len(newColumn.Default) > 0 {
		// Set the default after the type conversion. This will allow type conversions
		// between incompatible types if the previous column has no default and the new column has a default
		stmts = append(stmts, setDefaultStatement(csg.tableName, oldColumn, newColumn, csg.targetSequences))
	}

	stmts = append(stmts, csg.notNullNames.renameStatements(csg.tableName, newColumn.Name)...)
	stmts = append(stmts, commentDDLForAlter(commentTargetColumn(csg.tableName, newColumn.Name), oldColumn.Description, newColumn.Description)...)

	return stmts, nil
}

func (csg *columnSQLVertexGenerator) analyzeStatement(column schema.Column) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("ANALYZE %s (%s)", csg.tableName.GetFQEscapedName(), schema.EscapeIdentifier(column.Name)),
		Timeout:     statementTimeoutAnalyzeColumn,
		LockTimeout: lockTimeoutDefault,
		Hazards: []MigrationHazard{
			{
				Type: MigrationHazardTypeImpactsDatabasePerformance,
				Message: "Running analyze will read rows from the table, putting increased load " +
					"on the database and consuming database resources. It won't prevent reads/writes to " +
					"the table, but it could affect performance when executing queries.",
			},
		},
	})
}

// refuseUnplannedChange fails the plan when a column changes in a way Alter has no statement for, so
// that a property the schema carries cannot change without a word. A property Alter plans is listed
// here beside the statement that plans it.
func (csg *columnSQLVertexGenerator) refuseUnplannedChange(old, new schema.Column) error {
	oldCopy := old
	// PostgreSQL refuses the USING clause a type change is planned with for a generated column.
	if changesColumnType(old, new) && new.GeneratedColumnType == "" {
		oldCopy.Type, oldCopy.Collation = new.Type, new.Collation
	}
	oldCopy.Default = new.Default
	oldCopy.IsNullable = new.IsNullable
	oldCopy.Identity = new.Identity
	oldCopy.Description = new.Description
	if changesGenerationExpression(old, new) {
		oldCopy.GenerationExpression = new.GenerationExpression
	}
	if losesExpression(old, new) {
		oldCopy.GeneratedColumnType, oldCopy.GenerationExpression = "", ""
	}
	// These follow from the properties above, or from how the rows are stored.
	oldCopy.GenerationDependsOnColumns = new.GenerationDependsOnColumns
	oldCopy.DefaultDependsOnFunctions = new.DefaultDependsOnFunctions
	oldCopy.DefaultDrawsNothing = new.DefaultDrawsNothing
	oldCopy.HasMissingValOptimization = new.HasMissingValOptimization
	oldCopy.HasUserDefinedType = new.HasUserDefinedType
	oldCopy.Size = new.Size
	if d := cmp.Diff(oldCopy, new); d != "" {
		return fmt.Errorf("altering column %s of table %s to resolve the following diff %s: %w",
			schema.EscapeIdentifier(new.Name), csg.tableName.GetFQEscapedName(), d, ErrNotImplemented)
	}
	return nil
}

// typeChangedColumnNames returns the names of the columns whose type the plan changes.
func typeChangedColumnNames(diff tableDiff) map[string]bool {
	names := make(map[string]bool)
	for _, d := range diff.columnsDiff.alters {
		if changesColumnType(d.old, d.new) {
			names[d.old.Name] = true
		}
	}
	return names
}

// changesColumnType reports whether altering old into new runs ALTER COLUMN ... TYPE: its type or
// its collation changes.
func changesColumnType(old, new schema.Column) bool {
	return !strings.EqualFold(old.Type, new.Type) ||
		!strings.EqualFold(old.Collation.GetFQEscapedName(), new.Collation.GetFQEscapedName())
}

// typeChangeStatement computes the values of the column's new type with the expression.
func typeChangeStatement(table schema.SchemaQualifiedName, new schema.Column, expression string) Statement {
	collationModifier := ""
	if !new.Collation.IsEmpty() {
		collationModifier = fmt.Sprintf("COLLATE %s ", new.Collation.GetFQEscapedName())
	}
	return Statement{
		DDL: fmt.Sprintf("%s ALTER COLUMN %s SET DATA TYPE %s %susing %s",
			alterTablePrefix(table), schema.EscapeIdentifier(new.Name), new.Type, collationModifier, expression),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards: []MigrationHazard{{
			Type: MigrationHazardTypeAcquiresAccessExclusiveLock,
			Message: "This will completely lock the table while the data is being re-written. " +
				"The duration of this conversion depends on if the type conversion is trivial " +
				"or not. A non-trivial conversion will require a table rewrite. A trivial " +
				"conversion is one where the binary values are coercible and the column " +
				"contents are not changing.",
		}},
	}
}

func (csg *columnSQLVertexGenerator) buildUpdateIdentityStatements(old, new schema.Column) []Statement {
	if cmp.Equal(old.Identity, new.Identity) {
		return nil
	}

	// Drop the old identity
	if new.Identity == nil {
		// ALTER [ COLUMN ] column_name DROP IDENTITY [ IF EXISTS ]
		return []Statement{stopFor(droppedIdentity{table: csg.tableName, column: old, drop: Statement{
			DDL:         fmt.Sprintf("%s DROP IDENTITY", csg.alterColumnPrefix(old)),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}})}
	}

	// Add the new identity
	if old.Identity == nil {
		// ALTER [ COLUMN ] column_name ADD GENERATED { ALWAYS | BY DEFAULT } AS IDENTITY [ ( sequence_options ) ]
		return []Statement{stopFor(nextValueOfIdentity(csg.tableName, old, new))}
	}

	if changesNextValues(*old.Identity, *new.Identity) {
		return []Statement{stopFor(nextValueOfIdentity(csg.tableName, old, new))}
	}
	return []Statement{keepsStoredData(Statement{
		DDL:         alterIdentityDDL(csg.tableName, old, new),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}
}

func addIdentityDDL(table schema.SchemaQualifiedName, new schema.Column) string {
	return fmt.Sprintf("%s ALTER COLUMN %s ADD %s", alterTablePrefix(table), schema.EscapeIdentifier(new.Name), buildColumnIdentityDefinition(*new.Identity))
}

func setDefaultDDL(table schema.SchemaQualifiedName, new schema.Column) string {
	return fmt.Sprintf("%s ALTER COLUMN %s SET DEFAULT %s", alterTablePrefix(table), schema.EscapeIdentifier(new.Name), new.Default)
}

func alterIdentityDDL(table schema.SchemaQualifiedName, old, new schema.Column) string {
	var modifications []string
	if old.Identity.Type != new.Identity.Type {
		modifications = append(modifications, fmt.Sprintf("\tSET GENERATED %s", columnIdentityTypeToModifier(new.Identity.Type)))
	}
	if old.Identity.Increment != new.Identity.Increment {
		modifications = append(modifications, fmt.Sprintf("\tSET INCREMENT BY %d", new.Identity.Increment))
	}
	if old.Identity.MinValue != new.Identity.MinValue {
		modifications = append(modifications, fmt.Sprintf("\tSET MINVALUE %d", new.Identity.MinValue))
	}
	if old.Identity.MaxValue != new.Identity.MaxValue {
		modifications = append(modifications, fmt.Sprintf("\tSET MAXVALUE %d", new.Identity.MaxValue))
	}
	if old.Identity.StartValue != new.Identity.StartValue {
		modifications = append(modifications, fmt.Sprintf("\tSET START %d", new.Identity.StartValue))
	}
	if old.Identity.CacheSize != new.Identity.CacheSize {
		modifications = append(modifications, fmt.Sprintf("\tSET CACHE %d", new.Identity.CacheSize))
	}
	if old.Identity.Cycle != new.Identity.Cycle {
		cycleModifier := ""
		if !new.Identity.Cycle {
			cycleModifier = "NO "
		}
		modifications = append(modifications, fmt.Sprintf("\tSET %sCYCLE", cycleModifier))
	}
	// ALTER [ COLUMN ] column_name { SET GENERATED { ALWAYS | BY DEFAULT } | SET sequence_option | RESTART [ [ WITH ] restart ] } [...]
	return fmt.Sprintf("%s ALTER COLUMN %s\n%s", alterTablePrefix(table), schema.EscapeIdentifier(new.Name), strings.Join(modifications, "\n"))
}

func (csg *columnSQLVertexGenerator) alterColumnPrefix(col schema.Column) string {
	return fmt.Sprintf("%s ALTER COLUMN %s", alterTablePrefix(csg.tableName), schema.EscapeIdentifier(col.Name))
}

func (csg *columnSQLVertexGenerator) GetSQLVertexId(column schema.Column, diffType diffType) sqlVertexId {
	return buildColumnVertexId(column.Name, diffType)
}

func buildColumnVertexId(columnName string, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("column", columnName, diffType)
}

func (csg *columnSQLVertexGenerator) GetAddAlterDependencies(col, old schema.Column) ([]dependency, error) {
	deps := []dependency{
		mustRun(csg.GetSQLVertexId(col, diffTypeDelete)).before(csg.GetSQLVertexId(col, diffTypeAddAlter)),
	}
	if previous, ok := csg.previousAddedColumnByName[col.GetName()]; ok {
		deps = append(deps, mustRun(csg.GetSQLVertexId(col, diffTypeAddAlter)).after(buildColumnVertexId(previous, diffTypeAddAlter)))
	}
	id := csg.GetSQLVertexId(col, diffTypeAddAlter)
	_, isAdded := csg.addedColumnsByName[col.Name]
	if isAdded || writesExpression(old, col) {
		for _, read := range col.GenerationDependsOnColumns {
			_, readsAdded := csg.addedColumnsByName[read]
			altered := csg.alteredColumnsByName[read]
			// The new expression may read a column the plan adds, unless both are added (see
			// addedColumnsInAddOrder), and it cannot read one that is still generated.
			if (readsAdded && !isAdded) || losesExpression(altered.old, altered.new) || isRecreated(altered.old, altered.new) {
				deps = append(deps, mustRun(id).after(buildColumnVertexId(read, diffTypeAddAlter)))
			}
		}
	}
	if losesExpression(old, col) || changesGenerationExpression(old, col) {
		// PostgreSQL refuses to drop a column, or to change its type, while a generated one reads it.
		for _, read := range old.GenerationDependsOnColumns {
			altered := csg.alteredColumnsByName[read]
			if isRecreated(altered.old, altered.new) || (losesExpression(old, col) && changesColumnType(altered.old, altered.new)) {
				deps = append(deps, mustRun(id).before(buildColumnVertexId(read, diffTypeAddAlter)))
			}
		}
	}
	return deps, nil
}

func (csg *columnSQLVertexGenerator) GetDeleteDependencies(_ schema.Column) ([]dependency, error) {
	return nil, nil
}

type renameConflictingIndexSQLVertexGenerator struct {
	// randReader is used to seed randomly generated identifiers.
	randReader io.Reader
	// indexesInOldSchemaByName is a map of index name to the index in the old schema
	// It is used to identify if an index has been re-created
	oldSchemaIndexesByName map[string]schema.Index
	indexRenamesByOldName  map[string]string
	sqlVertexGenerator[schema.Index, indexDiff]
}

func newRenameConflictingIndexSQLVertexGenerator(randReader io.Reader, oldSchemaIndexesByName map[string]schema.Index) *renameConflictingIndexSQLVertexGenerator {
	rsg := &renameConflictingIndexSQLVertexGenerator{
		randReader:             randReader,
		oldSchemaIndexesByName: oldSchemaIndexesByName,
		indexRenamesByOldName:  make(map[string]string),
	}
	generator := legacyToNewSqlVertexGenerator[schema.Index, indexDiff](rsg)
	rsg.sqlVertexGenerator = generator
	return rsg
}

func (rsg *renameConflictingIndexSQLVertexGenerator) Add(index schema.Index) ([]Statement, error) {
	if oldIndex, indexIsBeingRecreated := rsg.oldSchemaIndexesByName[index.GetName()]; !indexIsBeingRecreated {
		return nil, nil
	} else if oldIndex.IsPk() && index.IsPk() {
		// Don't bother renaming if both are primary keys, since the new index will need to be created after the old
		// index because we can't have two primary keys at the same time.
		//
		// To make changing primary keys index-gap free (mostly online), we could build the underlying new primary key index,
		// drop the old primary constraint (and index), and then add the primary key constraint using the new index.
		// This would require us to split primary key constraint SQL generation from index SQL generation
		return nil, nil
	}

	newName, err := rsg.generateNonConflictingName(index)
	if err != nil {
		return nil, fmt.Errorf("generating non-conflicting name: %w", err)
	}

	rsg.indexRenamesByOldName[index.GetName()] = newName

	return []Statement{keepsStoredData(Statement{
		DDL:         fmt.Sprintf("ALTER INDEX %s RENAME TO %s", index.GetSchemaQualifiedName().GetFQEscapedName(), schema.EscapeIdentifier(newName)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}, nil
}

func (rsg *renameConflictingIndexSQLVertexGenerator) generateNonConflictingName(index schema.Index) (string, error) {
	uuid, err := pgidentifier.RandomUUID(rsg.randReader)
	if err != nil {
		return "", fmt.Errorf("generating RandomUUID: %w", err)
	}

	prefix := fmt.Sprintf("%sidx_", tmpObjNamePrefix)
	suffix := fmt.Sprintf("_%s", uuid)
	prefixAndSuffixSize := len(prefix) + len(suffix)

	idxNameTruncationIdx := len(index.Name)
	if len(index.Name) > maxPostgresIdentifierSize-prefixAndSuffixSize {
		idxNameTruncationIdx = maxPostgresIdentifierSize - prefixAndSuffixSize
	}

	return fmt.Sprintf("%s%s%s", prefix, index.Name[:idxNameTruncationIdx], suffix), nil
}

// rename gets the rename for the index if it exists, otherwise it returns an empty string and false.
// It returns the UNESCAPED identifier.
func (rsg *renameConflictingIndexSQLVertexGenerator) rename(index schema.Index) (string, bool) {
	rename, ok := rsg.indexRenamesByOldName[index.GetName()]
	if !ok {
		return "", false
	}
	return rename, true
}

func (rsg *renameConflictingIndexSQLVertexGenerator) Delete(_ schema.Index) ([]Statement, error) {
	return nil, nil
}

func (rsg *renameConflictingIndexSQLVertexGenerator) Alter(_ indexDiff) ([]Statement, error) {
	return nil, nil
}

func (*renameConflictingIndexSQLVertexGenerator) GetSQLVertexId(index schema.Index, diffType diffType) sqlVertexId {
	return buildRenameConflictingIndexVertexId(index.GetSchemaQualifiedName(), diffType)
}

func (rsg *renameConflictingIndexSQLVertexGenerator) GetAddAlterDependencies(_, _ schema.Index) ([]dependency, error) {
	return nil, nil
}

func (rsg *renameConflictingIndexSQLVertexGenerator) GetDeleteDependencies(_ schema.Index) ([]dependency, error) {
	return nil, nil
}

func buildRenameConflictingIndexVertexId(indexName schema.SchemaQualifiedName, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("indexrename", indexName.GetName(), diffType)
}

type indexSQLVertexGenerator struct {
	// deletedTablesByName is a map of table name to the deleted tables (and partitions)
	deletedTablesByName map[string]schema.Table
	// addedTablesByName is a map of table name to the new tables (and partitions)
	// This is used to identify if hazards are necessary
	addedTablesByName map[string]schema.Table
	// tablesInNewSchemaByName is a map of table name to tables (and partitions) in the new schema.
	// These tables are not necessarily new. This is used to identify if the table is partitioned
	tablesInNewSchemaByName map[string]schema.Table
	// tableDiffsByName is a map of table name to the diff of a table the plan keeps
	tableDiffsByName map[string]tableDiff
	// addedIndexesByTableName holds the indexes the plan creates, by their table
	addedIndexesByTableName map[string][]schema.Index

	// deletedMaterializedViewsByName is a map of materialized view name to the deleted materialized views
	deletedMaterializedViewsByName map[string]schema.MaterializedView
	// addedMaterializedViewsByName is a map of materialized view name to the new materialized views
	// This is used to identify if hazards are necessary
	addedMaterializedViewsByName map[string]schema.MaterializedView
	// materializedViewsInNewSchemaByName is a map of materialized view name to materialized views in the new schema.
	// These materialized views are not necessarily new.
	materializedViewsInNewSchemaByName map[string]schema.MaterializedView

	// indexesInNewSchemaByName is a map of index name to the index
	// This is used to identify the parent index is a primary key
	indexesInNewSchemaByName map[string]schema.Index

	// renameSQLVertexGenerator is used to find renames
	renameSQLVertexGenerator *renameConflictingIndexSQLVertexGenerator
	// attachPartitionSQLVertexGenerator is used to find if a partition will be attached after an index builds
	attachPartitionSQLVertexGenerator *attachPartitionSQLVertexGenerator
	// planOptions contains plan generation options
	planOptions *planOptions
}

// wasOwningRelationDeleted returns true if the owning table or materialized view was deleted.
// If the owning relation was deleted, the index will be automatically dropped.
func (isg *indexSQLVertexGenerator) wasOwningRelationDeleted(index schema.Index) bool {
	switch index.OwningRelKind {
	case schema.RelKindMaterializedView:
		_, deleted := isg.deletedMaterializedViewsByName[index.OwningRelName.GetName()]
		return deleted
	default:
		_, deleted := isg.deletedTablesByName[index.OwningRelName.GetName()]
		return deleted
	}
}

// wasOwningRelationAdded returns true if the owning table or materialized view is newly added.
// Used to determine if index hazards should be stripped (new relations have no data).
func (isg *indexSQLVertexGenerator) wasOwningRelationAdded(index schema.Index) bool {
	switch index.OwningRelKind {
	case schema.RelKindMaterializedView:
		_, added := isg.addedMaterializedViewsByName[index.OwningRelName.GetName()]
		return added
	default:
		_, added := isg.addedTablesByName[index.OwningRelName.GetName()]
		return added
	}
}

// isOwningRelationInNewSchema returns true if the owning table or materialized view exists in the new schema.
func (isg *indexSQLVertexGenerator) isOwningRelationInNewSchema(index schema.Index) bool {
	switch index.OwningRelKind {
	case schema.RelKindMaterializedView:
		_, exists := isg.materializedViewsInNewSchemaByName[index.OwningRelName.GetName()]
		return exists
	default:
		_, exists := isg.tablesInNewSchemaByName[index.OwningRelName.GetName()]
		return exists
	}
}

func (isg *indexSQLVertexGenerator) Add(index schema.Index) ([]Statement, error) {
	stmts, err := isg.addIdxStmtsWithHazards(index)
	if err != nil {
		return stmts, err
	}

	if isg.wasOwningRelationAdded(index) {
		stmts = stripMigrationHazards(stmts...)
	}
	return stmts, nil
}

func (isg *indexSQLVertexGenerator) addIdxStmtsWithHazards(index schema.Index) ([]Statement, error) {
	var stmts []Statement

	if index.IsInvalid {
		return nil, fmt.Errorf("can't create an invalid index: %w", ErrNotImplemented)
	}

	if index.IsCreatedByItsConstraint() {
		return addConstraintWithItsIndexStatements(index), nil
	}

	isOnPartitionedTable, err := isg.isIndexOnPartitionedTable(index)
	if err != nil {
		return nil, err
	}
	if isOnPartitionedTable && index.Constraint != nil {
		// If it's associated with a constraint, the index will be created implicitly through the constraint
		// If we attempt to create the index and the primary key, it will throw an error about the relation already existing.
		// If the table is the base table of a partitioned table, the constraint should "ONLY" be added to the base
		//table. We can then concurrently build all of the partitioned indexes and attach them.
		// Without "ONLY", all the partitioned indexes will be automatically built
		stmts := []Statement{keepsStoredData(Statement{
			DDL:         fmt.Sprintf("ALTER TABLE ONLY %s ADD CONSTRAINT %s %s", index.OwningRelName.GetFQEscapedName(), index.Constraint.EscapedConstraintName, index.Constraint.ConstraintDef),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		})}
		stmts = append(stmts, commentDDLForAdd(commentTargetConstraint(index.Constraint.EscapedConstraintName, index.OwningRelName), index.Constraint.Description)...)
		stmts = append(stmts, commentDDLForAdd(commentTargetIndex(index.GetSchemaQualifiedName()), index.Description)...)
		return stmts, nil
	}

	// Only indexes on non-partitioned tables can be created concurrently
	concurrently := !isOnPartitionedTable && !isg.planOptions.noConcurrentIndexOps
	createIndexStmt, err := isg.buildCreateIndexStatement(index, concurrently, isOnPartitionedTable)
	if err != nil {
		return nil, fmt.Errorf("buildCreateIndexStatement: %w", err)
	}
	stmts = append(stmts, createIndexStmt)

	if index.Constraint != nil {
		addConstraintStmt, err := isg.addIndexConstraint(index)
		if err != nil {
			return nil, fmt.Errorf("generating add constraint statement: %w", err)
		}
		stmts = append(stmts, addConstraintStmt)
		stmts = append(stmts, commentDDLForAdd(commentTargetConstraint(index.Constraint.EscapedConstraintName, index.OwningRelName), index.Constraint.Description)...)
	}

	stmts = append(stmts, commentDDLForAdd(commentTargetIndex(index.GetSchemaQualifiedName()), index.Description)...)

	if index.ParentIdx != nil && isg.attachPartitionSQLVertexGenerator.isPartitionAlreadyAttachedBeforeIndexBuilds(index.OwningRelName) {
		// Only attach the index if the index is built after the table is partitioned. If the partition
		// hasn't already been attached, the index/constraint will be automatically attached when the table partition is
		// attached
		stmts = append(stmts, buildAttachIndex(index))
	}

	return stmts, nil
}

// addConstraintWithItsIndexStatements adds a constraint that creates its index (see
// schema.IndexConstraint.CreatesItsIndex). PostgreSQL has no online way to do that: the constraint can
// be neither attached to an index built before nor added NOT VALID.
func addConstraintWithItsIndexStatements(index schema.Index) []Statement {
	stmts := []Statement{keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s %s", addConstraintPrefix(index.OwningRelName, index.Constraint.EscapedConstraintName), index.Constraint.ConstraintDef),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards: []MigrationHazard{{
			Type: MigrationHazardTypeAcquiresAccessExclusiveLock,
			Message: "This will completely lock the table while the index of the constraint is built and " +
				"every row is checked. The duration scales with the size of your data, and PostgreSQL has no " +
				"online way to add such a constraint.",
		}},
	})}
	stmts = append(stmts, commentDDLForAdd(commentTargetConstraint(index.Constraint.EscapedConstraintName, index.OwningRelName), index.Constraint.Description)...)
	return append(stmts, commentDDLForAdd(commentTargetIndex(index.GetSchemaQualifiedName()), index.Description)...)
}

func (isg *indexSQLVertexGenerator) buildCreateIndexStatement(index schema.Index, concurrently bool, isOnPartitionedTable bool) (Statement, error) {
	if !concurrently {
		hazards := []MigrationHazard{migrationHazardIndexCreateAcquiresLock}
		if isOnPartitionedTable {
			// The partitioned table (base table) contains no data, so the index build should be very fast.
			// Exclude the lock hazard for this reason.
			hazards = nil
		}
		return keepsStoredData(Statement{
			DDL:         string(index.GetIndexDefStmt),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
			Hazards:     hazards,
		}), nil
	}
	concurrentCreateIdxStmt, err := index.GetIndexDefStmt.ToCreateIndexConcurrently()
	if err != nil {
		return Statement{}, fmt.Errorf("modifying index def statement to concurrently: %w", err)
	}
	return keepsStoredData(Statement{
		DDL:         concurrentCreateIdxStmt,
		LockTimeout: lockTimeoutDefault,
		Timeout:     statementTimeoutConcurrentIndexBuild,
		Hazards: []MigrationHazard{{
			Type: MigrationHazardTypeIndexBuild,
			Message: "This might affect database performance. " +
				"Concurrent index builds require a non-trivial amount of CPU, potentially affecting database performance. " +
				"They also can take a while but do not lock out writes.",
		}},
	}), nil
}

func (isg *indexSQLVertexGenerator) Delete(index schema.Index) ([]Statement, error) {
	stmts, err := isg.dropStatements(index)
	if err != nil || len(stmts) == 0 {
		return stmts, err
	}
	table := index.OwningRelName.GetName()
	changes := columnValueChanges(isg.tableDiffsByName[table])
	if oldIndexGoesFirst(index, isg.tablesInNewSchemaByName[table], changes) && isUniquenessReplaced(index, isg.addedIndexesByTableName[table]) {
		stmts[0].Hazards = append(stmts[0].Hazards, migrationHazardUniquenessGap)
	}
	return stmts, nil
}

func (isg *indexSQLVertexGenerator) dropStatements(index schema.Index) ([]Statement, error) {
	// An index will be dropped if its owning relation (table or materialized view) is dropped.
	if isg.wasOwningRelationDeleted(index) {
		return nil, nil
	}

	if index.ParentIdx != nil {
		if index.Constraint != nil && index.Constraint.IsLocal {
			// This creates a weird circular dependency that Postgres doesn't have any easy way of out.
			// You can't drop the parent index without dropping the local constraint. But if you try dropping the local
			// constraint, it will try to drop the partition of the index without dropping the shared index, which errors
			// because an individual index partition cannot be dropped. Only the whole index can be dropped
			// A workaround could be implemented with "CASCADE" if this ends up blocking users
			return nil, fmt.Errorf("dropping an index partition that backs a local constraint is not supported: %w", ErrNotImplemented)
		}
		// A partition of an index will be dropped when the parent index is dropped
		return nil, nil
	}

	// An index used by a primary key constraint/unique constraint cannot be dropped concurrently
	if index.Constraint != nil {
		// The index has been potentially renamed, which causes the constraint to be renamed. Use the updated name
		escapedConstraintName := index.Constraint.EscapedConstraintName
		if rename, hasRename := isg.renameSQLVertexGenerator.rename(index); hasRename {
			escapedConstraintName = schema.EscapeIdentifier(rename)
		}

		// Dropping the constraint will automatically drop the index. There is no way to drop
		// the constraint without dropping the index
		return []Statement{
			keepsStoredData(Statement{
				DDL: dropConstraintDDL(index.OwningRelName, escapedConstraintName),

				Timeout:     statementTimeoutDefault,
				LockTimeout: lockTimeoutDefault,
				Hazards: []MigrationHazard{
					migrationHazardIndexDroppedAcquiresLock,
					migrationHazardIndexDroppedQueryPerf,
				},
			}),
		}, nil
	}

	isOnPartitionedTable, err := isg.isIndexOnPartitionedTable(index)
	if err != nil {
		return nil, err
	}

	// The index has been potentially renamed. Use the updated name
	indexToDrop := index
	if rename, hasRename := isg.renameSQLVertexGenerator.rename(index); hasRename {
		indexToDrop.Name = rename
	}

	if isOnPartitionedTable || isg.planOptions.noConcurrentIndexOps {
		// Currently, postgres has no good way of dropping an index partition concurrently.
		return []Statement{keepsStoredData(Statement{
			DDL:         fmt.Sprintf("DROP INDEX %s", indexToDrop.GetSchemaQualifiedName().GetFQEscapedName()),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
			Hazards:     []MigrationHazard{migrationHazardIndexDroppedAcquiresLock, migrationHazardIndexDroppedQueryPerf},
		})}, nil
	}

	return []Statement{keepsStoredData(Statement{
		DDL:         fmt.Sprintf("DROP INDEX CONCURRENTLY %s", indexToDrop.GetSchemaQualifiedName().GetFQEscapedName()),
		Timeout:     statementTimeoutConcurrentIndexDrop,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardIndexDroppedQueryPerf},
	})}, nil
}

func (isg *indexSQLVertexGenerator) Alter(diff indexDiff) ([]Statement, error) {
	var stmts []Statement

	if isOnPartitionedTable, err := isg.isIndexOnPartitionedTable(diff.new); err != nil {
		return nil, err
	} else if isOnPartitionedTable && diff.old.IsInvalid && !diff.new.IsInvalid {
		// If the index is a partitioned index, it can be made valid automatically by attaching the index partitions
		diff.old.IsInvalid = diff.new.IsInvalid
	}

	if diff.old.Constraint == nil && diff.new.Constraint != nil {
		addConstraintStmt, err := isg.addIndexConstraint(diff.new)
		if err != nil {
			return nil, fmt.Errorf("generating add constraint statement: %w", err)
		}
		stmts = append(stmts, addConstraintStmt)
		stmts = append(stmts, commentDDLForAdd(commentTargetConstraint(diff.new.Constraint.EscapedConstraintName, diff.new.OwningRelName), diff.new.Constraint.Description)...)
		diff.old.Constraint = diff.new.Constraint
	}

	if diff.old.ParentIdx == nil && diff.new.ParentIdx != nil {
		stmts = append(stmts, buildAttachIndex(diff.new))
		diff.old.ParentIdx = diff.new.ParentIdx
	}

	// Mask Description fields: handled by explicit COMMENT statements emitted at the end.
	indexDescChanged := diff.old.Description != diff.new.Description
	diff.old.Description = diff.new.Description
	diff.old.Columns = diff.new.Columns // See buildIndexDiff.
	var oldConstraintDescChanged bool
	if diff.old.Constraint != nil && diff.new.Constraint != nil {
		oldConstraintDescChanged = diff.old.Constraint.Description != diff.new.Constraint.Description
		oldCon := *diff.old.Constraint
		oldCon.Description = diff.new.Constraint.Description
		diff.old.Constraint = &oldCon
	}

	if !cmp.Equal(diff.old, diff.new) {
		return nil, fmt.Errorf("index diff could not be resolved %s", cmp.Diff(diff.old, diff.new))
	}

	if indexDescChanged {
		stmts = append(stmts, commentOnStatement(commentTargetIndex(diff.new.GetSchemaQualifiedName()), diff.new.Description))
	}
	if oldConstraintDescChanged {
		stmts = append(stmts, commentOnStatement(commentTargetConstraint(diff.new.Constraint.EscapedConstraintName, diff.new.OwningRelName), diff.new.Constraint.Description))
	}

	return stmts, nil
}

func (isg *indexSQLVertexGenerator) isIndexOnPartitionedTable(index schema.Index) (bool, error) {
	// Materialized views cannot be partitioned
	if index.OwningRelKind == schema.RelKindMaterializedView {
		return false, nil
	}
	return isIndexOnPartitionedTable(isg.tablesInNewSchemaByName, index)
}

// Returns true if the table the index belongs too is partitioned. If the table is a partition of a
// partitioned table, this will always return false. Materialized views cannot be partitioned.
func isIndexOnPartitionedTable(tablesInNewSchemaByName map[string]schema.Table, index schema.Index) (bool, error) {
	// Materialized views cannot be partitioned
	if index.OwningRelKind == schema.RelKindMaterializedView {
		return false, nil
	}
	if owningTable, ok := tablesInNewSchemaByName[index.OwningRelName.GetName()]; !ok {
		return false, fmt.Errorf("could not find table in new schema with name %s", index.OwningRelName.GetName())
	} else {
		return owningTable.IsPartitioned(), nil
	}
}

func (isg *indexSQLVertexGenerator) addIndexConstraint(index schema.Index) (Statement, error) {
	sqlConstraintType, err := constraintTypeAsSQL(index.Constraint.Type)
	if err != nil {
		return Statement{}, fmt.Errorf("getting constraint type as SQL: %w", err)
	}
	return keepsStoredData(Statement{
		DDL: fmt.Sprintf("%s %s USING INDEX %s%s",
			addConstraintPrefix(index.OwningRelName, index.Constraint.EscapedConstraintName),
			sqlConstraintType,
			index.GetSchemaQualifiedName().EscapedName,
			index.Constraint.Deferral()),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}), nil
}

func constraintTypeAsSQL(constraintType schema.IndexConstraintType) (string, error) {
	switch constraintType {
	case "p":
		return "PRIMARY KEY", nil
	case "u":
		return "UNIQUE", nil
	default:
		return "", fmt.Errorf("unknown/unsupported index constraint type: %s", constraintType)
	}
}

func buildAttachIndex(index schema.Index) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("ALTER INDEX %s ATTACH PARTITION %s", index.ParentIdx.GetFQEscapedName(), index.GetSchemaQualifiedName().GetFQEscapedName()),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
}

func (*indexSQLVertexGenerator) GetSQLVertexId(index schema.Index, diffType diffType) sqlVertexId {
	return buildIndexVertexId(index.GetSchemaQualifiedName(), diffType)
}

func buildIndexVertexId(name schema.SchemaQualifiedName, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("index", name.GetFQEscapedName(), diffType)
}

func (isg *indexSQLVertexGenerator) GetAddAlterDependencies(index, _ schema.Index) ([]dependency, error) {
	dependencies := []dependency{
		// To allow for online changes to indexes, rename the older version of the index (if it exists) before the new version is added
		mustRun(isg.GetSQLVertexId(index, diffTypeAddAlter)).after(buildRenameConflictingIndexVertexId(index.GetSchemaQualifiedName(), diffTypeAddAlter)),
	}

	// Add dependency on owning relation based on relation kind
	if index.OwningRelKind == schema.RelKindMaterializedView {
		dependencies = append(dependencies,
			mustRun(isg.GetSQLVertexId(index, diffTypeAddAlter)).after(buildMaterializedViewVertexId(index.OwningRelName, diffTypeAddAlter)))
	} else {
		dependencies = append(dependencies,
			mustRun(isg.GetSQLVertexId(index, diffTypeAddAlter)).after(buildTableVertexId(index.OwningRelName, diffTypeAddAlter)))
	}

	for _, f := range index.DependsOnFunctions {
		dependencies = append(dependencies,
			mustRun(isg.GetSQLVertexId(index, diffTypeAddAlter)).after(buildFunctionVertexId(f, diffTypeAddAlter)))
	}

	if index.ParentIdx != nil {
		// Partitions of indexes must be created after the parent index is created
		dependencies = append(dependencies,
			mustRun(isg.GetSQLVertexId(index, diffTypeAddAlter)).after(buildIndexVertexId(*index.ParentIdx, diffTypeAddAlter)))
	}

	return dependencies, nil
}

func (isg *indexSQLVertexGenerator) GetDeleteDependencies(index schema.Index) ([]dependency, error) {
	dependencies := []dependency{
		// Drop the index after it has been potentially renamed
		mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).after(buildRenameConflictingIndexVertexId(index.GetSchemaQualifiedName(), diffTypeAddAlter)),
	}

	// Add dependency on owning relation based on relation kind
	if index.OwningRelKind == schema.RelKindMaterializedView {
		dependencies = append(dependencies,
			mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).after(buildMaterializedViewVertexId(index.OwningRelName, diffTypeDelete)))
	} else {
		dependencies = append(dependencies,
			mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).after(buildTableVertexId(index.OwningRelName, diffTypeDelete)))
	}

	if index.ParentIdx != nil {
		// Since dropping the parent index will cause the partition of the index to drop, the parent drop should come
		// before
		dependencies = append(dependencies,
			mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).after(buildIndexVertexId(*index.ParentIdx, diffTypeDelete)))
	}
	dependencies = append(dependencies, isg.addDepsOnRelationAddAlterIfNecessary(index)...)

	return dependencies, nil
}

func (isg *indexSQLVertexGenerator) addDepsOnRelationAddAlterIfNecessary(index schema.Index) []dependency {
	// Materialized views don't have column-level dependencies or partitioning
	if index.OwningRelKind == schema.RelKindMaterializedView {
		if !isg.isOwningRelationInNewSchema(index) {
			// If the MV is deleted, we don't need dependencies
			return nil
		}
		// For MVs, we just need the index drop to come before MV alterations
		return []dependency{
			mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).before(buildMaterializedViewVertexId(index.OwningRelName, diffTypeAddAlter)),
		}
	}

	// This could be cleaner if start sorting columns separately in the graph
	parentTable, ok := isg.tablesInNewSchemaByName[index.OwningRelName.GetName()]
	if !ok {
		// If the parent table is deleted, we don't need to worry about making the index statement come
		// before any alters
		return nil
	}

	// These dependencies will force the index deletion statement to come before the table AddAlter
	addAlterColumnDeps := []dependency{
		mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).before(buildTableVertexId(index.OwningRelName, diffTypeAddAlter)),
	}
	if parentTable.ParentTable != nil {
		// If the table is partitioned, columns modifications occur on the base table not the children. Thus, we
		// need the dependency to also be on the parent table add/alter statements
		addAlterColumnDeps = append(
			addAlterColumnDeps,
			mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).before(buildTableVertexId(*parentTable.ParentTable, diffTypeAddAlter)),
		)
	}

	if oldIndexGoesFirst(index, parentTable, columnValueChanges(isg.tableDiffsByName[index.OwningRelName.GetName()])) {
		return addAlterColumnDeps
	}

	if parentTable.ReplicaIdentity.IsIndex() {
		// The index can be the table's replica identity until another one is. Without one, PostgreSQL
		// refuses updates and deletes of a published table.
		return []dependency{
			mustRun(isg.GetSQLVertexId(index, diffTypeDelete)).after(buildReplicaIdentityVertexId(index.OwningRelName)),
		}
	}

	// Otherwise, we can drop the index whenever we want.
	return nil
}

type checkConstraintSQLVertexGenerator struct {
	tableName              schema.SchemaQualifiedName
	newSchemaColumnsByName map[string]schema.Column
	oldSchemaColumnsByName map[string]schema.Column
	// nullnessChangedColumnsByName holds the columns whose NULLs come from this plan: the added ones, the
	// ones added again and the generated ones whose expression changes. A NOT NULL check on one is written for the values it has
	// after the column's vertex.
	nullnessChangedColumnsByName map[string]schema.Column
	// expressionChangedVirtualColumns are the virtual columns whose expression the plan changes. PostgreSQL
	// refuses that while the table has a check constraint, so every constraint is added after them.
	expressionChangedVirtualColumns []schema.Column
	deletedColumnsByName            map[string]schema.Column
	isNewTable                      bool
}

func (csg *checkConstraintSQLVertexGenerator) Add(con schema.CheckConstraint) ([]Statement, error) {
	var stmts []Statement
	if !con.IsValid || csg.isNewTable {
		stmts = append(stmts, csg.createCheckConstraintStatement(con))
	} else {
		// If the check constraint is not on a new table and is marked as valid, we should:
		// 1. Build the constraint as invalid
		// 2. Validate the constraint
		con.IsValid = false
		stmts = append(stmts, csg.createCheckConstraintStatement(con))
		stmts = append(stmts, validateConstraintStatement(csg.tableName, schema.EscapeIdentifier(con.Name)))
	}

	stmts = append(stmts, commentDDLForAdd(commentTargetConstraint(schema.EscapeIdentifier(con.Name), csg.tableName), con.Description)...)
	return stmts, nil
}

func (csg *checkConstraintSQLVertexGenerator) createCheckConstraintStatement(con schema.CheckConstraint) Statement {
	var hazards []MigrationHazard
	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("%s CHECK(%s)",
		addConstraintPrefix(csg.tableName, schema.EscapeIdentifier(con.Name)), con.Expression))
	if !con.IsInheritable {
		sb.WriteString(" NO INHERIT")
	}

	if !con.IsValid {
		sb.WriteString(" NOT VALID")
	} else {
		hazards = append(hazards, MigrationHazard{
			Type: MigrationHazardTypeAcquiresAccessExclusiveLock,
			Message: "This will lock reads and writes to the owning table while the constraint is being added. " +
				"Instead, consider adding the constraint as NOT VALID and validating it later.",
		})
	}

	return keepsStoredData(Statement{
		DDL:         sb.String(),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     hazards,
	})
}

func (csg *checkConstraintSQLVertexGenerator) Delete(con schema.CheckConstraint) ([]Statement, error) {
	return []Statement{dropCheckConstraintStatement(csg.tableName, con)}, nil
}

func dropCheckConstraintStatement(table schema.SchemaQualifiedName, con schema.CheckConstraint) Statement {
	return keepsStoredData(Statement{
		DDL:         dropConstraintDDL(table, schema.EscapeIdentifier(con.Name)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
}

func (csg *checkConstraintSQLVertexGenerator) Alter(diff checkConstraintDiff) ([]Statement, error) {
	oldCopy := diff.old
	// Mask Description: handled by an explicit COMMENT statement at the end.
	oldCopy.Description = diff.new.Description

	var stmts []Statement
	if !diff.old.IsValid && diff.new.IsValid {
		stmts = append(stmts, validateConstraintStatement(csg.tableName, schema.EscapeIdentifier(diff.new.Name)))
		oldCopy.IsValid = diff.new.IsValid
	}

	// Normalize the key columns, since order does not matter.
	sort.Strings(oldCopy.KeyColumns)
	newCopy := diff.new
	sort.Strings(newCopy.KeyColumns)
	if !cmp.Equal(oldCopy, newCopy) {
		// Technically, we could support altering expression, but I don't see the use case for it. it would require more test
		// cases than force re-adding it, and I'm not convinced it unlocks any functionality
		return nil, fmt.Errorf("altering check constraint to resolve the following diff %s: %w", cmp.Diff(oldCopy, diff.new), ErrNotImplemented)
	}

	stmts = append(stmts, commentDDLForAlter(commentTargetConstraint(schema.EscapeIdentifier(diff.new.Name), csg.tableName), diff.old.Description, diff.new.Description)...)
	return stmts, nil
}

func (*checkConstraintSQLVertexGenerator) GetSQLVertexId(con schema.CheckConstraint, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("checkconstraint", con.Name, diffType)
}

func (csg *checkConstraintSQLVertexGenerator) GetAddAlterDependencies(con, _ schema.CheckConstraint) ([]dependency, error) {
	deps := []dependency{
		mustRun(csg.GetSQLVertexId(con, diffTypeDelete)).before(csg.GetSQLVertexId(con, diffTypeAddAlter)),
	}
	for _, c := range csg.expressionChangedVirtualColumns {
		deps = append(deps, mustRun(csg.GetSQLVertexId(con, diffTypeAddAlter)).after(buildColumnVertexId(c.Name, diffTypeAddAlter)))
	}

	targetColumns, err := getTargetColumns(con.KeyColumns, csg.newSchemaColumnsByName)
	if err != nil {
		return nil, fmt.Errorf("getting target columns: %w", err)
	}

	isOnValidNotNullPreExistingColumn := false
	if len(targetColumns) == 1 {
		targetColumn := targetColumns[0]
		if _, ok := csg.nullnessChangedColumnsByName[targetColumn.Name]; !ok && isValidNotNullCC(con) {
			isOnValidNotNullPreExistingColumn = true
		}
	}

	if isOnValidNotNullPreExistingColumn {
		// If the NOT NULL check constraint is on a pre-existing column, then we should ensure it is added before
		// the column alter.
		deps = append(deps, mustRun(csg.GetSQLVertexId(con, diffTypeAddAlter)).before(buildColumnVertexId(targetColumns[0].Name, diffTypeAddAlter)))
	} else {
		for _, tc := range targetColumns {
			deps = append(deps, mustRun(csg.GetSQLVertexId(con, diffTypeAddAlter)).after(buildColumnVertexId(tc.Name, diffTypeAddAlter)))
		}
	}
	return deps, nil
}

func (csg *checkConstraintSQLVertexGenerator) GetDeleteDependencies(con schema.CheckConstraint) ([]dependency, error) {
	var deps []dependency

	targetColumns, err := getTargetColumns(con.KeyColumns, csg.oldSchemaColumnsByName)
	if err != nil {
		return nil, fmt.Errorf("getting target columns: %w", err)
	}

	// If it's a not-null check constraint, we can drop the check constraint whenever convenient, i.e., after
	// the column has been altered because `NOT NULL` does not depend on the type of the column. It is important we
	// delete the NOT NULL check constraint AFTER the column is altered because we want to ensure any `SET NULL` alters
	// are backed with a check constraint.
	//
	// For all other check constraints, they can rely on the type of the column. Thus, we should drop these
	// check constraint before any columns are altered because the new type might not be compatible with the old
	// check constraint. The same goes for every check constraint on a column that gets a new generation
	// expression: the new values might not satisfy it.
	isOnNullnessChangedColumn := slices.ContainsFunc(targetColumns, func(c schema.Column) bool {
		_, ok := csg.nullnessChangedColumnsByName[c.Name]
		return ok
	})
	if isValidNotNullCC(con) && !isOnNullnessChangedColumn {
		tc := targetColumns[0]
		if _, ok := csg.deletedColumnsByName[tc.Name]; ok {
			// If the column is being deleted, we should drop the not null check constraint before the column is deleted.
			deps = append(deps, mustRun(csg.GetSQLVertexId(con, diffTypeDelete)).before(buildColumnVertexId(tc.Name, diffTypeDelete)))
		} else {
			// Otherwise, we should drop the not null check constraint after the column is altered. This dependency
			// doesn't need to be explicitly, since our topological sort prioritizes adds/alters over deletes. Nevertheless,
			// we'll add it for clarity and to ensure that an error is returned if the delete is not placed after the alter.
			deps = append(deps, mustRun(csg.GetSQLVertexId(con, diffTypeDelete)).after(buildColumnVertexId(tc.Name, diffTypeAddAlter)))
		}
	} else {
		for _, tc := range targetColumns {
			deps = append(deps, mustRun(csg.GetSQLVertexId(con, diffTypeDelete)).before(buildColumnVertexId(tc.Name, diffTypeAddAlter)))
			// This is a weird quirk of our graph system, where if a -> b and b -> c and b does-not-exist, b will be
			// implicitly created s.t. a -> b -> c
			//
			// In this case, "a" is the deletion of the check constraint, "b" is the deletion of
			// the column, and "c" is the alter/addition of the column. We do not want this behavior. We only want
			// a -> b -> c iff the column is being deleted.
			if _, ok := csg.deletedColumnsByName[tc.Name]; ok {
				deps = append(deps, mustRun(csg.GetSQLVertexId(con, diffTypeDelete)).before(buildColumnVertexId(tc.Name, diffTypeDelete)))
			}
		}
	}

	return deps, nil
}

func getTargetColumns(targetColumnNames []string, columnsByName map[string]schema.Column) ([]schema.Column, error) {
	var targetColumns []schema.Column
	for _, name := range targetColumnNames {
		targetColumn, ok := columnsByName[name]
		if !ok {
			return nil, fmt.Errorf("could not find column with name %s", name)
		}
		targetColumns = append(targetColumns, targetColumn)
	}
	return targetColumns, nil
}

type attachPartitionSQLVertexGenerator struct {
	indexesInNewSchemaByTableName map[string][]schema.Index
	addedTablesByName             map[string]schema.Table

	// isPartitionAttachedAfterIdxBuildsByTableName is a map of table name to whether or not the table partition will be
	// attached after its indexes are built. This is useful for determining when indexes need to be attached
	isPartitionAttachedAfterIdxBuildsByTableName map[string]bool

	sqlVertexGenerator[schema.Table, tableDiff]
}

func newAttachPartitionSQLVertexGenerator(newSchemaIndexes []schema.Index, addedTables []schema.Table) *attachPartitionSQLVertexGenerator {
	asg := &attachPartitionSQLVertexGenerator{
		indexesInNewSchemaByTableName: buildIndexesByTableNameMap(newSchemaIndexes),
		addedTablesByName:             buildSchemaObjByNameMap(addedTables),

		isPartitionAttachedAfterIdxBuildsByTableName: make(map[string]bool),
	}
	sqlVertexGenerator := legacyToNewSqlVertexGenerator[schema.Table, tableDiff](asg)
	asg.sqlVertexGenerator = sqlVertexGenerator
	return asg
}

func (*attachPartitionSQLVertexGenerator) Add(table schema.Table) ([]Statement, error) {
	if table.ParentTable == nil {
		return nil, nil
	}

	return []Statement{keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s ATTACH PARTITION %s %s", alterTablePrefix(*table.ParentTable), table.GetFQEscapedName(), table.ForValues),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}, nil
}

func (*attachPartitionSQLVertexGenerator) Alter(_ tableDiff) ([]Statement, error) {
	return nil, nil
}

func (*attachPartitionSQLVertexGenerator) Delete(_ schema.Table) ([]Statement, error) {
	return nil, nil
}

func (*attachPartitionSQLVertexGenerator) GetSQLVertexId(table schema.Table, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("attachpartition", table.GetName(), diffType)
}

func (a *attachPartitionSQLVertexGenerator) GetAddAlterDependencies(table, old schema.Table) ([]dependency, error) {
	if table.ParentTable == nil || !cmp.Equal(old, schema.Table{}) {
		// The table is not partitioned or the table already exists. Skip building dependencies
		return nil, nil
	}

	deps := []dependency{
		mustRun(a.GetSQLVertexId(table, diffTypeAddAlter)).after(buildTableVertexId(table.SchemaQualifiedName, diffTypeAddAlter)),
	}

	if _, baseTableIsNew := a.addedTablesByName[table.ParentTable.GetName()]; baseTableIsNew {
		// If the base table is new, we should force the partition to be attached before we build any non-local indexes.
		// This allows us to create fresh schemas where the base table has a PK but none of the children tables
		// have the PK (this is useful when creating the fresh database schema for migration validation)
		// If we attach the partition after the index is built, the index will be automatically built by Postgres
		for _, idx := range a.indexesInNewSchemaByTableName[table.ParentTable.GetName()] {
			deps = append(deps, mustRun(a.GetSQLVertexId(table, diffTypeAddAlter)).before(buildIndexVertexId(idx.GetSchemaQualifiedName(), diffTypeAddAlter)))
		}
		return deps, nil
	}

	a.isPartitionAttachedAfterIdxBuildsByTableName[table.GetName()] = true
	for _, idx := range a.indexesInNewSchemaByTableName[table.GetName()] {
		deps = append(deps, mustRun(a.GetSQLVertexId(table, diffTypeAddAlter)).after(buildIndexVertexId(idx.GetSchemaQualifiedName(), diffTypeAddAlter)))
	}
	return deps, nil
}

func (a *attachPartitionSQLVertexGenerator) isPartitionAlreadyAttachedBeforeIndexBuilds(table schema.SchemaQualifiedName) bool {
	return !a.isPartitionAttachedAfterIdxBuildsByTableName[table.GetName()]
}

func (a *attachPartitionSQLVertexGenerator) GetDeleteDependencies(_ schema.Table) ([]dependency, error) {
	return nil, nil
}

func buildForeignKeyConstraintDiff(
	fsg sqlVertexGenerator[schema.ForeignKeyConstraint, foreignKeyConstraintDiff],
	addedTablesByName map[string]schema.Table,
	tableDiffsByName map[string]tableDiff,
	old, new schema.ForeignKeyConstraint,
) (foreignKeyConstraintDiff, bool, error) {
	for _, table := range []schema.SchemaQualifiedName{old.OwningTable, old.ForeignTable} {
		if namesAnyColumn(old.ConstraintDef, recreatedColumns(tableDiffsByName[table.GetName()].columnsDiff.alters)) {
			return foreignKeyConstraintDiff{}, true, nil
		}
	}
	if _, isOnNewTable := addedTablesByName[new.OwningTable.GetName()]; isOnNewTable {
		// If the owning table is new, then it must be re-created (this occurs if the base table has been
		// re-created). In other words, a foreign key constraint must be re-created if the owning table or referenced
		// table is re-created
		return foreignKeyConstraintDiff{}, true, nil
	}
	if _, isReferencingNewTable := addedTablesByName[new.ForeignTable.GetName()]; isReferencingNewTable {
		// Same as above, but for the referenced table
		return foreignKeyConstraintDiff{}, true, nil
	}
	fkDiff := foreignKeyConstraintDiff{
		oldAndNew[schema.ForeignKeyConstraint]{
			old: old,
			new: new,
		},
	}
	if _, err := fsg.Alter(fkDiff); err != nil {
		if errors.Is(err, ErrNotImplemented) {
			// The foreign key must be re-created if the diff cannot be reconciled via alter statements
			return foreignKeyConstraintDiff{}, true, nil
		}
		return foreignKeyConstraintDiff{}, false, fmt.Errorf("generating foreign key alter statements: %w", err)
	}

	return fkDiff, false, nil
}

type foreignKeyConstraintSQLVertexGenerator struct {
	// newSchemaTablesByName is a map of table name to tables in the new schema.
	newSchemaTablesByName map[string]schema.Table
	// addedTablesByName is a map of table name to the added tables
	// This is used to identify if hazards are necessary
	addedTablesByName map[string]schema.Table
	// indexInOldSchemaByTableName is a map of index name to the index in the old schema
	// This is used to force the foreign key constraint to be dropped before the index it depends on is dropped
	indexInOldSchemaByTableName map[string][]schema.Index
	// childrenInOldSchemaByPartitionedIndexName gives all child indexes (across all levels) for a given
	// partitioned index in the old schema.
	childrenInOldSchemaByPartitionedIndexName map[string][]schema.Index
	// indexesInNewSchemaByTableName is a map of index name to the index
	// Same as above but for adds and after
	indexesInNewSchemaByTableName map[string][]schema.Index
	// childrenInNewSchemaByPartitionedIndexName gives all child indexes (across all levels) for a given
	// partitioned index in the new schema.
	childrenInNewSchemaByPartitionedIndexName map[string][]schema.Index
}

func newForeignKeyConstraintSQLVertexGenerator(oldAndNewSchema oldAndNew[schema.Schema], tableDiffs listDiff[schema.Table, tableDiff]) sqlVertexGenerator[schema.ForeignKeyConstraint, foreignKeyConstraintDiff] {
	return legacyToNewSqlVertexGenerator[schema.ForeignKeyConstraint, foreignKeyConstraintDiff](&foreignKeyConstraintSQLVertexGenerator{
		newSchemaTablesByName:                     buildSchemaObjByNameMap(oldAndNewSchema.new.Tables),
		addedTablesByName:                         buildSchemaObjByNameMap(tableDiffs.adds),
		indexInOldSchemaByTableName:               buildIndexesByTableNameMap(oldAndNewSchema.old.Indexes),
		childrenInOldSchemaByPartitionedIndexName: buildChildrenByPartitionedIndexNameMap(oldAndNewSchema.old.Indexes),
		indexesInNewSchemaByTableName:             buildIndexesByTableNameMap(oldAndNewSchema.new.Indexes),
		childrenInNewSchemaByPartitionedIndexName: buildChildrenByPartitionedIndexNameMap(oldAndNewSchema.new.Indexes),
	})
}

func (f *foreignKeyConstraintSQLVertexGenerator) Add(con schema.ForeignKeyConstraint) ([]Statement, error) {
	if con.IsValid {
		table, ok := f.newSchemaTablesByName[con.OwningTable.GetName()]
		if !ok {
			return nil, fmt.Errorf("could not find table with name %s", con.OwningTable.GetName())
		}
		if !table.IsPartitioned() {
			// Postgres does not support adding invalid foreign keys to partitioned tables.
			return f.addAsInvalidThenValidateStatements(con), nil
		}
	}

	var hazards []MigrationHazard
	_, isOnNewTable := f.addedTablesByName[con.OwningTable.GetName()]
	_, isReferencedTableNew := f.addedTablesByName[con.ForeignTable.GetName()]
	if con.IsValid && (!isOnNewTable || !isReferencedTableNew) {
		hazards = append(hazards, MigrationHazard{
			Type: MigrationHazardTypeAcquiresShareRowExclusiveLock,
			Message: "This will lock writes to the owning table and referenced table while the constraint is being added. " +
				"Instead, consider adding the constraint as NOT VALID and validating it later.",
		})
	}
	stmts := []Statement{keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s %s", addConstraintPrefix(con.OwningTable, con.EscapedName), con.ConstraintDef),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     hazards,
	})}
	stmts = append(stmts, commentDDLForAdd(commentTargetConstraint(con.EscapedName, con.OwningTable), con.Description)...)
	return stmts, nil
}

func (f *foreignKeyConstraintSQLVertexGenerator) addAsInvalidThenValidateStatements(con schema.ForeignKeyConstraint) []Statement {
	// If adding a valid constraint, we will first add the constraint as not valid then validate it in order to
	// circumvent requiring a SHARE_ROW_EXCLUSIVE lock on the tables.
	stmts := []Statement{
		keepsStoredData(Statement{
			DDL:         fmt.Sprintf("%s %s NOT VALID", addConstraintPrefix(con.OwningTable, con.EscapedName), con.ConstraintDef),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}),
		validateConstraintStatement(con.OwningTable, con.EscapedName),
	}
	stmts = append(stmts, commentDDLForAdd(commentTargetConstraint(con.EscapedName, con.OwningTable), con.Description)...)
	return stmts
}

func (f *foreignKeyConstraintSQLVertexGenerator) Delete(con schema.ForeignKeyConstraint) ([]Statement, error) {
	// Always generate a drop statement even if the owning table is being deleted. This simplifies the logic a bit because
	// if the owning table has a circular FK dependency with another table being dropped, we will need to explicitly drop
	// one of the FK's first
	return []Statement{keepsStoredData(Statement{
		DDL:         dropConstraintDDL(con.OwningTable, con.EscapedName),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}, nil
}

func (f *foreignKeyConstraintSQLVertexGenerator) Alter(diff foreignKeyConstraintDiff) ([]Statement, error) {
	var stmts []Statement
	if !diff.old.IsValid && diff.new.IsValid {
		diff.old.IsValid = diff.new.IsValid
		// We're not keeping track of the other FK attributes, so it's easiest to ensure all other properties are equal
		// by just modifying the old constraint diff to exclude "NOT VALID", which should make the diffs equal if no
		// other properties have changed
		if !strings.HasSuffix(diff.old.ConstraintDef, " NOT VALID") {
			// It is NOT ENFORCED, which PostgreSQL holds as not valid too and does not validate.
			return nil, fmt.Errorf("validating a foreign key that is not NOT VALID: %q: %w", diff.old.ConstraintDef, ErrNotImplemented)
		}
		diff.old.ConstraintDef = strings.TrimSuffix(diff.old.ConstraintDef, " NOT VALID")
		stmts = append(stmts, validateConstraintStatement(diff.new.OwningTable, diff.new.EscapedName))
	}
	// Mask Description: handled by an explicit COMMENT statement at the end.
	descChanged := diff.old.Description != diff.new.Description
	diff.old.Description = diff.new.Description
	if !cmp.Equal(diff.old, diff.new) {
		return nil, fmt.Errorf("altering foreign key constraint to resolve the following diff %s: %w", cmp.Diff(diff.old, diff.new), ErrNotImplemented)
	}

	if descChanged {
		stmts = append(stmts, commentOnStatement(commentTargetConstraint(diff.new.EscapedName, diff.new.OwningTable), diff.new.Description))
	}
	return stmts, nil
}

func (*foreignKeyConstraintSQLVertexGenerator) GetSQLVertexId(con schema.ForeignKeyConstraint, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("fkconstraint", con.GetName(), diffType)
}

func (f *foreignKeyConstraintSQLVertexGenerator) GetAddAlterDependencies(con, _ schema.ForeignKeyConstraint) ([]dependency, error) {
	deps := []dependency{
		mustRun(f.GetSQLVertexId(con, diffTypeAddAlter)).after(f.GetSQLVertexId(con, diffTypeDelete)),
		mustRun(f.GetSQLVertexId(con, diffTypeAddAlter)).after(buildTableVertexId(con.OwningTable, diffTypeAddAlter)),
		mustRun(f.GetSQLVertexId(con, diffTypeAddAlter)).after(buildTableVertexId(con.ForeignTable, diffTypeAddAlter)),
	}
	// This is the slightly lazy way of ensuring the foreign key constraint is added after the requisite index is
	// built and marked as valid.
	// We __could__ do this just for the index the fk depends on, but that's slightly more wiring than we need right now
	// because of partitioned indexes, which are only valid when all child indexes have been built
	for _, i := range f.indexesInNewSchemaByTableName[con.ForeignTable.GetName()] {
		deps = append(deps, mustRun(f.GetSQLVertexId(con, diffTypeAddAlter)).after(buildIndexVertexId(i.GetSchemaQualifiedName(), diffTypeAddAlter)))
		// Build a dependency on any child index if the index is partitioned
		for _, c := range f.childrenInNewSchemaByPartitionedIndexName[i.GetName()] {
			deps = append(deps, mustRun(f.GetSQLVertexId(con, diffTypeAddAlter)).after(buildIndexVertexId(c.GetSchemaQualifiedName(), diffTypeAddAlter)))
		}
	}

	return deps, nil
}

func (f *foreignKeyConstraintSQLVertexGenerator) GetDeleteDependencies(con schema.ForeignKeyConstraint) ([]dependency, error) {
	deps := []dependency{
		mustRun(f.GetSQLVertexId(con, diffTypeDelete)).before(buildTableVertexId(con.OwningTable, diffTypeDelete)),
		mustRun(f.GetSQLVertexId(con, diffTypeDelete)).before(buildTableVertexId(con.ForeignTable, diffTypeDelete)),
	}
	// This is the slightly lazy way of ensuring the foreign key constraint is deleted before the index it depends on is deleted
	// We __could__ do this just for the index the fk depends on, but that's slightly more wiring than we need right now
	// because of partitioned indexes, which are only valid when all child indexes have been built
	for _, i := range f.indexInOldSchemaByTableName[con.ForeignTable.GetName()] {
		deps = append(deps, mustRun(f.GetSQLVertexId(con, diffTypeDelete)).before(buildIndexVertexId(i.GetSchemaQualifiedName(), diffTypeDelete)))
		// Build a dependency on any child index if the index is partitioned
		for _, c := range f.childrenInOldSchemaByPartitionedIndexName[i.GetName()] {
			deps = append(deps, mustRun(f.GetSQLVertexId(con, diffTypeDelete)).before(buildIndexVertexId(c.GetSchemaQualifiedName(), diffTypeDelete)))
		}
	}
	return deps, nil
}

type sequenceSQLVertexGenerator struct {
	deletedTablesByName map[string]schema.Table
	tableDiffsByName    map[string]tableDiff
	startingPrivileges  startingPrivileges
	oldTablesByName     map[string]schema.Table
}

func (s *sequenceSQLVertexGenerator) Add(seq schema.Sequence) ([]Statement, error) {
	var stmts []Statement
	if !seq.IsIdentity {
		// An identity column creates its sequence with the table; only its privileges are planned.
		stmts = append(stmts, createSequenceStatement(seq))
		stmts = append(stmts, ownerDDLForAdd(ownershipTarget("SEQUENCE", seq.SchemaQualifiedName), seq.RoleOwner)...)
		stmts = append(stmts, commentDDLForAdd(commentTargetSequence(seq.SchemaQualifiedName), seq.Description)...)
	}
	privilegeStmts, err := s.createPrivilegeStatements(seq)
	if err != nil {
		return nil, err
	}
	stmts = append(stmts, privilegeStmts...)
	return stmts, nil
}

// createPrivilegeStatements plans the privileges a newly created sequence comes out of CREATE
// with.
func (s *sequenceSQLVertexGenerator) createPrivilegeStatements(seq schema.Sequence) ([]Statement, error) {
	privilegeStmts, err := s.startingPrivileges.statementsToReach(seq.Privileges, newPrivilegeSQLVertexGenerator(seq.SchemaQualifiedName),
		createdObject{objectType: "SEQUENCES", schemaName: seq.SchemaName, owner: seq.RoleOwner})
	if err != nil {
		return nil, fmt.Errorf("generating sequence privilege statements: %w", err)
	}
	return privilegeStmts, nil
}

func (s *sequenceSQLVertexGenerator) Delete(seq schema.Sequence) ([]Statement, error) {
	if seq.IsIdentity {
		// The identity column's table drops the sequence.
		return nil, nil
	}
	var hazards []MigrationHazard
	if seq.Owner != nil && (s.isDeletedWithOwningTable(seq) || s.isDeletedWithColumns(seq)) {
		return nil, nil
	} else if seq.Owner == nil {
		hazards = append(hazards, migrationHazardSequenceCannotTrackDependencies)
	}
	return []Statement{stopFor(droppedSequence{sequence: seq, drop: Statement{
		DDL:         fmt.Sprintf("DROP SEQUENCE %s", seq.GetFQEscapedName()),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     hazards,
	}})}, nil
}

func (s *sequenceSQLVertexGenerator) Alter(diff sequenceDiff) ([]Statement, error) {
	if diff.new.IsIdentity {
		// The identity column's definition owns the sequence's attributes; only its privileges
		// are planned here, and its persistence by sequencePersistencePartialGraph.
		return s.alterPrivilegeStatements(diff.new, diff.privilegesDiff)
	}

	var stmts []Statement
	// Ownership changes handled by the sequenceOwnershipSQLVertexGenerator
	diff.old.Owner = diff.new.Owner
	oldRoleOwner := diff.old.RoleOwner
	roleOwnerChanged := oldRoleOwner != diff.new.RoleOwner
	diff.old.RoleOwner = diff.new.RoleOwner
	// Mask Description: handled by an explicit COMMENT statement below.
	descChanged := diff.old.Description != diff.new.Description
	diff.old.Description = diff.new.Description
	// Mask Privileges: handled by an explicit GRANT/REVOKE diff below.
	diff.old.Privileges = diff.new.Privileges
	// Mask IsUnlogged: handled by sequencePersistencePartialGraph.
	diff.old.IsUnlogged = diff.new.IsUnlogged

	// Explicitly list all the diffs supported by the alter statement, rather than just using !cmp.Equal, so we don't
	// risk introducing a bug if we add new fields to schema.Sequence
	if diff.old.Type != diff.new.Type ||
		diff.old.Increment != diff.new.Increment ||
		diff.old.MinValue != diff.new.MinValue ||
		diff.old.MaxValue != diff.new.MaxValue ||
		diff.old.StartValue != diff.new.StartValue ||
		diff.old.CacheSize != diff.new.CacheSize ||
		diff.old.Cycle != diff.new.Cycle {
		alterSequence := keepsStoredData(Statement{
			DDL:         alterSequenceDDL(diff.new),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		})
		if changesNextValuesOfSequence(diff.old, diff.new) {
			alterSequence = stopFor(nextValueOfSequence(diff.old, diff.new, s.oldTablesByName))
		}
		stmts = append(stmts, alterSequence)

		// Diffs handled by alter statement
		diff.old.Type = diff.new.Type
		diff.old.Increment = diff.new.Increment
		diff.old.MinValue = diff.new.MinValue
		diff.old.MaxValue = diff.new.MaxValue
		diff.old.StartValue = diff.new.StartValue
		diff.old.CacheSize = diff.new.CacheSize
		diff.old.Cycle = diff.new.Cycle
	}

	if !cmp.Equal(diff.old, diff.new) {
		return nil, fmt.Errorf("altering sequence to resolve the following diff %s: %w", cmp.Diff(diff.old, diff.new), ErrNotImplemented)
	}
	if roleOwnerChanged {
		stmts = append(stmts, ownerDDLForAlter(ownershipTarget("SEQUENCE", diff.new.SchemaQualifiedName), oldRoleOwner, diff.new.RoleOwner)...)
	}

	if descChanged {
		stmts = append(stmts, commentOnStatement(commentTargetSequence(diff.new.SchemaQualifiedName), diff.new.Description))
	}

	privilegeStmts, err := s.alterPrivilegeStatements(diff.new, diff.privilegesDiff)
	if err != nil {
		return nil, err
	}
	stmts = append(stmts, privilegeStmts...)

	return stmts, nil
}

// alterPrivilegeStatements resolves the grant diff of an existing sequence through the shared
// privilege generator.
func (s *sequenceSQLVertexGenerator) alterPrivilegeStatements(
	seq schema.Sequence,
	diffs listDiff[schema.Privilege, privilegeDiff],
) ([]Statement, error) {
	privilegesPartialGraph, err := generatePartialGraph(
		newPrivilegeSQLVertexGenerator(seq.SchemaQualifiedName),
		diffs,
	)
	if err != nil {
		return nil, fmt.Errorf("resolving sequence privilege sql: %w", err)
	}
	privilegeStmts, err := graphStatements(privilegesPartialGraph)
	if err != nil {
		return nil, fmt.Errorf("ordering sequence privilege sql: %w", err)
	}
	return privilegeStmts, nil
}

func createSequenceStatement(seq schema.Sequence) Statement {
	action := "CREATE"
	if seq.IsUnlogged {
		action = "CREATE UNLOGGED"
	}
	var hazards []MigrationHazard
	if seq.Owner == nil {
		hazards = append(hazards, migrationHazardSequenceCannotTrackDependencies)
	}
	return keepsStoredData(Statement{
		DDL:         sequenceDDL(action, seq) + "\n",
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     hazards,
	})
}

func alterSequenceDDL(seq schema.Sequence) string {
	return sequenceDDL("ALTER", seq)
}

func sequenceDDL(action string, seq schema.Sequence) string {
	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("%s SEQUENCE %s\n", action, seq.GetFQEscapedName()))
	sb.WriteString(fmt.Sprintf("\tAS %s\n", seq.Type))
	sb.WriteString(fmt.Sprintf("\tINCREMENT BY %d\n", seq.Increment))
	sb.WriteString(fmt.Sprintf("\tMINVALUE %d MAXVALUE %d\n", seq.MinValue, seq.MaxValue))
	cycleModifier := ""
	if !seq.Cycle {
		cycleModifier = "NO "
	}
	sb.WriteString(fmt.Sprintf("\tSTART WITH %d CACHE %d %sCYCLE", seq.StartValue, seq.CacheSize, cycleModifier))
	return sb.String()
}

func (s *sequenceSQLVertexGenerator) GetSQLVertexId(seq schema.Sequence, diffType diffType) sqlVertexId {
	return buildSequenceVertexId(seq.SchemaQualifiedName, diffType)
}

func buildSequenceVertexId(name schema.SchemaQualifiedName, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("sequence", name.GetFQEscapedName(), diffType)
}

func (s *sequenceSQLVertexGenerator) GetAddAlterDependencies(new schema.Sequence, _ schema.Sequence) ([]dependency, error) {
	if new.IsIdentity {
		if new.Owner == nil {
			return nil, nil
		}
		// The identity column creates the sequence with its table; the privileges must follow.
		return []dependency{
			mustRun(s.GetSQLVertexId(new, diffTypeAddAlter)).after(buildTableVertexId(new.Owner.TableName, diffTypeAddAlter)),
		}, nil
	}
	deps := []dependency{
		mustRun(s.GetSQLVertexId(new, diffTypeAddAlter)).after(s.GetSQLVertexId(new, diffTypeDelete)),
	}
	if new.Owner != nil {
		// Sequences should be added/altered before the table they are owned by
		deps = append(deps, mustRun(s.GetSQLVertexId(new, diffTypeAddAlter)).before(buildTableVertexId(new.Owner.TableName, diffTypeAddAlter)))
	}
	return deps, nil
}

func (s *sequenceSQLVertexGenerator) GetDeleteDependencies(seq schema.Sequence) ([]dependency, error) {
	if seq.IsIdentity {
		return nil, nil
	}
	var deps []dependency
	// This is an unfortunate hackaround. It would make sense to also have a dependency on the owner column, such that
	// the sequence can only be considered deleted after the owning column is deleted. However, we currently don't separate
	// column deletes from table add/alters. We can't build this dependency without possibly creating a circular dependency:
	// the sequence add/alter must occur before the new owner column add/alter, but the sequence delete must occur after the
	// old owner column delete (equivalent to add/alter) and the sequence add/alter. We can get away with this because
	// we, so far, no columns are ever "re-created". If we ever do support that, we'll need to revisit this.
	if seq.Owner != nil {
		deps = append(deps, mustRun(s.GetSQLVertexId(seq, diffTypeDelete)).after(buildTableVertexId(seq.Owner.TableName, diffTypeDelete)))
	}
	return deps, nil
}

func (s *sequenceSQLVertexGenerator) isDeletedWithOwningTable(seq schema.Sequence) bool {
	if _, ok := s.deletedTablesByName[seq.Owner.TableName.GetName()]; ok {
		// If the sequence is owned by a table that is also being deleted, we don't need to drop the sequence.
		return true
	}
	return false
}

func (s *sequenceSQLVertexGenerator) isDeletedWithColumns(seq schema.Sequence) bool {
	for _, dc := range s.tableDiffsByName[seq.Owner.TableName.GetName()].columnsDiff.deletes {
		if dc.Name == seq.Owner.ColumnName {
			// If the sequence is owned by a column that is also being deleted, we don't need to drop the sequence.
			return true
		}
	}
	return readsAnyColumn([]string{seq.Owner.ColumnName},
		recreatedColumns(s.tableDiffsByName[seq.Owner.TableName.GetName()].columnsDiff.alters))
}

type sequenceOwnershipSQLVertexGenerator struct{}

func (s sequenceOwnershipSQLVertexGenerator) Add(seq schema.Sequence) ([]Statement, error) {
	if seq.IsIdentity {
		// An identity column's sequence is owned by its column by definition.
		return nil, nil
	}
	if seq.Owner == nil {
		// If a new sequence has no owner, we don't need to alter it. The default is no owner
		return nil, nil
	}
	return []Statement{s.buildAlterOwnershipStmt(seq)}, nil
}

func (s sequenceOwnershipSQLVertexGenerator) Delete(_ schema.Sequence) ([]Statement, error) {
	return nil, nil
}

func (s sequenceOwnershipSQLVertexGenerator) Alter(diff sequenceDiff) ([]Statement, error) {
	if diff.new.IsIdentity {
		return nil, nil
	}
	if cmp.Equal(diff.new.Owner, diff.old.Owner) {
		return nil, nil
	}
	return []Statement{s.buildAlterOwnershipStmt(diff.new)}, nil
}

func (s sequenceOwnershipSQLVertexGenerator) buildAlterOwnershipStmt(new schema.Sequence) Statement {
	newOwner := "NONE"
	if new.Owner != nil {
		newOwner = schema.FQEscapedColumnName(new.Owner.TableName, new.Owner.ColumnName)
	}

	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("ALTER SEQUENCE %s OWNED BY %s", new.GetFQEscapedName(), newOwner),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
}

func (s sequenceOwnershipSQLVertexGenerator) GetSQLVertexId(seq schema.Sequence, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("sequence_ownership", seq.GetFQEscapedName(), diffType)
}

func (s sequenceOwnershipSQLVertexGenerator) GetAddAlterDependencies(new schema.Sequence, old schema.Sequence) ([]dependency, error) {
	if new.IsIdentity || old.IsIdentity {
		// An identity column's sequence is owned by its column by definition.
		return nil, nil
	}
	if cmp.Equal(old.Owner, new.Owner) {
		return nil, nil
	}

	deps := []dependency{
		// Always change ownership after the sequence has been added/altered
		mustRun(s.GetSQLVertexId(new, diffTypeAddAlter)).after(buildSequenceVertexId(new.SchemaQualifiedName, diffTypeAddAlter)),
	}

	if old.Owner != nil {
		// Always update ownership before the old owner has been deleted
		deps = append(deps, mustRun(s.GetSQLVertexId(new, diffTypeAddAlter)).before(buildTableVertexId(old.Owner.TableName, diffTypeDelete)))
	}

	if new.Owner != nil {
		// Always update ownership after the new owner has been created
		deps = append(deps, mustRun(s.GetSQLVertexId(new, diffTypeAddAlter)).after(buildTableVertexId(new.Owner.TableName, diffTypeAddAlter)))
	}

	return deps, nil
}

func (s sequenceOwnershipSQLVertexGenerator) GetDeleteDependencies(_ schema.Sequence) ([]dependency, error) {
	return nil, nil
}

type extensionSQLGenerator struct{}

func (e *extensionSQLGenerator) Add(extension schema.Extension) ([]Statement, error) {
	s := fmt.Sprintf(
		"CREATE EXTENSION %s WITH SCHEMA %s",
		extension.EscapedName,
		schema.EscapeIdentifier(extension.SchemaName),
	)

	if len(extension.Version) != 0 {
		s += fmt.Sprintf(" VERSION %s", schema.EscapeIdentifier(extension.Version))
	}

	stmts := []Statement{keepsStoredData(Statement{
		DDL:         s,
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     nil,
	})}
	stmts = append(stmts, commentDDLForAdd(commentTargetExtension(extension), extension.Description)...)
	return stmts, nil
}

func (e *extensionSQLGenerator) Delete(extension schema.Extension) ([]Statement, error) {
	return []Statement{stopFor(droppedExtension{extension: extension, drop: Statement{
		DDL:         fmt.Sprintf("DROP EXTENSION %s", extension.EscapedName),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardExtensionDroppedCannotTrackDependencies},
	}})}, nil
}

func (e *extensionSQLGenerator) Alter(diff extensionDiff) ([]Statement, error) {
	var statements []Statement
	statements = append(statements, commentDDLForAlter(commentTargetExtension(diff.new), diff.old.Description, diff.new.Description)...)
	if diff.new.Version != diff.old.Version {
		// Without a version this is an implicit upgrade to the latest one.
		ddl := fmt.Sprintf("ALTER EXTENSION %s UPDATE", diff.new.EscapedName)
		if len(diff.new.Version) > 0 {
			// We optimistically assume an update path from the old to new version exists. When we
			// validate the plan later, any issues will be caught and an error will be thrown.
			ddl += " TO " + schema.EscapeIdentifier(diff.new.Version)
		}
		statements = append(statements, stopFor(updatedExtension{extension: diff.new, update: Statement{
			DDL:         ddl,
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
			Hazards:     []MigrationHazard{migrationHazardExtensionAlteredVersionUpgraded},
		}}))
	}
	return statements, nil
}

func stripMigrationHazards(stmts ...Statement) []Statement {
	var noHazardsStmts []Statement
	for _, stmt := range stmts {
		stmt.Hazards = nil
		noHazardsStmts = append(noHazardsStmts, stmt)
	}
	return noHazardsStmts
}

func addConstraintPrefix(table schema.SchemaQualifiedName, escapedConstraintName string) string {
	return fmt.Sprintf("%s ADD CONSTRAINT %s", alterTablePrefix(table), escapedConstraintName)
}

func dropConstraintDDL(table schema.SchemaQualifiedName, escapedConstraintName string) string {
	return fmt.Sprintf("%s DROP CONSTRAINT %s", alterTablePrefix(table), escapedConstraintName)
}

func validateConstraintStatement(owningTable schema.SchemaQualifiedName, escapedConstraintName string) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s VALIDATE CONSTRAINT %s", alterTablePrefix(owningTable), escapedConstraintName),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
}

func alterTablePrefix(table schema.SchemaQualifiedName) string {
	return fmt.Sprintf("ALTER TABLE %s", table.GetFQEscapedName())
}

// buildColumnDefinition writes the name of the NOT NULL constraint unless it is empty.
func buildColumnDefinition(column schema.Column, escapedNotNullName string) string {
	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("%s %s", schema.EscapeIdentifier(column.Name), column.Type))
	if column.IsCollated() {
		sb.WriteString(fmt.Sprintf(" COLLATE %s", column.Collation.GetFQEscapedName()))
	}
	if column.GeneratedColumnType != "" {
		generationModifier := "STORED"
		if column.GeneratedColumnType == schema.GeneratedColumnTypeVirtual {
			generationModifier = "VIRTUAL"
		}
		sb.WriteString(fmt.Sprintf(" GENERATED ALWAYS AS (%s) %s", column.GenerationExpression, generationModifier))
	} else if len(column.Default) > 0 {
		sb.WriteString(fmt.Sprintf(" DEFAULT %s", column.Default))
	}
	if !column.IsNullable {
		if escapedNotNullName != "" {
			sb.WriteString(" CONSTRAINT " + escapedNotNullName)
		}
		sb.WriteString(" NOT NULL")
	}
	if column.Identity != nil {
		sb.WriteString(" " + buildColumnIdentityDefinition(*column.Identity))
	}
	return sb.String()
}

func buildColumnIdentityDefinition(identity schema.ColumnIdentity) string {
	cycleModifier := ""
	if !identity.Cycle {
		cycleModifier = "NO "
	}

	return fmt.Sprintf("GENERATED %s AS IDENTITY (INCREMENT BY %d MINVALUE %d MAXVALUE %d START WITH %d CACHE %d %sCYCLE)",
		columnIdentityTypeToModifier(identity.Type), identity.Increment, identity.MinValue, identity.MaxValue, identity.StartValue, identity.CacheSize, cycleModifier)
}

func columnIdentityTypeToModifier(val schema.ColumnIdentityType) string {
	if val == schema.ColumnIdentityTypeAlways {
		return "ALWAYS"
	}
	return "BY DEFAULT"
}
