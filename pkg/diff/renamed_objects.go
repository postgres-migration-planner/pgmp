package diff

import (
	"fmt"
	"slices"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// renamedObjects holds the tables, sequences and columns of the current schema under the names that the
// renames so far give them. An object stays the same one through every rename.
type renamedObjects struct {
	relations []*renamedRelation
	target    schema.Schema
	// statements do the renames, in their order. They run before the rest of the plan.
	statements []Statement
}

// renamedRelation is a table or a sequence.
type renamedRelation struct {
	original, current schema.SchemaQualifiedName
	isTable           bool
	columns           []*renamedColumn
}

type renamedColumn struct {
	relation          *renamedRelation
	original, current string
}

func (c *renamedColumn) lostObject() lostObject {
	return lostObject{relation: c.relation.current.GetName(), column: c.current}
}

// columnNamed returns the column that has the name now. Nil means the name is free.
func (r *renamedRelation) columnNamed(name string) *renamedColumn {
	for _, c := range r.columns {
		if c.current == name {
			return c
		}
	}
	return nil
}

func (r *renamedRelation) isRenamed() bool {
	return r.original != r.current
}

func newRenamedObjects(current, target schema.Schema) *renamedObjects {
	renamed := &renamedObjects{target: target}
	for _, t := range current.Tables {
		relation := &renamedRelation{original: t.SchemaQualifiedName, current: t.SchemaQualifiedName, isTable: true}
		for _, c := range t.Columns {
			relation.columns = append(relation.columns, &renamedColumn{relation: relation, original: c.Name, current: c.Name})
		}
		renamed.relations = append(renamed.relations, relation)
	}
	for _, s := range current.Sequences {
		renamed.relations = append(renamed.relations,
			&renamedRelation{original: s.SchemaQualifiedName, current: s.SchemaQualifiedName})
	}
	return renamed
}

// relationNamed returns the table or sequence that has the name now.
func (t *renamedObjects) relationNamed(name schema.SchemaQualifiedName) *renamedRelation {
	for _, r := range t.relations {
		if r.current == name {
			return r
		}
	}
	return nil
}

// renamedObject is what a rename changes the name of.
type renamedObject interface {
	renameStatement(newName string) Statement
	setName(newName string)
}

func (c *renamedColumn) renameStatement(newName string) Statement {
	return renameStatement(alterTablePrefix(c.relation.current)+" RENAME COLUMN "+schema.EscapeIdentifier(c.current), newName)
}

func (c *renamedColumn) setName(newName string) { c.current = newName }

func (r *renamedRelation) renameStatement(newName string) Statement {
	prefix := alterTablePrefix(r.current)
	if !r.isTable {
		prefix = "ALTER SEQUENCE " + r.current.GetFQEscapedName()
	}
	return renameStatement(prefix+" RENAME", newName)
}

func (r *renamedRelation) setName(newName string) {
	r.current.EscapedName = schema.EscapeIdentifier(newName)
}

func renameStatement(prefix, newName string) Statement {
	return Statement{
		DDL:         fmt.Sprintf("%s TO %s", prefix, schema.EscapeIdentifier(newName)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardRenameCannotTrackDependencies},
	}
}

var migrationHazardRenameCannotTrackDependencies = MigrationHazard{
	Type: MigrationHazardTypeHasUntrackableDependencies,
	Message: "A query that names the old name fails from here on. PostgreSQL does not record the ones in the " +
		"bodies of PL/pgSQL functions, of functions with a string body and of applications.",
}

func (t *renamedObjects) rename(object renamedObject, newName string) {
	t.statements = append(t.statements, object.renameStatement(newName))
	object.setName(newName)
}

// followOwners renames the sequences of the renamed columns and tables to the names the target gives the
// sequences of the same columns: PostgreSQL names them after the table and the column.
func (t *renamedObjects) followOwners(current schema.Schema) {
	targetByOwner := make(map[lostObject]schema.Sequence)
	for _, s := range t.target.Sequences {
		if s.Owner != nil {
			targetByOwner[lostObject{relation: s.Owner.TableName.GetName(), column: s.Owner.ColumnName}] = s
		}
	}
	targetNames := buildSchemaObjByNameMap(t.target.Sequences)
	for _, s := range current.Sequences {
		if s.Owner == nil {
			continue
		}
		table := t.relationOriginallyNamed(s.Owner.TableName)
		if table == nil {
			continue // The plan is limited to schemas without the table.
		}
		sequence, owner := t.relationOriginallyNamed(s.SchemaQualifiedName), table.columnOriginallyNamed(s.Owner.ColumnName)
		if owner.original == owner.current && !owner.relation.isRenamed() {
			continue
		}
		target, ok := targetByOwner[owner.lostObject()]
		_, isKept := targetNames[sequence.current.GetName()]
		if !ok || isKept || target.IsIdentity != s.IsIdentity || target.SchemaName != s.SchemaName ||
			t.relationNamed(target.SchemaQualifiedName) != nil {
			continue
		}
		t.rename(sequence, unescapeIdentifier(target.EscapedName))
	}
}

func (t *renamedObjects) relationOriginallyNamed(name schema.SchemaQualifiedName) *renamedRelation {
	i := slices.IndexFunc(t.relations, func(r *renamedRelation) bool { return r.original == name })
	if i < 0 {
		return nil
	}
	return t.relations[i]
}

func (r *renamedRelation) columnOriginallyNamed(name string) *renamedColumn {
	return r.columns[slices.IndexFunc(r.columns, func(c *renamedColumn) bool { return c.original == name })]
}
