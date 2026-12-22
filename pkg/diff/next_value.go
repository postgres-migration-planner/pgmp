package diff

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// A new sequence starts at its START value, whatever the rows of the column it is for hold. A column that
// exists before the plan therefore gets its identity, or the default that draws from a new sequence, in one
// statement with the first value that no row has.

// nextValueDefault matches a column default that is nothing but the next value of a sequence.
var nextValueDefault = regexp.MustCompile(`^nextval\('(?:` + declarationIdentifier + `\.)?` + declarationIdentifier + `'::regclass\)$`)

// addedSequenceOfDefault returns the sequence that the plan creates and the default draws from.
func addedSequenceOfDefault(columnDefault string, addedSequences []schema.Sequence) (schema.Sequence, bool) {
	match := nextValueDefault.FindStringSubmatch(strings.ReplaceAll(columnDefault, "''", "'"))
	if match == nil {
		return schema.Sequence{}, false
	}
	// PostgreSQL leaves out the schema when the search path finds the sequence without it.
	schemaName, name := match[1], match[2]
	i := slices.IndexFunc(addedSequences, func(s schema.Sequence) bool {
		return s.EscapedName == schema.EscapeIdentifier(unescapeIdentifier(name)) &&
			(schemaName == "" || s.SchemaName == unescapeIdentifier(schemaName))
	})
	if i < 0 {
		return schema.Sequence{}, false
	}
	return addedSequences[i], true
}

// withFreeNextValue returns the statement as one that also gives the sequence, which the statement creates
// or starts to draw from, a next value past the values of the column. The statement locks the table, so no
// row is added in between.
func withFreeNextValue(stmt Statement, table schema.SchemaQualifiedName, column, sequence string, start, increment int64) Statement {
	furthest, pick := "max", "GREATEST"
	if increment < 0 {
		furthest, pick = "min", "LEAST"
	}
	stmt.DDL = doBlock(
		stmt.DDL+";",
		fmt.Sprintf("PERFORM pg_catalog.setval(%s, %s(pg_catalog.%s(%s)::NUMERIC + %d, %d)::BIGINT, false) FROM %s;",
			sequence, pick, furthest, schema.EscapeIdentifier(column), increment, start, table.GetFQEscapedName()),
	)
	return stmt
}

// doBlock runs the lines in one transaction. A row that row-level security would hide is an error in it, not
// a row that is not there.
func doBlock(lines ...string) string {
	lines = append([]string{"PERFORM pg_catalog.set_config('row_security', 'off', true);"}, lines...)
	return "DO $pgmp$\nBEGIN\n\t" + strings.Join(lines, "\n\t") + "\nEND\n$pgmp$"
}
