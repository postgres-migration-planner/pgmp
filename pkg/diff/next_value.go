package diff

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// A sequence does not know the values of the rows of a column that draws from it. Where a column with rows
// starts to draw from one, or the sequence changes, the next value is a stop. Its options hold the whole
// statement, which sets the next value together with the change.

// identifierPattern matches an SQL identifier as PostgreSQL prints it.
const identifierPattern = `("(?:[^"]|"")+"|[\pL_][\pL\pN_$]*)`

var (
	// PostgreSQL prints the argument with a cast of its own when it was written as text.
	nextValueCall = regexp.MustCompile(`nextval\(\(?'(?:` + identifierPattern + `\.)?` + identifierPattern + `'(?:::text\))?::regclass\)`)
	// numberColumnTypes compare as numbers. Any other type that a default from a sequence fits is cast.
	numberColumnTypes = append([]string{"numeric"}, integerTypes...)
)

// drawnSequence returns the sequence whose next value the default is or contains.
func drawnSequence(columnDefault string, sequences []schema.Sequence) (sequence schema.Sequence, isWholeDefault, ok bool) {
	// PostgreSQL doubles the quotes of a name inside the literal.
	columnDefault = strings.ReplaceAll(columnDefault, "''", "'")
	matches := nextValueCall.FindAllStringSubmatch(columnDefault, 2)
	if len(matches) != 1 {
		return schema.Sequence{}, false, false
	}
	match := matches[0]
	// PostgreSQL leaves out the schema when the search path finds the sequence without it.
	schemaName, name := match[1], match[2]
	i := slices.IndexFunc(sequences, func(s schema.Sequence) bool {
		return s.EscapedName == schema.EscapeIdentifier(unescapeIdentifier(name)) &&
			(schemaName == "" || s.SchemaName == unescapeIdentifier(schemaName))
	})
	if i < 0 {
		return schema.Sequence{}, false, false
	}
	return sequences[i], match[0] == columnDefault, true
}

// setDefaultStatement gives a column that exists another default.
func setDefaultStatement(table schema.SchemaQualifiedName, old, new schema.Column, targetSequences []schema.Sequence) Statement {
	set := Statement{DDL: setDefaultDDL(table, new), Timeout: statementTimeoutDefault, LockTimeout: lockTimeoutDefault}
	_, _, drawsFromKnown := drawnSequence(new.Default, targetSequences)
	switch {
	case new.DefaultDrawsNothing:
		return keepsStoredData(set)
	case !drawsFromKnown || len(new.DefaultDependsOnFunctions) > 0:
		return stopFor(unprovenDefault{holder: columnObject(table, new.Name), option: optionSetDefault, set: set})
	case startsDrawingNextValue(old, new, targetSequences):
		return stopFor(nextValueOfDefault(table, new, targetSequences))
	default:
		return keepsStoredData(set)
	}
}

// startsDrawingNextValue reports whether a column that exists gets a default that draws from a sequence and can
// give another value than the old default would: it draws from another one, or computes otherwise with what it
// draws.
func startsDrawingNextValue(old, new schema.Column, targetSequences []schema.Sequence) bool {
	sequence, isWholeDefault, draws := drawnSequence(new.Default, targetSequences)
	if !draws {
		return false
	}
	before, wasWholeDefault, drewBefore := drawnSequence(old.Default, targetSequences)
	return !drewBefore || before.GetName() != sequence.GetName() || !isWholeDefault || !wasWholeDefault
}

// nextValueChange is a statement after which a sequence gives another value than a row might need.
type nextValueChange struct {
	// statement is the change itself, without a word about the next value.
	statement string
	// isAltered is whether the sequence exists: ALTER then sets its next value, because PostgreSQL refuses
	// limits that the present one is not in.
	isAltered bool
	// sequence is an SQL expression for the sequence, and next one for what it gives without a decision.
	sequence, next string
	// start is the START value of the sequence.
	start string
	// canKeepNextValue is whether the new limits hold the old START value. The present next value is not in a
	// schema.
	canKeepNextValue bool
	increment        int64
	// table and column hold the values that were drawn. An empty column means that nothing says which do.
	table  schema.SchemaQualifiedName
	column string
	// columnType is the one that the column has when the statement runs.
	columnType string
}

func (c nextValueChange) options() []StopOption {
	statement := func(ddl string) Statement {
		return Statement{DDL: ddl, Timeout: statementTimeoutDefault, LockTimeout: lockTimeoutDefault}
	}
	var options []StopOption
	if c.column != "" {
		options = append(options, StopOption{
			Name:       optionAfterExisting,
			Comment:    "Goes on past the values that the rows have when it runs. The value of a deleted row can come again.",
			Statements: []Statement{statement(c.afterExistingValues())},
		})
	}
	if c.canKeepNextValue {
		options = append(options, StopOption{
			Name:       optionKeepNextValue,
			Comment:    "Goes on where the sequence is.",
			Statements: []Statement{statement(c.statement)},
		})
	}
	stated := statement(c.statedNextValue(holeNextValue))
	stated.withFilledHole = c.statedNextValue(c.start)
	return append(options, StopOption{
		Name:       optionStatedNextValue,
		Comment:    "Write the next value.",
		Statements: []Statement{stated},
	})
}

func (c nextValueChange) direction() (furthest, isPast string) {
	if c.increment < 0 {
		return "min", "<"
	}
	return "max", ">"
}

// drawnColumn is the column as a number.
func (c nextValueChange) drawnColumn() string {
	column := schema.EscapeIdentifier(c.column)
	if !slices.Contains(numberColumnTypes, parseColumnType(c.columnType).name) {
		column += "::pg_catalog.numeric"
	}
	return column
}

// change returns the lines that make the change. The next value is in the variable next_value.
func (c nextValueChange) change() []string {
	if !c.isAltered {
		return []string{
			c.statement + ";",
			fmt.Sprintf("PERFORM pg_catalog.setval(%s, next_value, false);", c.sequence),
		}
	}
	return []string{fmt.Sprintf("EXECUTE %s || next_value;", schema.EscapeLiteral(c.statement+"\n\tRESTART WITH "))}
}

// lockRows keeps rows from being added between the reading of the values and the end of the statement.
func (c nextValueChange) lockRows() string {
	return fmt.Sprintf("LOCK TABLE %s IN SHARE ROW EXCLUSIVE MODE;", c.table.GetFQEscapedName())
}

// afterExistingValues goes on past the values of the rows, or past what the sequence gives if that is
// further.
func (c nextValueChange) afterExistingValues() string {
	furthest, isPast := c.direction()
	change := c.change()
	if !c.isAltered {
		// Another column can draw from the sequence at the same time, so a next value that is far enough stays.
		change = []string{change[0], fmt.Sprintf("IF next_value %s %s THEN", isPast, c.next), "\t" + change[1], "END IF;"}
	} else {
		change = append([]string{fmt.Sprintf("next_value := COALESCE(next_value, %s);", c.next)}, change...)
	}
	return doBlock("DECLARE next_value BIGINT;", append([]string{
		c.lockRows(),
		fmt.Sprintf("next_value := (SELECT pg_catalog.%s(%s)::pg_catalog.numeric + %d FROM %s);",
			furthest, c.drawnColumn(), c.increment, c.table.GetFQEscapedName()),
	}, change...)...)
}

// statedNextValue goes on from the number that a person writes, and fails when a row has reached it.
func (c nextValueChange) statedNextValue(next string) string {
	_, isPast := c.direction()
	var check []string
	if c.column != "" {
		check = []string{
			c.lockRows(),
			fmt.Sprintf("IF EXISTS (SELECT FROM %s WHERE %s %s= next_value) THEN", c.table.GetFQEscapedName(), c.drawnColumn(), isPast),
			fmt.Sprintf("\tRAISE EXCEPTION USING ERRCODE = 'check_violation', MESSAGE = %s || next_value;",
				schema.EscapeLiteral(fmt.Sprintf("rows of %s have reached the next value ", schema.FQEscapedColumnName(c.table, c.column)))),
			"END IF;",
		}
	}
	return doBlock(fmt.Sprintf("DECLARE next_value CONSTANT BIGINT := %s;", next), append(check, c.change()...)...)
}

const (
	reasonStartsToDraw = "the column starts to draw from a sequence that does not know the values of the rows, so a new row could repeat one"
	reasonChangedDraw  = "the sequence changes, so its next value could be one that a row has or one that it cannot give"
)

// nextValueOfIdentity is about a column that exists and gets an identity, or whose identity changes.
func nextValueOfIdentity(table schema.SchemaQualifiedName, old, new schema.Column) changedNextValue {
	stop := changedNextValue{
		name:    "identity of " + columnObject(table, new.Name),
		because: reasonStartsToDraw,
		change: nextValueChange{
			statement: addIdentityDDL(table, new),
			sequence: fmt.Sprintf("pg_catalog.pg_get_serial_sequence(%s, %s)",
				schema.EscapeLiteral(table.GetFQEscapedName()), schema.EscapeLiteral(new.Name)),
			next:       strconv.FormatInt(new.Identity.StartValue, 10),
			start:      strconv.FormatInt(new.Identity.StartValue, 10),
			increment:  new.Identity.Increment,
			table:      table,
			column:     new.Name,
			columnType: old.Type,
		},
	}
	if old.Identity != nil {
		stop.because = reasonChangedDraw
		stop.change.isAltered = true
		stop.change.statement = alterIdentityDDL(table, old, new)
		stop.change.canKeepNextValue = old.Identity.StartValue >= new.Identity.MinValue && old.Identity.StartValue <= new.Identity.MaxValue
	}
	return stop
}

// nextValueOfDefault is about a column that exists and gets a default from another sequence.
func nextValueOfDefault(table schema.SchemaQualifiedName, new schema.Column, targetSequences []schema.Sequence) changedNextValue {
	sequence, isWholeDefault, _ := drawnSequence(new.Default, targetSequences)
	change := nextValueChange{
		statement: setDefaultDDL(table, new),
		sequence:  schema.EscapeLiteral(sequence.GetFQEscapedName()) + "::pg_catalog.regclass",
		next: fmt.Sprintf("(SELECT last_value + CASE WHEN is_called THEN %d ELSE 0 END FROM %s)",
			sequence.Increment, sequence.GetFQEscapedName()),
		start:     strconv.FormatInt(sequence.StartValue, 10),
		increment: sequence.Increment,
	}
	if isWholeDefault {
		// Otherwise the values are computed from what is drawn.
		change.table, change.column, change.columnType = table, new.Name, new.Type
	}
	return changedNextValue{name: "default of " + columnObject(table, new.Name), because: reasonStartsToDraw, change: change}
}

// changesNextValues reports whether the sequence of an identity gives other values. The type and the cache
// do not decide what comes next.
func changesNextValues(old, new schema.ColumnIdentity) bool {
	old.Type, old.CacheSize = new.Type, new.CacheSize
	return old != new
}

func changesNextValuesOfSequence(old, new schema.Sequence) bool {
	return old.Type != new.Type || old.Increment != new.Increment || old.MinValue != new.MinValue ||
		old.MaxValue != new.MaxValue || old.StartValue != new.StartValue || old.Cycle != new.Cycle
}

// nextValueOfSequence is about a sequence that changes and is not the one of an identity.
func nextValueOfSequence(old, new schema.Sequence, oldTablesByName map[string]schema.Table) changedNextValue {
	change := nextValueChange{
		statement:        alterSequenceDDL(new),
		isAltered:        true,
		canKeepNextValue: old.StartValue >= new.MinValue && old.StartValue <= new.MaxValue,
		next:             strconv.FormatInt(new.StartValue, 10),
		start:            strconv.FormatInt(new.StartValue, 10),
		increment:        new.Increment,
	}
	if old.Owner != nil {
		column := buildSchemaObjByNameMap(oldTablesByName[old.Owner.TableName.GetName()].Columns)[old.Owner.ColumnName]
		if drawn, isWholeDefault, _ := drawnSequence(column.Default, []schema.Sequence{old}); isWholeDefault && drawn.GetName() == old.GetName() {
			change.table, change.column, change.columnType = old.Owner.TableName, column.Name, column.Type
		}
	}
	return changedNextValue{name: sequenceObject(new.SchemaQualifiedName), because: reasonChangedDraw, change: change}
}

// doBlock runs the lines in one transaction. A row that row-level security would hide is an error in it, not
// a row that is not there.
func doBlock(declaration string, lines ...string) string {
	lines = append([]string{"PERFORM pg_catalog.set_config('row_security', 'off', true);"}, lines...)
	return "DO $pgmp$\n" + declaration + "\nBEGIN\n\t" + strings.Join(lines, "\n\t") + "\nEND\n$pgmp$"
}

// unescapeIdentifier returns the name that a printed SQL identifier stands for.
func unescapeIdentifier(identifier string) string {
	if strings.HasPrefix(identifier, `"`) {
		return strings.ReplaceAll(identifier[1:len(identifier)-1], `""`, `"`)
	}
	return identifier
}
