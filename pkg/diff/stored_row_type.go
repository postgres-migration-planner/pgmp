package diff

import (
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// firstMinorsThatProtectStoredRowTypes are the releases of 2026-11-12, by major version. Since then PostgreSQL
// refuses to change how the rows of a table are read while a function stores an expression of its row type
// (schema.Function.StoredRowTypes): `cannot alter table "t" because function f(t) uses its row type`.
var firstMinorsThatProtectStoredRowTypes = map[int]int{14: 25, 15: 20, 16: 16, 17: 12, 18: 7}

func protectsStoredRowTypes(serverVersionNum int) bool {
	major, minor := serverVersionNum/10000, serverVersionNum%10000
	first, isListed := firstMinorsThatProtectStoredRowTypes[major]
	return major > 18 || (isListed && minor >= first)
}

// storesChangedRowType reports whether the function stores an expression of the row type of a table that the plan
// changes in a way that such a server refuses. The function is then re-created around the change.
func storesChangedRowType(function schema.Function, tableDiffsByName map[string]tableDiff, serverVersionNum int) bool {
	if !protectsStoredRowTypes(serverVersionNum) {
		return false
	}
	for _, table := range function.StoredRowTypes {
		if td, ok := tableDiffsByName[table.GetName()]; ok && changesHowRowsAreRead(td) {
			return true
		}
	}
	return false
}

func changesHowRowsAreRead(td tableDiff) bool {
	for _, c := range td.columnsDiff.adds {
		if addsValueToRows(c) {
			return true
		}
	}
	for _, d := range td.columnsDiff.alters {
		if changesColumnType(d.old, d.new) || changesGenerationExpression(d.old, d.new) ||
			(isRecreated(d.old, d.new) && addsValueToRows(d.new)) {
			return true
		}
	}
	return false
}

// addsValueToRows reports whether the rows that exist can get a value in the column when it is added. A domain can
// have a default of its own.
func addsValueToRows(c schema.Column) bool {
	return c.Default != "" || c.Identity != nil || c.GeneratedColumnType != "" || c.HasUserDefinedType
}
