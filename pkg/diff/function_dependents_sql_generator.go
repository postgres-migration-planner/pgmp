package diff

import (
	"fmt"
	"sort"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// A function the plan drops — because it is re-created (a changed result type, a parameter that
// lost its default, a re-created type in its signature, a SQL-standard body over an altered
// column) or because its signature changes — cannot be dropped while anything still depends on it:
// PostgreSQL refuses the DROP FUNCTION (SQLSTATE 2BP01). A relation the plan drops and creates
// again is the same: a policy that reads it before and after the plan can be neither altered ahead
// of the drop nor after the create, so it is released like a policy that calls a dropped function.
// Views, materialized views and SQL-standard function bodies that call it are re-created around it as whole objects (see
// cascadeRecreatedFunctions and cascadeRecreatedRelationViews). The objects below live inside a
// table, so the table's own statements cannot carry them: those run either before the drop or
// after the create, never both.
//
// Each such table gets a pair of vertices. The release vertex detaches the table's objects from
// the function before it is dropped: it drops the policies that call it and the column defaults
// that call it. The restore vertex runs after the new function exists and the table has reached its
// new shape, and sets each column default the target declares in place of a released one. A
// released policy the target still declares is created by the table's policy vertex like any other
// new policy (see tablePoliciesSQLVertexGenerator), so it comes before RLS is enabled on the table.
// The table's own diff no longer carries what the release drops: it neither alters a policy the
// release drops nor sets a default the restore sets.
//
// A check constraint, an index, a generated column or a domain's check constraint that calls such
// a function is not re-created. Re-adding a check constraint validates every row of the table (a
// domain's, of every table that uses the domain), re-creating a generated column rewrites the
// table, and rebuilding an index takes as long as the table is large, without the index serving
// any query in between; these are long operations a plan should not slip in behind a function
// change. The plan fails instead, naming the function and the object, so the operator can rewrite
// or split the change.

// functionDependentsRebind is one table's objects that call a function the plan drops.
type functionDependentsRebind struct {
	oldTable schema.Table
	newTable schema.Table

	// policies are the table's policies, in the old schema, that call a dropped function or keep
	// reading a relation the plan drops and creates again. The ones the new schema still declares
	// under the same name are created again by the table's policy vertex: detachFunctionDependents
	// leaves them in the table's diff as new policies.
	policies []schema.Policy
	// droppedRelations are the relations the plan drops (see droppedRelationNames): the release of
	// a policy runs before the drop of each one the policy reads.
	droppedRelations map[string]bool
	// columns are the table's columns, in the old schema, whose default calls a dropped function.
	// The ones the new schema still declares with a default get it set again by the restore vertex.
	columns []schema.Column
}

// droppedFunctionNames returns the names (with their identity arguments) of the functions the plan
// drops.
func droppedFunctionNames(functionDiffs listDiff[schema.Function, functionDiff]) map[string]bool {
	dropped := make(map[string]bool)
	for _, f := range functionDiffs.deletes {
		dropped[f.GetName()] = true
	}
	return dropped
}

func callsAnyFunction(functions []schema.SchemaQualifiedName, names map[string]bool) bool {
	for _, f := range functions {
		if names[f.GetName()] {
			return true
		}
	}
	return false
}

// keepsCallingDroppedFunction reports whether an object that calls oldFunctions before the plan and
// newFunctions after it calls a function the plan drops on both sides: the same signature, dropped
// and created again, or a new signature under the same name, whose create the plan orders after the
// old one's drop (see orderFunctionDropsBeforeFunctionCreates). Such an object can be altered
// neither before the drop nor after the create, so it has to be re-created around them. An object
// that stops calling the dropped function is altered before the drop instead.
func keepsCallingDroppedFunction(oldFunctions, newFunctions []schema.SchemaQualifiedName, dropped map[string]bool) bool {
	newBareNames := make(map[string]bool)
	for _, f := range newFunctions {
		newBareNames[buildFunctionBareNameId(f)] = true
	}
	for _, f := range oldFunctions {
		if dropped[f.GetName()] && newBareNames[buildFunctionBareNameId(f)] {
			return true
		}
	}
	return false
}

// cascadeRecreatedFunctions re-creates every function that calls a function the plan drops, and
// keeps going for the functions that call those, transitively. Only a SQL-standard body (BEGIN
// ATOMIC) records the functions it calls, and PostgreSQL refuses to drop a function such a body
// calls. A re-created function is dropped before the functions it calls are dropped and created
// after the functions it calls are created (see functionSQLVertexGenerator), and its Add emits its
// owner, comment and privileges.
func cascadeRecreatedFunctions(functionDiffs listDiff[schema.Function, functionDiff]) listDiff[schema.Function, functionDiff] {
	dropped := droppedFunctionNames(functionDiffs)
	for {
		progressed := false
		var remaining []functionDiff
		for _, alter := range functionDiffs.alters {
			if callsAnyFunction(alter.old.DependsOnFunctions, dropped) {
				functionDiffs.deletes = append(functionDiffs.deletes, alter.old)
				functionDiffs.adds = append(functionDiffs.adds, alter.new)
				dropped[alter.old.GetName()] = true
				progressed = true
				continue
			}
			remaining = append(remaining, alter)
		}
		functionDiffs.alters = remaining
		if !progressed {
			break
		}
	}
	sort.Slice(functionDiffs.deletes, func(i, j int) bool {
		return functionDiffs.deletes[i].GetName() < functionDiffs.deletes[j].GetName()
	})
	sort.Slice(functionDiffs.adds, func(i, j int) bool {
		return functionDiffs.adds[i].GetName() < functionDiffs.adds[j].GetName()
	})
	return functionDiffs
}

// recreatedRelationNames returns the names of the views and materialized views the plan drops and
// creates again.
func recreatedRelationNames(
	viewDiffs listDiff[schema.View, viewDiff],
	materializedViewDiffs listDiff[schema.MaterializedView, materializedViewDiff],
) map[string]bool {
	names := make(map[string]bool)
	for _, v := range viewDiffs.deletes {
		names[v.GetName()] = true
	}
	for _, mv := range materializedViewDiffs.deletes {
		names[mv.GetName()] = true
	}
	return names
}

// cascadeRecreatedRelationFunctions re-creates every function whose SQL-standard body
// (`BEGIN ATOMIC`) reads, in the source schema, a relation the plan re-creates, and reports whether
// it moved any. Only such a body records the relations it reads in pg_depend, and PostgreSQL
// refuses to drop a relation those entries point at, so only the old body blocks the DROP. A
// relation that only the new body reads does not block it, and the in-place `CREATE OR REPLACE` is
// already ordered after the relation's add. The function generator orders the function's drop
// before, and its create after, every relation in DependsOnRelations. Functions that call a
// re-created function are handled by cascadeRecreatedFunctions.
func cascadeRecreatedRelationFunctions(
	functionDiffs listDiff[schema.Function, functionDiff],
	recreatedRelations map[string]bool,
) (listDiff[schema.Function, functionDiff], bool) {
	progressed := false
	var remaining []functionDiff
	for _, alter := range functionDiffs.alters {
		if readsAnyRecreatedRelation(alter.old.DependsOnRelations, recreatedRelations) {
			functionDiffs.deletes = append(functionDiffs.deletes, alter.old)
			functionDiffs.adds = append(functionDiffs.adds, alter.new)
			progressed = true
			continue
		}
		remaining = append(remaining, alter)
	}
	functionDiffs.alters = remaining
	return functionDiffs, progressed
}

func readsAnyRecreatedRelation(dependencies []schema.RelationDependency, recreatedRelations map[string]bool) bool {
	for _, dependency := range dependencies {
		if recreatedRelations[dependency.GetName()] {
			return true
		}
	}
	return false
}

// refuseUnrebindableFunctionDependents fails the plan when a check constraint, a generated column
// or an index of a table the plan keeps, or a domain the plan keeps, calls a function the plan
// drops. See the comment at the top of this file.
func refuseUnrebindableFunctionDependents(
	tableDiffs listDiff[schema.Table, tableDiff],
	domainDiffs listDiff[schema.Domain, domainDiff],
	oldIndexes []schema.Index,
	dropped map[string]bool,
) error {
	keptTables := make(map[string]bool)
	for _, td := range tableDiffs.alters {
		keptTables[td.old.GetName()] = true
		newCheckConstraints := buildSchemaObjByNameMap(td.new.CheckConstraints)
		for _, cc := range td.old.CheckConstraints {
			// A constraint that goes, or stops calling the function, is dropped before it.
			if !keepsCallingDroppedFunction(cc.DependsOnFunctions, newCheckConstraints[cc.GetName()].DependsOnFunctions, dropped) {
				continue
			}
			for _, f := range cc.DependsOnFunctions {
				if dropped[f.GetName()] {
					return fmt.Errorf("function %s is dropped by this plan, and check constraint %s on table %s calls it: "+
						"re-adding the constraint would validate every row of the table, so a plan does not re-create it: %w",
						f.GetFQEscapedName(), cc.Name, td.old.GetFQEscapedName(), ErrNotImplemented)
				}
			}
		}
		newColumns := buildSchemaObjByNameMap(td.new.Columns)
		for _, c := range td.old.Columns {
			if c.GeneratedColumnType == "" {
				continue
			}
			if new, isKept := newColumns[c.Name]; isKept && new.GeneratedColumnType == "" {
				// It stops being generated before the function goes.
				continue
			}
			for _, f := range c.DefaultDependsOnFunctions {
				if dropped[f.GetName()] {
					return fmt.Errorf("function %s is dropped by this plan, and generated column %s on table %s calls it: "+
						"re-creating the column would rewrite the table, so a plan does not re-create it: %w",
						f.GetFQEscapedName(), schema.EscapeIdentifier(c.Name), td.old.GetFQEscapedName(), ErrNotImplemented)
				}
			}
		}
	}
	for _, dd := range domainDiffs.alters {
		// A domain that stops calling the function drops its constraint in place, which is planned.
		if !keepsCallingDroppedFunction(dd.old.DependsOnFunctions, dd.new.DependsOnFunctions, dropped) {
			continue
		}
		for _, f := range dd.old.DependsOnFunctions {
			if dropped[f.GetName()] {
				return fmt.Errorf("function %s is dropped by this plan, and domain %s calls it: "+
					"re-adding the domain's check constraint would validate every row of every table that uses the domain, "+
					"so a plan does not re-create it: %w",
					f.GetFQEscapedName(), dd.old.GetFQEscapedName(), ErrNotImplemented)
			}
		}
	}
	for _, idx := range oldIndexes {
		if !keptTables[idx.OwningRelName.GetName()] {
			continue
		}
		for _, f := range idx.DependsOnFunctions {
			if dropped[f.GetName()] {
				return fmt.Errorf("function %s is dropped by this plan, and index %s on %s calls it: "+
					"rebuilding the index takes as long as the table is large and leaves queries without it in between, "+
					"so a plan does not re-create it: %w",
					f.GetFQEscapedName(), schema.EscapeIdentifier(idx.Name), idx.OwningRelName.GetFQEscapedName(), ErrNotImplemented)
			}
		}
	}
	return nil
}

// detachFunctionDependents takes the policies that call a dropped function or keep reading a
// relation the plan drops, and the column defaults that call a dropped function, out of their
// tables' diffs and returns them as rebinds, one per table.
func detachFunctionDependents(
	tableDiffs listDiff[schema.Table, tableDiff],
	dropped map[string]bool,
	droppedRelations map[string]bool,
) (listDiff[schema.Table, tableDiff], []functionDependentsRebind) {
	var rebinds []functionDependentsRebind
	for i, td := range tableDiffs.alters {
		rebind := functionDependentsRebind{oldTable: td.old, newTable: td.new, droppedRelations: droppedRelations}

		newPoliciesByName := buildSchemaObjByNameMap(td.new.Policies)
		detachedPolicies := make(map[string]bool)
		for _, p := range td.old.Policies {
			if callsAnyFunction(p.DependsOnFunctions, dropped) ||
				keepsReadingDroppedRelation(p, newPoliciesByName[p.GetName()], droppedRelations) {
				rebind.policies = append(rebind.policies, p)
				detachedPolicies[p.GetName()] = true
			}
		}
		if len(detachedPolicies) > 0 {
			td.policiesDiff = withoutPolicies(td.policiesDiff, detachedPolicies)
			// The release drops the old policy; the one the new schema declares under the same name is
			// then a new policy of the table.
			for _, p := range td.new.Policies {
				if detachedPolicies[p.GetName()] {
					td.policiesDiff.adds = append(td.policiesDiff.adds, p)
				}
			}
		}

		detachedColumns := make(map[string]bool)
		for _, c := range td.old.Columns {
			if c.GeneratedColumnType == "" && callsAnyFunction(c.DefaultDependsOnFunctions, dropped) {
				rebind.columns = append(rebind.columns, c)
				detachedColumns[c.GetName()] = true
			}
		}
		if len(detachedColumns) > 0 {
			// The release drops the old default and the restore sets the new one, so the column's
			// own alter must do neither.
			for j, cd := range td.columnsDiff.alters {
				if detachedColumns[cd.old.GetName()] {
					cd.old.Default = cd.new.Default
					td.columnsDiff.alters[j] = cd
				}
			}
		}

		if len(rebind.policies) > 0 || len(rebind.columns) > 0 {
			tableDiffs.alters[i] = td
			rebinds = append(rebinds, rebind)
		}
	}
	return tableDiffs, rebinds
}

// keepsReadingDroppedRelation reports whether a policy reads, before and after the plan, a relation
// the plan drops: the relation is dropped to be created again. A policy the new schema does not
// declare (newPolicy is the zero value) reads nothing after the plan.
func keepsReadingDroppedRelation(oldPolicy, newPolicy schema.Policy, droppedRelations map[string]bool) bool {
	readAfter := make(map[string]bool)
	for _, relation := range newPolicy.DependsOnRelations {
		readAfter[relation.GetName()] = true
	}
	for _, relation := range oldPolicy.DependsOnRelations {
		if droppedRelations[relation.GetName()] && readAfter[relation.GetName()] {
			return true
		}
	}
	return false
}

// withoutPolicies removes the named policies from every part of a policy diff.
func withoutPolicies(d listDiff[schema.Policy, policyDiff], names map[string]bool) listDiff[schema.Policy, policyDiff] {
	var out listDiff[schema.Policy, policyDiff]
	for _, p := range d.adds {
		if !names[p.GetName()] {
			out.adds = append(out.adds, p)
		}
	}
	for _, p := range d.deletes {
		if !names[p.GetName()] {
			out.deletes = append(out.deletes, p)
		}
	}
	for _, a := range d.alters {
		if !names[a.old.GetName()] {
			out.alters = append(out.alters, a)
		}
	}
	return out
}

func buildFunctionDependentsVertexId(table schema.SchemaQualifiedName, d diffType) sqlVertexId {
	return buildSchemaObjVertexId("function_dependents", table.GetFQEscapedName(), d)
}

// functionDependentsPartialGraph emits the release and restore vertices of every rebind.
func functionDependentsPartialGraph(rebinds []functionDependentsRebind) (partialSQLGraph, error) {
	var graph partialSQLGraph
	for _, rebind := range rebinds {
		g, err := rebind.partialGraph()
		if err != nil {
			return partialSQLGraph{}, fmt.Errorf("rebinding the objects of table %s: %w", rebind.oldTable.GetFQEscapedName(), err)
		}
		graph = concatPartialGraphs(graph, g)
	}
	return graph, nil
}

func (r functionDependentsRebind) partialGraph() (partialSQLGraph, error) {
	tableName := r.newTable.SchemaQualifiedName
	releaseId := buildFunctionDependentsVertexId(tableName, diffTypeDelete)
	restoreId := buildFunctionDependentsVertexId(tableName, diffTypeAddAlter)

	policies := policySQL{table: tableName}
	newColumnsByName := buildSchemaObjByNameMap(r.newTable.Columns)

	var releaseStmts, restoreStmts []Statement
	deps := []dependency{
		mustRun(releaseId).before(restoreId),
		// The release runs before the table's own statements, which may alter a column whose
		// default it detaches; the restore runs after them, once every column it sets a default on
		// exists.
		mustRun(releaseId).before(buildTableVertexId(tableName, diffTypeAddAlter)),
		mustRun(restoreId).after(buildTableVertexId(tableName, diffTypeAddAlter)),
	}

	for _, p := range r.policies {
		releaseStmts = append(releaseStmts, policies.drop(p))
		for _, f := range p.DependsOnFunctions {
			deps = append(deps, mustRun(releaseId).before(buildFunctionVertexId(f, diffTypeDelete)))
		}
		for _, relation := range p.DependsOnRelations {
			if r.droppedRelations[relation.GetName()] {
				deps = append(deps, mustRun(releaseId).before(buildRelationVertexId(relation, diffTypeDelete)))
			}
		}
	}

	for _, c := range r.columns {
		releaseStmts = append(releaseStmts, keepsStoredData(Statement{
			DDL:         fmt.Sprintf("%s ALTER COLUMN %s DROP DEFAULT", alterTablePrefix(tableName), schema.EscapeIdentifier(c.Name)),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}))
		for _, f := range c.DefaultDependsOnFunctions {
			deps = append(deps, mustRun(releaseId).before(buildFunctionVertexId(f, diffTypeDelete)))
		}

		newColumn, ok := newColumnsByName[c.GetName()]
		if !ok || newColumn.Default == "" {
			continue
		}
		restoreStmts = append(restoreStmts, keepsStoredData(Statement{
			DDL:         fmt.Sprintf("%s ALTER COLUMN %s SET DEFAULT %s", alterTablePrefix(tableName), schema.EscapeIdentifier(newColumn.Name), newColumn.Default),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}))
		for _, f := range newColumn.DefaultDependsOnFunctions {
			deps = append(deps, mustRun(restoreId).after(buildFunctionVertexId(f, diffTypeAddAlter)))
		}
	}

	return partialSQLGraph{
		vertices: []sqlVertex{
			{id: releaseId, priority: sqlPriorityUnset, statements: releaseStmts},
			{id: restoreId, priority: sqlPrioritySooner, statements: restoreStmts},
		},
		dependencies: deps,
	}, nil
}
