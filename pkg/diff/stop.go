package diff

import (
	"fmt"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// StoredDataEffect is KeepsStoredData or a *Stop.
type StoredDataEffect interface{ isStoredDataEffect() }

// KeepsStoredData is the claim that a statement loses, rewrites and reinterprets nothing that the rows hold, and
// that no row comes to repeat a value because of it.
type KeepsStoredData struct{}

func (KeepsStoredData) isStoredDataEffect() {}

func (*Stop) isStoredDataEffect() {}

// keepsStoredData returns the statement with the claim of the generator that writes it.
func keepsStoredData(stmt Statement) Statement {
	stmt.StoredData = KeepsStoredData{}
	return stmt
}

// judged returns the statement, or a stop in place of one about which nothing is said.
func judged(stmt Statement) Statement {
	if stmt.StoredData == nil {
		return stopFor(unjudgedStatement{stmt})
	}
	return stmt
}

func allJudged(statements []Statement) []Statement {
	var result []Statement
	for _, stmt := range statements {
		result = append(result, judged(stmt))
	}
	return result
}

// Stop returns the stop that the statement of a plan holds, and nil when the statement keeps the stored data.
func (s Statement) Stop() *Stop {
	stop, _ := judged(s).StoredData.(*Stop)
	return stop
}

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
	Comment string `json:"comment"`
	// Statements make no claim about the stored data: whoever keeps the option decides about it.
	Statements []Statement `json:"statements"`
}

// The parts of an option in angle brackets are for a person to write. PostgreSQL refuses the statement until
// then.
const (
	holeExpression = "<expression>"
	holeNextValue  = "<next value>"
)

const (
	optionRename = "rename"
	// optionRenameTo and optionSetSchemaTo are followed by the name that the table gets, so that each option of a
	// table with several candidates has a name of its own.
	optionRenameTo        = "rename-to"
	optionSetSchemaTo     = "set-schema-to"
	optionDropAndCreate   = "drop-and-create"
	optionDrop            = "drop"
	optionChangeType      = "change-type"
	optionAfterExisting   = "after-existing-values"
	optionKeepNextValue   = "keep-next-value"
	optionStatedNextValue = "stated-next-value"
	optionSetUnlogged     = "set-unlogged"
	optionSetExpression   = "set-expression"
	optionSetDefault      = "set-default"
	optionDropDefault     = "drop-default"
	optionUpdate          = "update"
	optionRun             = "run"
)

// stopKind is a step that the planner never takes by itself. The types of this package that implement it are
// all there are: ambiguousRename, vanishedTable, droppedTable, droppedColumn, droppedSequence, droppedIdentity, droppedExtension,
// updatedExtension, changedType, changedExpression, recreatedColumn, changedNextValue, unprovenDefault,
// unloggedRelation and unjudgedStatement.
type stopKind interface {
	object() string
	// reason says why a person has to decide.
	reason() string
	options() []StopOption
}

// stopStatement returns the statement of a plan that holds the stop. It fails when it is run.
func stopFor(kind stopKind) Statement {
	return Statement{
		DDL: fmt.Sprintf("DO $pgmp$ BEGIN RAISE EXCEPTION USING MESSAGE = %s; END $pgmp$",
			schema.EscapeLiteral(fmt.Sprintf("decide about %s: %s", kind.object(), kind.reason()))),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{{Type: MigrationHazardTypeNeedsDecision, Message: kind.reason()}},
		StoredData:  &Stop{Object: kind.object(), Options: kind.options()},
	}
}

// withOption returns the statements with one option of each stop in place of it. An index past the last option
// takes the last. The holes are filled with values that a schema without rows accepts.
func withOption(statements []Statement, index int) []Statement {
	var chosen []Statement
	for _, stmt := range statements {
		stop, ok := stmt.StoredData.(*Stop)
		if !ok {
			chosen = append(chosen, stmt)
			continue
		}
		options := stop.Options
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
		if stop, ok := stmt.StoredData.(*Stop); ok {
			first = append(first, stop.Options[0].Statements...)
			continue
		}
		first = append(first, stmt)
	}
	return first
}

// mostOptions is the number of options of the stop that has the most, and 1 without a stop: that many runs
// take every option once.
func mostOptions(statements []Statement) int {
	most := 1
	for _, stmt := range statements {
		if stop, ok := stmt.StoredData.(*Stop); ok {
			most = max(most, len(stop.Options))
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

func domainObject(name schema.SchemaQualifiedName) string {
	return "domain " + name.GetFQEscapedName()
}

func sequenceObject(name schema.SchemaQualifiedName) string {
	return "sequence " + name.GetFQEscapedName()
}

// ambiguousRename is a column that disappears while one that it could have become appears in its table. Both
// options lead to the same schema, so what follows is right after each.
type ambiguousRename struct {
	// from is the object that disappears and to is what the target calls the one that appears.
	from, to string
	// others are the pairs that could be a rename in place of this one.
	others []string
	// canBeSwapped is whether another rename of the plan fits crosswise with this one.
	canBeSwapped bool
	rename       []Statement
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
	others := a.aboutOthers()
	comments = append(comments, others...)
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
		Comment:    strings.Join(append([]string{loss}, others...), " "),
		Statements: a.dropAndCreate,
	}}
}

// aboutOthers says what else the objects could have become. The pair is only the most similar one.
func (a ambiguousRename) aboutOthers() []string {
	if len(a.others) == 0 {
		return nil
	}
	comments := []string{fmt.Sprintf("The plan has no option for the other pairs that could be a rename: %s.", strings.Join(a.others, ", "))}
	if a.canBeSwapped {
		comments = append(comments, "If one of those is the true one, keeping rename in both stops swaps the values, "+
			"and no check of the schema sees it.")
	}
	return comments
}

// vanishedTable is a table that disappears while new ones that it could have become appear. Renaming it moves
// everything that points at it, so each option carries the rest of the plan from the schema that it leaves.
type vanishedTable struct {
	table schema.SchemaQualifiedName
	// renames are the options to rename it or to move it, the most similar candidate first.
	renames []tableRename
	// refused are the candidates that have no option, with the reason.
	refused []*refusedRename
	// withoutOption are all the candidates, the most similar first, when the plan would have too many paths with an
	// option for each. There are no renames then.
	withoutOption []possibleRename
	// dropAndCreate is nil when the planner cannot plan it, for the reason notPlanned.
	dropAndCreate []Statement
	notPlanned    error
}

// tableRename is the option that renames a table to one candidate: the rename and the rest of the plan.
type tableRename struct {
	pair       possibleRename
	statements []Statement
}

func (v vanishedTable) object() string { return tableObject(v.table) }

func (v vanishedTable) reason() string {
	if len(v.withoutOption) > 0 {
		return fmt.Sprintf("it is gone from the target and could have become %s. A drop and a create lose the data, and the plan "+
			"has no option to rename it", v.candidatesWithoutOption())
	}
	var candidates []string
	keeps := "A rename"
	for _, r := range v.renames {
		candidates = append(candidates, r.pair.to())
		if r.pair.isMove() {
			keeps = "A move to the other schema"
		}
	}
	if len(candidates) == 1 {
		return fmt.Sprintf("it is gone from the target and %s is new there. %s keeps the data; a drop and a create lose it", candidates[0], keeps)
	}
	return fmt.Sprintf("it is gone from the target and %s are new there. A rename to the one that it became keeps the data; "+
		"a drop and a create lose it", strings.Join(candidates, ", "))
}

func (v vanishedTable) options() []StopOption {
	var notPlanned, refused string
	if v.notPlanned != nil {
		notPlanned = fmt.Sprintf("The plan has no option to drop and create it: %s", strings.ReplaceAll(v.notPlanned.Error(), "\n", " "))
	}
	for _, r := range v.refused {
		refused += r.comment()
	}
	if len(v.withoutOption) > 0 {
		refused = aboutMissingRename(v.candidatesWithoutOption(),
			fmt.Sprintf("with one for each candidate of every table that disappears it would have more than %d paths", maxTableRenamePaths))
	}
	var options []StopOption
	for _, r := range v.renames {
		options = append(options, StopOption{Name: r.pair.tableOptionName(), Comment: notPlanned, Statements: r.statements})
	}
	if v.notPlanned != nil {
		options[0].Comment = strings.TrimSpace(options[0].Comment + refused)
		return options
	}
	return append(options, StopOption{
		Name:       optionDropAndCreate,
		Comment:    fmt.Sprintf("Loses the data of %s.", v.object()) + refused,
		Statements: v.dropAndCreate,
	})
}

func (v vanishedTable) candidatesWithoutOption() string {
	var candidates []string
	for _, pair := range v.withoutOption {
		candidates = append(candidates, pair.to())
	}
	return strings.Join(candidates, " or ")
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

// droppedExtension can have tables of its own, which the schema model does not hold.
type droppedExtension struct {
	extension schema.Extension
	drop      Statement
}

func (d droppedExtension) object() string { return "extension " + d.extension.EscapedName }
func (d droppedExtension) reason() string {
	return "the tables that belong to the extension are dropped with it, with every row"
}
func (d droppedExtension) options() []StopOption {
	return []StopOption{{Name: optionDrop, Comment: "Loses every row of the tables that belong to the extension.", Statements: []Statement{d.drop}}}
}

// updatedExtension runs a script that the planner does not read.
type updatedExtension struct {
	extension schema.Extension
	update    Statement
}

func (u updatedExtension) object() string { return "extension " + u.extension.EscapedName }
func (u updatedExtension) reason() string {
	return "the update runs a script of the extension, which can change the rows of its tables and columns of its types"
}
func (u updatedExtension) options() []StopOption {
	return []StopOption{{Name: optionUpdate, Comment: "Read what the versions in between change.", Statements: []Statement{u.update}}}
}

// changedExpression is a stored generated column whose values are computed again.
type changedExpression struct {
	table  schema.SchemaQualifiedName
	column schema.Column
	set    Statement
}

func (c changedExpression) object() string { return columnObject(c.table, c.column.Name) }
func (c changedExpression) reason() string {
	return "the new expression replaces the stored value of every row"
}
func (c changedExpression) options() []StopOption {
	return []StopOption{{Name: optionSetExpression, Comment: "Loses the values that the old expression gave, in every row.", Statements: []Statement{c.set}}}
}

// unprovenDefault can draw from a sequence that the planner cannot name, so it has no next value to offer.
type unprovenDefault struct {
	// holder is the column or the domain.
	holder string
	// option is set-default, or drop-default for a column that is left with the default of its domain.
	option string
	set    Statement
}

func (u unprovenDefault) object() string { return "default of " + u.holder }
func (u unprovenDefault) reason() string {
	return "the plan cannot tell whether the default draws from a sequence, so a new row could repeat a value that a row has"
}
func (u unprovenDefault) options() []StopOption {
	return []StopOption{{Name: u.option, Comment: "Check first that it gives no value that a row has.", Statements: []Statement{u.set}}}
}

// unjudgedStatement is one whose author did not say what it does to the stored data.
type unjudgedStatement struct{ statement Statement }

func (u unjudgedStatement) object() string { return "statement " + u.statement.DDL }
func (u unjudgedStatement) reason() string {
	return "nothing says whether it changes what the rows hold"
}
func (u unjudgedStatement) options() []StopOption {
	return []StopOption{{Name: optionRun, Comment: "Read what it does to the rows.", Statements: []Statement{u.statement}}}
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
