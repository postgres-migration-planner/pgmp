package diff

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// A sequence does not know the values of the rows of a column that starts to draw from it. A column that
// exists before the plan therefore gets its identity, or the default that draws from another sequence, in
// one statement with a next value past those of the rows.

// identifierPattern matches an SQL identifier as PostgreSQL prints it.
const identifierPattern = `("(?:[^"]|"")+"|[\pL_][\pL\pN_$]*)`

var (
	nextValueCall = regexp.MustCompile(`nextval\('(?:` + identifierPattern + `\.)?` + identifierPattern + `'::regclass\)`)
	// numberColumnTypes compare as numbers. Any other type that a default from a sequence fits is cast.
	numberColumnTypes = append([]string{"numeric"}, integerTypes...)
)

// drawnSequence returns the sequence whose next value the default is or contains.
func drawnSequence(columnDefault string, sequences []schema.Sequence) (sequence schema.Sequence, isWholeDefault, ok bool) {
	// PostgreSQL doubles the quotes of a name inside the literal.
	columnDefault = strings.ReplaceAll(columnDefault, "''", "'")
	match := nextValueCall.FindStringSubmatch(columnDefault)
	if match == nil {
		return schema.Sequence{}, false, false
	}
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

// startsDrawingNextValue reports whether a column that exists gets an identity, or a default that draws from
// a sequence that the old default does not draw from.
func startsDrawingNextValue(old, new schema.Column, targetSequences []schema.Sequence) bool {
	if old.Identity == nil && new.Identity != nil {
		return true
	}
	sequence, _, draws := drawnSequence(new.Default, targetSequences)
	if !draws {
		return false
	}
	before, _, drewBefore := drawnSequence(old.Default, targetSequences)
	return !drewBefore || before.GetName() != sequence.GetName()
}

// drawnValues is a column and the sequence it starts to draw from.
type drawnValues struct {
	table  schema.SchemaQualifiedName
	column schema.Column
	// sequence is an SQL expression for the sequence, and next one for what it gives next.
	sequence, next string
	increment      int64
}

// withFreeNextValue returns the statement as one that also moves the sequence past the values of the rows.
// The statement locks the table, so no row is added in between.
func (d drawnValues) withFreeNextValue(stmt Statement) Statement {
	furthest, isPast := "max", ">"
	if d.increment < 0 {
		furthest, isPast = "min", "<"
	}
	column := schema.EscapeIdentifier(d.column.Name)
	if !slices.Contains(numberColumnTypes, parseColumnType(d.column.Type).name) {
		column += "::pg_catalog.numeric"
	}
	free := fmt.Sprintf("pg_catalog.%s(%s)::pg_catalog.numeric + %d", furthest, column, d.increment)
	stmt.DDL = doBlock(
		stmt.DDL+";",
		fmt.Sprintf("PERFORM pg_catalog.setval(%s, (%s)::pg_catalog.int8, false) FROM %s HAVING %s %s %s;",
			d.sequence, free, d.table.GetFQEscapedName(), free, isPast, d.next),
	)
	return stmt
}

// doBlock runs the lines in one transaction. A row that row-level security would hide is an error in it, not
// a row that is not there.
func doBlock(lines ...string) string {
	lines = append([]string{"PERFORM pg_catalog.set_config('row_security', 'off', true);"}, lines...)
	return "DO $pgmp$\nBEGIN\n\t" + strings.Join(lines, "\n\t") + "\nEND\n$pgmp$"
}

// unescapeIdentifier returns the name that a printed SQL identifier stands for.
func unescapeIdentifier(identifier string) string {
	if strings.HasPrefix(identifier, `"`) {
		return strings.ReplaceAll(identifier[1:len(identifier)-1], `""`, `"`)
	}
	return identifier
}
