package diff

import (
	"fmt"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// lossKind is how a transition loses values.
type lossKind string

const (
	// lossOfDroppedObject loses the rows of a table, the values of a column or the next value of a sequence.
	lossOfDroppedObject lossKind = "the plan drops it"
	// lossOfOldType changes values to fit another type.
	lossOfOldType lossKind = "its new type can change its values"
	// lossOfNextValue can give a new row the value of a row that exists.
	lossOfNextValue lossKind = "the plan makes it draw from a sequence that does not know the values of the rows"
	// lossAfterCrash is what PostgreSQL does to every unlogged relation when it recovers from a crash.
	lossAfterCrash lossKind = "the plan makes it unlogged, and PostgreSQL empties it after a crash"
)

// lostObject names a table or a sequence, or a column of a table.
type lostObject struct {
	relation string
	column   string
}

func (o lostObject) String() string {
	if o.column == "" {
		return o.relation
	}
	return o.relation + "." + schema.EscapeIdentifier(o.column)
}

// dataLoss is one thing of a transition that can lose values.
type dataLoss struct {
	kind   lossKind
	object lostObject
	// detail is what else an error says about it.
	detail string
}

func (l dataLoss) String() string {
	return fmt.Sprintf("%s: %s%s", l.object, l.kind, l.detail)
}

// dataLosses returns everything in the plan that can lose values. What it does not know to be safe is one.
func dataLosses(diff schemaDiff) []dataLoss {
	var losses []dataLoss
	lose := func(kind lossKind, relation schema.SchemaQualifiedName, column, detail string) {
		losses = append(losses, dataLoss{kind: kind, object: lostObject{relation: relation.GetName(), column: column}, detail: detail})
	}
	droppedOwners := make(map[lostObject]bool)
	for _, t := range diff.tableDiffs.deletes {
		lose(lossOfDroppedObject, t.SchemaQualifiedName, "", "")
		for _, c := range t.Columns {
			droppedOwners[lostObject{relation: t.GetName(), column: c.Name}] = true
		}
	}
	changedPersistence := make(map[string]bool)
	for _, d := range diff.tableDiffs.alters {
		for _, c := range d.columnsDiff.deletes {
			lose(lossOfDroppedObject, d.old.SchemaQualifiedName, c.Name, "")
			droppedOwners[lostObject{relation: d.old.GetName(), column: c.Name}] = true
		}
		for _, c := range d.columnsDiff.alters {
			// The values of a generated column are computed again, and a change of its type is refused.
			isGenerated := c.old.GeneratedColumnType != "" || c.new.GeneratedColumnType != ""
			if !isGenerated && changesColumnType(c.old, c.new) && !preservesValues(c.old, c.new) {
				lose(lossOfOldType, d.old.SchemaQualifiedName, c.old.Name, fmt.Sprintf(" (%s to %s)", c.old.Type, c.new.Type))
			}
			if startsDrawingNextValue(c.old, c.new, diff.new.Sequences) {
				lose(lossOfNextValue, d.old.SchemaQualifiedName, c.old.Name, "")
			}
		}
		changedPersistence[d.old.GetName()] = d.old.IsUnlogged != d.new.IsUnlogged
		if !d.old.IsUnlogged && d.new.IsUnlogged {
			lose(lossAfterCrash, d.old.SchemaQualifiedName, "", "")
		}
	}
	for _, s := range diff.sequenceDiffs.deletes {
		if s.Owner == nil || !droppedOwners[lostObject{relation: s.Owner.TableName.GetName(), column: s.Owner.ColumnName}] {
			lose(lossOfDroppedObject, s.SchemaQualifiedName, "", "")
		}
	}
	for _, d := range diff.sequenceDiffs.alters {
		changesWithItsTable := d.old.Owner != nil && changedPersistence[d.old.Owner.TableName.GetName()]
		if !d.old.IsUnlogged && d.new.IsUnlogged && !changesWithItsTable {
			lose(lossAfterCrash, d.old.SchemaQualifiedName, "", "")
		}
	}
	return losses
}
