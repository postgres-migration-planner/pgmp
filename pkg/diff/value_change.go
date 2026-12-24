package diff

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// valueChange is what a plan does to the values a column holds in the rows that exist.
type valueChange int

const (
	// valueChangeNone keeps every value as it is.
	valueChangeNone valueChange = iota
	// valueChangeKeepsDistinct writes other values, and different ones stay different.
	valueChangeKeepsDistinct
	// valueChangeUnknown is a cast the planner knows nothing about.
	valueChangeUnknown
	// valueChangeReplaces writes values that can be equal where the old ones were different.
	valueChangeReplaces
	// valueChangeRecreates drops the column with everything that reads it, and adds it again.
	valueChangeRecreates
)

// columnValueChanges returns the columns that get another type, collation or generation expression, by
// name, with what that does to their values.
func columnValueChanges(diff tableDiff) map[string]valueChange {
	changes := make(map[string]valueChange)
	for _, d := range diff.columnsDiff.alters {
		switch {
		case isRecreated(d.old, d.new):
			changes[d.new.Name] = valueChangeRecreates
		case changesGenerationExpression(d.old, d.new):
			changes[d.new.Name] = valueChangeReplaces
		case changesColumnType(d.old, d.new):
			changes[d.new.Name] = max(typeValueChange(d.old, d.new), collationValueChange(d.old, d.new))
		}
	}
	return changes
}

// collationValueChange is about which values are equal. The collations PostgreSQL ships are
// deterministic: only the same bytes are equal. One of the user's own can be anything.
func collationValueChange(old, new schema.Column) valueChange {
	switch {
	case new.Collation.IsEmpty() || old.Collation == new.Collation:
		return valueChangeNone
	case new.Collation.SchemaName == "pg_catalog":
		return valueChangeKeepsDistinct
	default:
		return valueChangeUnknown
	}
}

// valuePreservingTypeChange is a change of type that gives every row an equal value, or fails and changes
// nothing.
type valuePreservingTypeChange struct {
	from, to []string
	// allows compares the limits of the two types. Nil allows any.
	allows func(from, to []int) bool
}

var (
	textTypes    = []string{"text", "character varying"}
	integerTypes = []string{"smallint", "integer", "bigint"}
)

// valuePreservingTypeChanges is the closed table of the type changes that cannot lose anything. Every
// other one counts as a loss.
var valuePreservingTypeChanges = []valuePreservingTypeChange{
	{from: textTypes, to: textTypes, allows: limitsDoNotShrink},
	{from: []string{"character"}, to: []string{"character"}, allows: limitsDoNotShrink},
	{from: []string{"smallint"}, to: []string{"integer", "bigint"}},
	{from: []string{"integer"}, to: []string{"bigint"}},
	{from: integerTypes, to: []string{"numeric"}, allows: func(_, to []int) bool { return len(to) == 0 || to[1] >= 0 }},
	{from: []string{"numeric"}, to: []string{"numeric"}, allows: limitsDoNotShrink},
	{from: []string{"timestamp without time zone"}, to: []string{"timestamp without time zone"}, allows: limitsDoNotShrink},
	{from: []string{"timestamp with time zone"}, to: []string{"timestamp with time zone"}, allows: limitsDoNotShrink},
	{from: []string{"time without time zone"}, to: []string{"time without time zone"}, allows: limitsDoNotShrink},
	{from: []string{"time with time zone"}, to: []string{"time with time zone"}, allows: limitsDoNotShrink},
	{from: []string{"interval"}, to: []string{"interval"}, allows: limitsDoNotShrink},
}

// limitsDoNotShrink compares, for example, the precision and the scale of two numeric types. A type without
// limits has the largest.
func limitsDoNotShrink(from, to []int) bool {
	if len(to) == 0 {
		return true
	}
	if len(from) != len(to) {
		return false
	}
	for i := range from {
		if to[i] < from[i] {
			return false
		}
	}
	return true
}

// preservesValues reports whether a change of the type or the collation of a column is one that every value
// comes out of as it was.
func preservesValues(old, new schema.Column) bool {
	if strings.EqualFold(old.Type, new.Type) {
		return true
	}
	if old.HasUserDefinedType || new.HasUserDefinedType {
		return false
	}
	from, to := parseColumnType(old.Type), parseColumnType(new.Type)
	return slices.ContainsFunc(valuePreservingTypeChanges, func(change valuePreservingTypeChange) bool {
		return slices.Contains(change.from, from.name) && slices.Contains(change.to, to.name) &&
			(change.allows == nil || change.allows(from.limits, to.limits))
	})
}

// typeValueChange knows the casts between PostgreSQL's own types that keep different values different.
// Every other cast between them counts as one that does not: most of them round, cut or normalise.
func typeValueChange(old, new schema.Column) valueChange {
	from, to := parseColumnType(old.Type), parseColumnType(new.Type)
	isInteger := func(t columnType) bool { return slices.Contains([]string{"smallint", "integer", "bigint"}, t.name) }
	isUnlimitedText := func(t columnType) bool {
		return t.name == "text" || (t.name == "character varying" && len(t.limits) == 0)
	}
	switch {
	case strings.EqualFold(old.Type, new.Type):
		return valueChangeNone
	case old.HasUserDefinedType || new.HasUserDefinedType:
		return valueChangeUnknown
	case from.name == to.name && from.name != "numeric" && limitsDoNotShrink(from.limits, to.limits),
		from.name == "numeric" && to.name == "numeric" && len(to.limits) == 0:
		return valueChangeNone
	case isUnlimitedText(from) && isUnlimitedText(to), from.name == "character varying" && isUnlimitedText(to):
		return valueChangeNone
	case isInteger(from) && isInteger(to):
		// A narrower type refuses what does not fit.
		return valueChangeKeepsDistinct
	case isInteger(from) && to.name == "numeric" && (len(to.limits) == 0 || to.limits[1] >= 0):
		return valueChangeKeepsDistinct
	case from.name == "numeric" && to.name == "numeric" && len(from.limits) == 2 && to.limits[1] >= from.limits[1]:
		return valueChangeKeepsDistinct
	case isUnlimitedText(to) && from.name != "real" && from.name != "double precision":
		// The text of a value is what it is read back from. How many digits a float prints is a setting.
		return valueChangeKeepsDistinct
	default:
		return valueChangeReplaces
	}
}

// columnType is a type as format_type prints it, e.g. numeric(10,2) or timestamp(3) without time zone.
type columnType struct {
	name   string
	limits []int
}

var columnTypeLimits = regexp.MustCompile(`\((-?\d+)(?:,(-?\d+))?\)`)

func parseColumnType(formatted string) columnType {
	formatted = strings.ToLower(formatted)
	t := columnType{name: columnTypeLimits.ReplaceAllString(formatted, "")}
	if match := columnTypeLimits.FindStringSubmatch(formatted); match != nil {
		for _, limit := range match[1:] {
			if n, err := strconv.Atoi(limit); err == nil {
				t.limits = append(t.limits, n)
			}
		}
	}
	return t
}

// indexRisk is whether an old index can stop the statement that changes the values of a column it reads.
// PostgreSQL rebuilds the index in that statement.
type indexRisk int

const (
	// indexRiskNone: the index stays until its replacement is built.
	indexRiskNone indexRisk = iota
	// indexRiskUnproven: the planner cannot tell. The index stays and the statement carries a hazard. If the
	// index refuses the new values, the statement changes nothing and the table still has the index. Without
	// the index, duplicates would be stored and nothing would say so.
	indexRiskUnproven
	// indexRiskBreaks: the index goes before the change.
	indexRiskBreaks
)

// oldIndexRisk returns the highest risk of the columns that an index the plan drops or replaces reads.
func oldIndexRisk(index schema.Index, changes map[string]valueChange) indexRisk {
	risk := indexRiskNone
	for _, column := range index.Columns {
		risk = max(risk, indexColumnRisk(index, column, changes[column.Name]))
	}
	return risk
}

func indexColumnRisk(index schema.Index, column schema.IndexColumn, change valueChange) indexRisk {
	isBareKey := column.Read == schema.IndexColumnReadKey
	switch {
	case change == valueChangeRecreates:
		return indexRiskBreaks
	case change == valueChangeNone, column.Read == schema.IndexColumnReadIncluded:
		return indexRiskNone
	case isBareKey && !index.EnforcesUniqueness():
		return indexRiskNone
	case isBareKey && !index.IsCreatedByItsConstraint() && change == valueChangeKeepsDistinct:
		// Other constraints compare with operators of their own, for which different is not enough.
		return indexRiskNone
	case change == valueChangeReplaces, !index.EnforcesUniqueness():
		// An expression or a predicate can fail on a new value. Dropping an index that enforces nothing
		// only makes queries slower.
		return indexRiskBreaks
	default:
		return indexRiskUnproven
	}
}

// oldIndexGoesFirst reports whether an index the plan drops or replaces is dropped before the statements
// that alter its table.
func oldIndexGoesFirst(index schema.Index, newTable schema.Table, changes map[string]valueChange) bool {
	if index.IsPk() {
		// A column of a primary key cannot become nullable.
		return true
	}
	readsDroppedColumn := slices.ContainsFunc(index.Columns, func(read schema.IndexColumn) bool {
		return !slices.ContainsFunc(newTable.Columns, func(c schema.Column) bool { return c.Name == read.Name })
	})
	// PostgreSQL would drop the index together with the column, and not concurrently.
	return readsDroppedColumn || oldIndexRisk(index, changes) == indexRiskBreaks
}

// unprovenIndexesByColumn returns, for each column the plan changes, the names of the old indexes that
// stay during the change although they might refuse its new values.
func unprovenIndexesByColumn(diff tableDiff, droppedIndexes []schema.Index) map[string][]string {
	changes := columnValueChanges(diff)
	names := make(map[string][]string)
	for _, index := range droppedIndexes {
		if oldIndexGoesFirst(index, diff.new, changes) {
			continue
		}
		for _, column := range index.Columns {
			if indexColumnRisk(index, column, changes[column.Name]) == indexRiskUnproven {
				names[column.Name] = append(names[column.Name], schema.EscapeIdentifier(index.Name))
			}
		}
	}
	return names
}

// isUniquenessReplaced reports whether an old index enforces uniqueness and one that the plan creates does so
// for a column of it. One that is dropped for good leaves no time without what the target asks for.
func isUniquenessReplaced(old schema.Index, added []schema.Index) bool {
	return old.EnforcesUniqueness() && slices.ContainsFunc(added, func(new schema.Index) bool {
		return new.EnforcesUniqueness() && slices.ContainsFunc(new.Columns, func(c schema.IndexColumn) bool {
			return slices.ContainsFunc(old.Columns, func(o schema.IndexColumn) bool { return o.Name == c.Name })
		})
	})
}

func indexesByTableName(indexes []schema.Index) map[string][]schema.Index {
	byName := make(map[string][]schema.Index)
	for _, index := range indexes {
		byName[index.OwningRelName.GetName()] = append(byName[index.OwningRelName.GetName()], index)
	}
	return byName
}

var migrationHazardUniquenessGap = MigrationHazard{
	Type: MigrationHazardTypeCorrectness,
	Message: "Nothing enforces this uniqueness until the replacement is built: duplicate rows are accepted, which " +
		"then stop the build, and ON CONFLICT on these columns fails. If a statement in between fails, the table " +
		"stays without it.",
}

func migrationHazardNewValuesMightBeRefused(indexes []string) MigrationHazard {
	return MigrationHazard{
		Type: MigrationHazardTypeCorrectness,
		Message: fmt.Sprintf("The plan cannot tell whether the new values satisfy %s, which stays until its replacement "+
			"is built. If they do not, this statement fails and changes nothing. Check the rows first.",
			strings.Join(indexes, ", ")),
	}
}
