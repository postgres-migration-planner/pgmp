package diff

import (
	"fmt"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// namedNotNullMinServerVersion is the first server on which a NOT NULL is a constraint with a name.
const namedNotNullMinServerVersion = 180000

func haveNamedNotNull(schemas ...schema.Schema) bool {
	for _, s := range schemas {
		if s.ServerVersionNum < namedNotNullMinServerVersion {
			return false
		}
	}
	return true
}

// notNullConstraintNames gives every NOT NULL of a plan the name that it has in the target.
//
// PostgreSQL names one "<table>_<column>_not_null", and adds a number when a constraint of the schema has that name
// already. So the name that a statement without one leads to depends on what ran before it, and a statement says the
// name wherever it could come out as another one. The zero value names nothing.
type notNullConstraintNames struct {
	// old and target hold the names by the column.
	old, target map[string]schema.NotNullConstraint
	// holders are the objects that have a constraint name in the schema, before or after the plan.
	holders map[schema.SchemaQualifiedName]map[string]bool
}

func newNotNullConstraintNames(old, target schema.Schema) notNullConstraintNames {
	if !haveNamedNotNull(old, target) {
		return notNullConstraintNames{}
	}
	names := notNullConstraintNames{
		old:     buildSchemaObjByNameMap(old.NotNullConstraints),
		target:  buildSchemaObjByNameMap(target.NotNullConstraints),
		holders: make(map[schema.SchemaQualifiedName]map[string]bool),
	}
	for _, s := range []schema.Schema{old, target} {
		for _, c := range s.NotNullConstraints {
			names.hold(c.Table.SchemaName, schema.EscapeIdentifier(c.ConstraintName), c.GetName())
		}
		for _, t := range s.Tables {
			for _, c := range t.CheckConstraints {
				names.hold(t.SchemaName, schema.EscapeIdentifier(c.Name), "check")
			}
		}
		for _, i := range s.Indexes {
			if i.Constraint != nil {
				names.hold(i.OwningRelName.SchemaName, i.Constraint.EscapedConstraintName, "index")
			}
		}
		for _, c := range s.ForeignKeyConstraints {
			names.hold(c.OwningTable.SchemaName, c.EscapedName, "foreign key")
		}
	}
	return names
}

func (n notNullConstraintNames) hold(schemaName, escapedName, holder string) {
	name := schema.SchemaQualifiedName{SchemaName: schemaName, EscapedName: escapedName}
	if n.holders[name] == nil {
		n.holders[name] = make(map[string]bool)
	}
	n.holders[name][holder] = true
}

// toWrite returns the escaped name that a statement has to give the NOT NULL of the column, and an empty one
// where PostgreSQL gives it the name of the target by itself.
func (n notNullConstraintNames) toWrite(table schema.SchemaQualifiedName, column string) string {
	c, ok := n.target[schema.FQEscapedColumnName(table, column)]
	if !ok {
		return ""
	}
	escapedName := schema.EscapeIdentifier(c.ConstraintName)
	byDefault := fmt.Sprintf("%s_%s_not_null", unescapeIdentifier(table.EscapedName), column)
	isFree := len(n.holders[schema.SchemaQualifiedName{SchemaName: table.SchemaName, EscapedName: escapedName}]) == 1
	if c.ConstraintName == byDefault && isFree {
		return ""
	}
	return escapedName
}

// renameStatements gives the NOT NULL of a column that has one before and after the plan the name of the target.
func (n notNullConstraintNames) renameStatements(table schema.SchemaQualifiedName, column string) []Statement {
	old, wasNotNull := n.old[schema.FQEscapedColumnName(table, column)]
	target, isNotNull := n.target[schema.FQEscapedColumnName(table, column)]
	if !wasNotNull || !isNotNull || old.ConstraintName == target.ConstraintName {
		return nil
	}
	return []Statement{renameConstraintStatement(old, target.ConstraintName)}
}

func renameConstraintStatement(old schema.NotNullConstraint, newName string) Statement {
	return keepsStoredData(Statement{
		DDL: fmt.Sprintf("%s RENAME CONSTRAINT %s TO %s",
			alterTablePrefix(old.Table), schema.EscapeIdentifier(old.ConstraintName), schema.EscapeIdentifier(newName)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
}
