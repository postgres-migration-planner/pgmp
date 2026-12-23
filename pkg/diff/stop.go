package diff

import (
	"fmt"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// Stop is a place in a plan where a step can lose or distort data, or has more than one meaning. The planner
// does not take it: a person keeps one option.
type Stop struct {
	// Object is what the stop is about, e.g. `column "public"."t"."a"`.
	Object string `json:"object"`
	// Options are the ways to go on. The rest of the plan is right after each of them.
	Options []StopOption `json:"options"`
}

// StopOption is one way to go on.
type StopOption struct {
	Name string `json:"name"`
	// Comment says what the option loses, or what a person has to write in it.
	Comment    string      `json:"comment"`
	Statements []Statement `json:"statements"`
}

// The parts of an option in angle brackets are for a person to write. PostgreSQL refuses the statement until
// then.
const (
	holeExpression = "<expression>"
	holeNextValue  = "<next value>"
)

const (
	optionRename          = "rename"
	optionDropAndCreate   = "drop-and-create"
	optionDrop            = "drop"
	optionChangeType      = "change-type"
	optionAfterExisting   = "after-existing-values"
	optionKeepNextValue   = "keep-next-value"
	optionStatedNextValue = "stated-next-value"
	optionSetUnlogged     = "set-unlogged"
)

// stopKind is a step that the planner never takes by itself. The types of this package that implement it are
// all there are: ambiguousRename, droppedTable, droppedColumn, droppedSequence, droppedIdentity, changedType,
// changedNextValue and unloggedRelation.
type stopKind interface {
	object() string
	// reason says why a person has to decide.
	reason() string
	options() []StopOption
}

// stopStatement is the statement of a plan that holds the stop. It fails when it is run.
func stopStatement(kind stopKind) Statement {
	return Statement{
		DDL: fmt.Sprintf("DO $pgmp$ BEGIN RAISE EXCEPTION USING MESSAGE = %s; END $pgmp$",
			schema.EscapeLiteral(fmt.Sprintf("decide about %s: %s", kind.object(), kind.reason()))),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{{Type: MigrationHazardTypeNeedsDecision, Message: kind.reason()}},
		Stop:        &Stop{Object: kind.object(), Options: kind.options()},
	}
}

// withOption returns the statements with one option of each stop in place of it. An index past the last option
// takes the last. The holes are filled with values that a schema without rows accepts.
func withOption(statements []Statement, index int) []Statement {
	var chosen []Statement
	for _, stmt := range statements {
		if stmt.Stop == nil {
			chosen = append(chosen, stmt)
			continue
		}
		options := stmt.Stop.Options
		for _, s := range withOption(options[min(index, len(options)-1)].Statements, index) {
			if s.withFilledHole != "" {
				s.DDL = s.withFilledHole
			}
			chosen = append(chosen, s)
		}
	}
	return chosen
}

// firstOptions returns the statements with the first option of each stop in place of it, as they are printed.
func firstOptions(statements []Statement) []Statement {
	var first []Statement
	for _, stmt := range statements {
		if stmt.Stop == nil {
			first = append(first, stmt)
			continue
		}
		first = append(first, stmt.Stop.Options[0].Statements...)
	}
	return first
}

// mostOptions is the number of options of the stop that has the most, and 1 without a stop: that many runs
// take every option once.
func mostOptions(statements []Statement) int {
	most := 1
	for _, stmt := range statements {
		if stmt.Stop != nil {
			most = max(most, len(stmt.Stop.Options))
		}
	}
	return most
}

func tableObject(name schema.SchemaQualifiedName) string {
	return "table " + name.GetFQEscapedName()
}

func columnObject(table schema.SchemaQualifiedName, column string) string {
	return "column " + schema.FQEscapedColumnName(table, column)
}

func sequenceObject(name schema.SchemaQualifiedName) string {
	return "sequence " + name.GetFQEscapedName()
}

// ambiguousRename is a table or a column that disappears while one that it could have become appears. Both
// options lead to the same schema, so what follows is right after each.
type ambiguousRename struct {
	// from is the object that disappears and to is what the target calls the one that appears.
	from, to string
	// others are the pairs that could be a rename in place of this one.
	others []string
	rename []Statement
	// changesValues is whether the renamed column also gets a type that does not hold every value.
	changesValues bool
	// keepsDefault is whether the created column does not get the default of the target.
	keepsDefault bool
	// dropAndCreate is nil when the planner cannot plan it, for the reason notPlanned.
	dropAndCreate []Statement
	notPlanned    error
}

func (a ambiguousRename) object() string { return a.from }

func (a ambiguousRename) reason() string {
	return fmt.Sprintf("it is gone from the target and %s is new there. A rename keeps the data; a drop and a create lose it", a.to)
}

func (a ambiguousRename) options() []StopOption {
	rename := StopOption{Name: optionRename, Statements: a.rename}
	var comments []string
	if a.changesValues {
		comments = append(comments, "The type changes as well: write the expression that gives each row its new value. The values can change.")
	}
	if len(a.others) > 0 {
		comments = append(comments, fmt.Sprintf("The plan has no option for the other pairs that could be a rename: %s.", strings.Join(a.others, ", ")))
	}
	if a.notPlanned != nil {
		comments = append(comments, fmt.Sprintf("The plan has no option to drop and create it: %s", strings.ReplaceAll(a.notPlanned.Error(), "\n", " ")))
		rename.Comment = strings.Join(comments, " ")
		return []StopOption{rename}
	}
	rename.Comment = strings.Join(comments, " ")
	loss := fmt.Sprintf("Loses the data of %s.", a.from)
	if a.keepsDefault {
		loss += " The rows that exist get the old default or none, because the new one needs something that the plan has only later."
	}
	return []StopOption{rename, {
		Name:       optionDropAndCreate,
		Comment:    loss,
		Statements: a.dropAndCreate,
	}}
}

type droppedTable struct {
	table schema.Table
	drop  Statement
}

func (d droppedTable) object() string { return tableObject(d.table.SchemaQualifiedName) }
func (d droppedTable) reason() string { return "every row of the table is lost when it is dropped" }
func (d droppedTable) options() []StopOption {
	return []StopOption{{Name: optionDrop, Comment: "Loses every row of the table.", Statements: []Statement{d.drop}}}
}

type droppedColumn struct {
	table  schema.SchemaQualifiedName
	column schema.Column
	drop   Statement
}

func (d droppedColumn) object() string { return columnObject(d.table, d.column.Name) }
func (d droppedColumn) reason() string { return "every value of the column is lost when it is dropped" }
func (d droppedColumn) options() []StopOption {
	return []StopOption{{Name: optionDrop, Comment: "Loses every value of the column.", Statements: []Statement{d.drop}}}
}

// droppedSequence is a sequence that does not go along with its column or table.
type droppedSequence struct {
	sequence schema.Sequence
	drop     Statement
}

func (d droppedSequence) object() string { return sequenceObject(d.sequence.SchemaQualifiedName) }
func (d droppedSequence) reason() string {
	return "the next value of the sequence is lost when it is dropped"
}
func (d droppedSequence) options() []StopOption {
	return []StopOption{{Name: optionDrop, Comment: "Loses the next value of the sequence.", Statements: []Statement{d.drop}}}
}

// droppedIdentity is an identity whose column stays.
type droppedIdentity struct {
	table  schema.SchemaQualifiedName
	column schema.Column
	drop   Statement
}

func (d droppedIdentity) object() string {
	return "identity of " + columnObject(d.table, d.column.Name)
}
func (d droppedIdentity) reason() string {
	return "the next value of the identity is lost when it is dropped"
}
func (d droppedIdentity) options() []StopOption {
	return []StopOption{{Name: optionDrop, Comment: "Loses the next value of the identity.", Statements: []Statement{d.drop}}}
}

// changedType is a column whose new type is not in the table of the changes that keep every value (see
// valuePreservingTypeChanges).
type changedType struct {
	table    schema.SchemaQualifiedName
	old, new schema.Column
	hazards  []MigrationHazard
}

func (c changedType) object() string { return columnObject(c.table, c.old.Name) }

func (c changedType) reason() string {
	return fmt.Sprintf("the change from %s to %s can round, cut or replace the values", c.old.Type, c.new.Type)
}

func (c changedType) options() []StopOption {
	change := typeChangeStatement(c.table, c.new, holeExpression)
	change.withFilledHole = typeChangeStatement(c.table, c.new, "NULL::"+c.new.Type).DDL
	change.Hazards = append(change.Hazards, c.hazards...)

	// What reads the column stays around it, which a drop would take along.
	created := typeChangeStatement(c.table, c.new, c.valueOfCreatedColumn())
	created.Hazards = append(created.Hazards, c.hazards...)
	return []StopOption{
		{
			Name: optionChangeType,
			Comment: fmt.Sprintf("Write the %s expression that gives each row its new value, for example a cast of %s. The values can change.",
				c.new.Type, schema.EscapeIdentifier(c.old.Name)),
			Statements: []Statement{change},
		},
		{
			Name:       optionDropAndCreate,
			Comment:    "Loses every value of the column. Every row gets the value that a new column would have.",
			Statements: []Statement{created},
		},
	}
}

func (c changedType) valueOfCreatedColumn() string {
	switch {
	case c.new.Identity != nil:
		return fmt.Sprintf("pg_catalog.nextval(pg_catalog.pg_get_serial_sequence(%s, %s))",
			schema.EscapeLiteral(c.table.GetFQEscapedName()), schema.EscapeLiteral(c.new.Name))
	case c.new.Default != "":
		return "(" + c.new.Default + ")"
	default:
		return "NULL::" + c.new.Type
	}
}

// changedNextValue is a sequence that starts to number a column with rows, or one that changes.
type changedNextValue struct {
	name    string
	because string
	change  nextValueChange
}

func (c changedNextValue) object() string        { return c.name }
func (c changedNextValue) reason() string        { return c.because }
func (c changedNextValue) options() []StopOption { return c.change.options() }

// unloggedRelation is a table or a sequence that becomes unlogged.
type unloggedRelation struct {
	name string
	set  Statement
}

func (u unloggedRelation) object() string { return u.name }
func (u unloggedRelation) reason() string {
	return "PostgreSQL empties an unlogged table or sequence after a crash"
}
func (u unloggedRelation) options() []StopOption {
	return []StopOption{{Name: optionSetUnlogged, Comment: "Loses the data after a crash of the server.", Statements: []Statement{u.set}}}
}
