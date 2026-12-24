package diff

import (
	"fmt"
	"slices"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// PostgreSQL has no statement that makes a plain column a generated one, or a virtual column a plain one. The
// plan drops such a column and adds it again in one stop, so what reads the column is dropped before the table's
// statements and created after them. The objects below know the columns they read; the definition of a trigger, a
// foreign key and extended statistics is searched for the name instead, which can only find too many.

// isRecreated reports whether the plan drops the column and adds it again.
func isRecreated(old, new schema.Column) bool {
	return (old.GeneratedColumnType == "" && new.GeneratedColumnType != "") ||
		(old.GeneratedColumnType == schema.GeneratedColumnTypeVirtual && new.GeneratedColumnType == "")
}

// dropExpressionMinServerVersion is the first server on which DROP EXPRESSION leaves nothing of the expression. On
// PostgreSQL 14 the column goes on depending on every function and type that the expression used, and dropping one
// of these, at any time later, drops the column with its values and without a word.
const dropExpressionMinServerVersion = 150000

// losesExpression reports whether a stored generated column becomes a plain one, which keeps its values.
func losesExpression(old, new schema.Column) bool {
	return old.GeneratedColumnType == schema.GeneratedColumnTypeStored && new.GeneratedColumnType == ""
}

// writesExpression reports whether altering old into new writes the generation expression of new.
func writesExpression(old, new schema.Column) bool {
	return changesGenerationExpression(old, new) || (isRecreated(old, new) && new.GeneratedColumnType != "")
}

// recreatedColumns returns the columns, as the target declares them, that the plan drops and adds again.
func recreatedColumns(alters []columnDiff) []schema.Column {
	var columns []schema.Column
	for _, d := range alters {
		if isRecreated(d.old, d.new) {
			columns = append(columns, d.new)
		}
	}
	return columns
}

func readsAnyColumn(read []string, columns []schema.Column) bool {
	return slices.ContainsFunc(columns, func(c schema.Column) bool { return slices.Contains(read, c.Name) })
}

func namesAnyColumn(definition string, columns []schema.Column) bool {
	return slices.ContainsFunc(columns, func(c schema.Column) bool {
		return strings.Contains(definition, strings.Trim(schema.EscapeIdentifier(c.Name), `"`))
	})
}

// recreatedColumn is a stop: the values of the column are lost.
type recreatedColumn struct {
	table    schema.SchemaQualifiedName
	old, new schema.Column
	drop     Statement
	add      []Statement
}

func (r recreatedColumn) object() string { return columnObject(r.table, r.old.Name) }

func (r recreatedColumn) reason() string {
	becomes := "a generated column"
	if r.new.GeneratedColumnType == "" {
		becomes = "a plain column, because its values are not stored"
	}
	return fmt.Sprintf("PostgreSQL cannot make it %s. It is dropped and created again, and every value of it is lost", becomes)
}

func (r recreatedColumn) options() []StopOption {
	comment := "Loses every value of the column. The expression gives every row a new one."
	if r.new.GeneratedColumnType == "" {
		comment = "Loses the values that the expression gave. Every row gets the value that a new column would have."
	}
	return []StopOption{{Name: optionDropAndCreate, Comment: comment, Statements: append([]Statement{r.drop}, r.add...)}}
}
