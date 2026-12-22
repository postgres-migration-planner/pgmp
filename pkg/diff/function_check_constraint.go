package diff

import (
	"fmt"
	"slices"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// A check constraint that calls a function has vertices of its own, the way a table's policies do
// (see tablePoliciesSQLVertexGenerator), because the function may need the table: a function that
// takes the table's row is created after the table and dropped before it, so a constraint that calls
// it can be neither added nor dropped among the table's own statements.
//
// The vertex that adds, replaces or validates the constraint runs after the table's own statements
// and after every function the constraint calls is created or replaced, so the rows are validated by
// the new body. The vertex that drops a constraint before a function it calls is dropped runs before
// both. Every other constraint statement is one of the table's own.

func callsFunction(con schema.CheckConstraint) bool {
	return len(con.DependsOnFunctions) > 0
}

// checkConstraintReplacement is a constraint whose change PostgreSQL cannot make in place.
type checkConstraintReplacement struct {
	old, new schema.CheckConstraint
}

// tableCheckConstraintChanges is what the plan does to the check constraints of a table it keeps,
// by the place each statement runs in.
//
// A changed constraint is changed whole, its DROP immediately followed by its ADD, so the table is
// not left without it while other statements run. Exception: a constraint whose old expression calls
// a function the plan drops, or reads a column whose type or generation expression the plan changes,
// is dropped before that, and its ADD follows on its own.
type tableCheckConstraintChanges struct {
	// own are changed among the table's own statements.
	own listDiff[schema.CheckConstraint, checkConstraintDiff]
	// droppedBeforeFunctions are dropped before a function they call.
	droppedBeforeFunctions []schema.CheckConstraint
	// added, replaced and altered call a function in the new schema and are written after it.
	added    []schema.CheckConstraint
	replaced []checkConstraintReplacement
	altered  []checkConstraintDiff
}

func buildTableCheckConstraintChanges(diff tableDiff, droppedFunctions map[string]bool) tableCheckConstraintChanges {
	typeChangedColumns := typeChangedColumnNames(diff)
	expressionChangedColumns := buildSchemaObjByNameMap(expressionChangedColumns(diff))
	readsChangedColumn := func(con schema.CheckConstraint) bool {
		return slices.ContainsFunc(con.KeyColumns, func(column string) bool {
			_, expressionChanged := expressionChangedColumns[column]
			return typeChangedColumns[column] || expressionChanged
		})
	}
	addedByName := buildSchemaObjByNameMap(diff.checkConstraintDiff.adds)

	var changes tableCheckConstraintChanges
	replacedByName := make(map[string]bool)
	for _, old := range diff.checkConstraintDiff.deletes {
		if callsAnyFunction(old.DependsOnFunctions, droppedFunctions) {
			changes.droppedBeforeFunctions = append(changes.droppedBeforeFunctions, old)
			continue
		}
		if con, changed := addedByName[old.GetName()]; changed && callsFunction(con) && !readsChangedColumn(old) {
			changes.replaced = append(changes.replaced, checkConstraintReplacement{old: old, new: con})
			replacedByName[old.GetName()] = true
			continue
		}
		changes.own.deletes = append(changes.own.deletes, old)
	}
	for _, con := range diff.checkConstraintDiff.adds {
		switch {
		case replacedByName[con.GetName()]:
		case callsFunction(con):
			changes.added = append(changes.added, con)
		default:
			changes.own.adds = append(changes.own.adds, con)
		}
	}
	for _, d := range diff.checkConstraintDiff.alters {
		if callsFunction(d.new) {
			changes.altered = append(changes.altered, d)
		} else {
			changes.own.alters = append(changes.own.alters, d)
		}
	}
	return changes
}

func buildFunctionCheckConstraintVertexId(table schema.SchemaQualifiedName, con schema.CheckConstraint, d diffType) sqlVertexId {
	return buildSchemaObjVertexId("function_check_constraint",
		fmt.Sprintf("%s.%s", table.GetFQEscapedName(), schema.EscapeIdentifier(con.Name)), d)
}

// functionCheckConstraintsPartialGraph emits the vertices of the check constraints whose statements
// are not their table's own.
func functionCheckConstraintsPartialGraph(
	tableDiffs listDiff[schema.Table, tableDiff],
	droppedFunctions map[string]bool,
) (partialSQLGraph, error) {
	var graph partialSQLGraph
	write := func(table schema.SchemaQualifiedName, con schema.CheckConstraint, stmts []Statement) {
		if len(stmts) == 0 {
			return
		}
		id := buildFunctionCheckConstraintVertexId(table, con, diffTypeAddAlter)
		// Validating the constraint runs the function, and what the body of a function that is not
		// SQL-standard uses is not recorded. Running the vertex late leaves that in place first.
		graph.vertices = append(graph.vertices, sqlVertex{id: id, priority: sqlPriorityLater, statements: stmts})
		graph.dependencies = append(graph.dependencies,
			mustRun(id).after(buildTableVertexId(table, diffTypeAddAlter)),
			mustRun(id).after(buildFunctionCheckConstraintVertexId(table, con, diffTypeDelete)))
		for _, f := range con.DependsOnFunctions {
			graph.dependencies = append(graph.dependencies, mustRun(id).after(buildFunctionVertexId(f, diffTypeAddAlter)))
		}
	}
	dropBeforeFunctions := func(table schema.SchemaQualifiedName, con schema.CheckConstraint, tableVertex sqlVertexId) {
		id := buildFunctionCheckConstraintVertexId(table, con, diffTypeDelete)
		graph.vertices = append(graph.vertices, sqlVertex{
			id:         id,
			priority:   sqlPrioritySooner,
			statements: []Statement{dropCheckConstraintStatement(table, con)},
		})
		graph.dependencies = append(graph.dependencies, mustRun(id).before(tableVertex))
		for _, f := range con.DependsOnFunctions {
			graph.dependencies = append(graph.dependencies, mustRun(id).before(buildFunctionVertexId(f, diffTypeDelete)))
		}
	}

	for _, table := range tableDiffs.adds {
		csg := checkConstraintSQLVertexGenerator{tableName: table.SchemaQualifiedName, isNewTable: true}
		for _, con := range table.CheckConstraints {
			if !callsFunction(con) {
				continue
			}
			stmts, err := csg.Add(con)
			if err != nil {
				return partialSQLGraph{}, fmt.Errorf("generating add statements for check constraint %s: %w", con.Name, err)
			}
			// Remove hazards from statements since the table is brand new
			write(table.SchemaQualifiedName, con, stripMigrationHazards(stmts...))
		}
	}
	for _, table := range tableDiffs.deletes {
		for _, con := range table.CheckConstraints {
			// The table's own drop takes the constraint with it, unless the function goes too.
			if callsAnyFunction(con.DependsOnFunctions, droppedFunctions) {
				dropBeforeFunctions(table.SchemaQualifiedName, con, buildTableVertexId(table.SchemaQualifiedName, diffTypeDelete))
			}
		}
	}
	for _, td := range tableDiffs.alters {
		table := td.new.SchemaQualifiedName
		csg := checkConstraintSQLVertexGenerator{tableName: table}
		changes := buildTableCheckConstraintChanges(td, droppedFunctions)
		for _, con := range changes.droppedBeforeFunctions {
			dropBeforeFunctions(table, con, buildTableVertexId(table, diffTypeAddAlter))
		}
		for _, con := range changes.added {
			stmts, err := csg.Add(con)
			if err != nil {
				return partialSQLGraph{}, fmt.Errorf("generating add statements for check constraint %s: %w", con.Name, err)
			}
			write(table, con, stmts)
		}
		for _, r := range changes.replaced {
			stmts, err := csg.Add(r.new)
			if err != nil {
				return partialSQLGraph{}, fmt.Errorf("generating add statements for check constraint %s: %w", r.new.Name, err)
			}
			write(table, r.new, append([]Statement{dropCheckConstraintStatement(table, r.old)}, stmts...))
			// Dropping a column the old expression reads takes the constraint with it.
			graph.dependencies = append(graph.dependencies,
				mustRun(buildFunctionCheckConstraintVertexId(table, r.new, diffTypeAddAlter)).before(buildTableContractVertexId(table)))
		}
		for _, d := range changes.altered {
			stmts, err := csg.Alter(d)
			if err != nil {
				return partialSQLGraph{}, fmt.Errorf("generating alter statements for check constraint %s: %w", d.new.Name, err)
			}
			write(table, d.new, stmts)
		}
	}
	return graph, nil
}

// keptCheckConstraintsByFunction maps the name of every function a check constraint calls, directly
// or through the SQL-standard bodies of others, to the constraints the plan keeps without validating
// their rows.
func keptCheckConstraintsByFunction(tableDiffs listDiff[schema.Table, tableDiff], functions []schema.Function) map[string][]string {
	functionsByName := buildSchemaObjByNameMap(functions)
	kept := make(map[string][]string)
	for _, td := range tableDiffs.alters {
		for _, d := range td.checkConstraintDiff.alters {
			if d.new.IsValid && !d.old.IsValid {
				continue
			}
			constraint := fmt.Sprintf("%s on table %s", schema.EscapeIdentifier(d.new.Name), td.new.GetFQEscapedName())
			reached := make(map[string]bool)
			next := d.new.DependsOnFunctions
			for len(next) > 0 {
				name := next[0].GetName()
				next = next[1:]
				if reached[name] {
					continue
				}
				reached[name] = true
				kept[name] = append(kept[name], constraint)
				next = append(next[:len(next):len(next)], functionsByName[name].DependsOnFunctions...)
			}
		}
	}
	return kept
}
