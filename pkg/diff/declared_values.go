package diff

import (
	"fmt"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// declaredValues is what the declarations say about the values of columns, under the names that the columns
// have after the declared renames.
type declaredValues struct {
	// typeExpressions compute the values of a column's new type.
	typeExpressions map[lostObject]string
	// moves say where the values of a dropped column are.
	moves map[lostObject]declaredMove
}

type declaredMove struct {
	toColumn string
	// constraintName is the name of the constraint that refuses a row whose value was not moved.
	constraintName string
}

func (t *declaredTransition) declaredValues() (declaredValues, error) {
	values := declaredValues{typeExpressions: make(map[lostObject]string), moves: make(map[lostObject]declaredMove)}
	for _, r := range t.relations {
		for _, c := range r.columns {
			if c.typeExpression != "" {
				values.typeExpressions[c.lostObject()] = c.typeExpression
			}
			if c.movedTo != nil {
				constraintName, err := temporaryName(t.randReader)
				if err != nil {
					return declaredValues{}, err
				}
				values.moves[c.lostObject()] = declaredMove{toColumn: c.movedTo.current, constraintName: constraintName}
			}
		}
	}
	return values, nil
}

// holdsMovedValue is the condition that a row satisfies when it has no value in the old column, or one in
// the new column as well. Unlike IS NULL, num_nonnulls takes a composite value of nulls for a value.
func holdsMovedValue(old, new string) string {
	return fmt.Sprintf("pg_catalog.num_nonnulls(%s) <= pg_catalog.num_nonnulls(%s)", schema.EscapeIdentifier(old), schema.EscapeIdentifier(new))
}

// movedValuesChecks fail when a row has a value in a deleted column and none in the column that the
// declaration moves it to. They run before the plan changes anything.
func (t *declaredTransition) movedValuesChecks() []Statement {
	var checks []Statement
	for _, r := range t.relations {
		for _, c := range r.columns {
			if c.movedTo == nil || r.isDeleted {
				continue
			}
			checks = append(checks, Statement{
				DDL: doBlock(
					fmt.Sprintf("IF EXISTS (SELECT FROM %s WHERE NOT (%s)) THEN",
						r.original.GetFQEscapedName(), holdsMovedValue(c.original, c.movedTo.original)),
					fmt.Sprintf("\tRAISE EXCEPTION USING ERRCODE = 'check_violation', MESSAGE = %s;", schema.EscapeLiteral(fmt.Sprintf(
						"values of column %s were not moved to column %s", schema.FQEscapedColumnName(r.original, c.original),
						schema.EscapeIdentifier(c.movedTo.original)))),
					"END IF;",
				),
				Timeout:     statementTimeoutMovedValuesCheck,
				LockTimeout: lockTimeoutDefault,
				Hazards: []MigrationHazard{{
					Type:    MigrationHazardTypeImpactsDatabasePerformance,
					Message: "This reads every row of the table. It doesn't prevent reads/writes to the table.",
				}},
			})
		}
	}
	return checks
}

// requireMovedValues keeps the condition true from the check of the old rows to the drop of the column: a
// constraint that is added without a scan refuses new rows, and is then validated without locking them out.
// PostgreSQL drops it together with the column.
func (d declaredValues) requireMovedValues(diff tableDiff) []Statement {
	table := diff.new.SchemaQualifiedName
	var stmts []Statement
	for _, column := range diff.columnsDiff.deletes {
		move, ok := d.moves[lostObject{relation: table.GetName(), column: column.Name}]
		if !ok {
			continue
		}
		name := schema.EscapeIdentifier(move.constraintName)
		stmts = append(stmts, Statement{
			DDL:         fmt.Sprintf("%s CHECK (%s) NOT VALID", addConstraintPrefix(table, name), holdsMovedValue(column.Name, move.toColumn)),
			Timeout:     statementTimeoutDefault,
			LockTimeout: lockTimeoutDefault,
		}, validateConstraintStatement(table, name))
	}
	return stmts
}
