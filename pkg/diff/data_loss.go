package diff

import (
	"fmt"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// lossKind is how a transition loses values.
type lossKind string

const (
	// lossOfDroppedObject loses the rows of a table, the values of a column or the next value of a sequence.
	lossOfDroppedObject lossKind = "the plan drops it"
	// lossOfOldType changes values to fit another type.
	lossOfOldType lossKind = "its new type can change its values"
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
	form := fmt.Sprintf("delete data %s discarded", l.object)
	if l.kind == lossOfOldType {
		form = fmt.Sprintf("retype column %s using <expression>", l.object)
	}
	return fmt.Sprintf("%s: %s%s. Declare: %s", l.object, l.kind, l.detail, form)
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
			if changesColumnType(c.old, c.new) && !preservesValues(c.old, c.new) {
				lose(lossOfOldType, d.old.SchemaQualifiedName, c.old.Name, fmt.Sprintf(" (%s to %s)", c.old.Type, c.new.Type))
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

// transitionNeeds is what the declarations are checked against once all of them are read.
type transitionNeeds struct {
	transition   *declaredTransition
	targetTables map[string]schema.Table
	// losses are the ones that no declaration has taken yet.
	losses []dataLoss
}

// takeLoss reports whether the plan loses values of the object in one of the ways, and takes that loss as
// declared.
func (n *transitionNeeds) takeLoss(object lostObject, kinds ...lossKind) bool {
	for i, loss := range n.losses {
		for _, kind := range kinds {
			if loss.object == object && loss.kind == kind {
				n.losses = append(n.losses[:i:i], n.losses[i+1:]...)
				return true
			}
		}
	}
	return false
}

// verifyDeclarations fails when the transition loses values that no declaration names, or when it does not
// need a declaration.
func verifyDeclarations(declarations []declaration, transition *declaredTransition, renamed schema.Schema) error {
	diff, _, err := buildSchemaDiff(renamed, transition.target, nil)
	if err != nil {
		return err
	}
	needs := &transitionNeeds{
		transition:   transition,
		targetTables: buildSchemaObjByNameMap(transition.target.Tables),
		losses:       dataLosses(diff),
	}
	for _, d := range declarations {
		if err := d.verify(needs); err != nil {
			return err
		}
	}
	if len(needs.losses) == 0 {
		return nil
	}
	var undeclared []string
	for _, loss := range needs.losses {
		undeclared = append(undeclared, loss.String())
	}
	return fmt.Errorf("the change loses data that no declaration names:\n- %s\n"+
		"Declare a renamed table or column with \"rename table\" or \"rename column\" instead",
		strings.Join(undeclared, "\n- "))
}
