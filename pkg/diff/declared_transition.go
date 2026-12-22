package diff

import (
	"fmt"
	"io"
	"slices"

	"github.com/postgres-migration-planner/pgmp/internal/pgidentifier"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// declaredTransition holds the tables, sequences and columns of the current schema under the names that the
// declarations read so far give them. An object stays the same one through every rename.
type declaredTransition struct {
	relations []*declaredRelation
	target    schema.Schema
	// steps are what the declarations do, in their order.
	steps      []declaredStep
	randReader io.Reader
}

// declaredRelation is a table or a sequence.
type declaredRelation struct {
	original, current schema.SchemaQualifiedName
	isTable           bool
	isDeleted         bool
	columns           []*declaredColumn
}

type declaredColumn struct {
	relation          *declaredRelation
	original, current string
	isDeleted         bool
	// movedTo is the column that has to hold every value of this deleted one.
	movedTo *declaredColumn
	// typeExpression is what the column's new type is computed with.
	typeExpression string
}

func (c *declaredColumn) lostObject() lostObject {
	return lostObject{relation: c.relation.current.GetName(), column: c.current}
}

// columnNamed returns the column that has the name now, also a deleted one. Nil means the name is free.
func (r *declaredRelation) columnNamed(name string) *declaredColumn {
	for _, c := range r.columns {
		if c.current == name {
			return c
		}
	}
	return nil
}

func (r *declaredRelation) isRenamed() bool {
	return r.original != r.current
}

// declaredStep is a rename that runs before the rest of the plan, or an expression that has to follow the
// renames after it.
type declaredStep struct {
	rename *Statement
	retype *retypeColumn
	table  schema.SchemaQualifiedName
}

func newDeclaredTransition(current, target schema.Schema, randReader io.Reader) *declaredTransition {
	transition := &declaredTransition{target: target, randReader: randReader}
	for _, t := range current.Tables {
		relation := &declaredRelation{original: t.SchemaQualifiedName, current: t.SchemaQualifiedName, isTable: true}
		for _, c := range t.Columns {
			relation.columns = append(relation.columns, &declaredColumn{relation: relation, original: c.Name, current: c.Name})
		}
		transition.relations = append(transition.relations, relation)
	}
	for _, s := range current.Sequences {
		transition.relations = append(transition.relations,
			&declaredRelation{original: s.SchemaQualifiedName, current: s.SchemaQualifiedName})
	}
	return transition
}

// relationNamed returns the table or sequence that has the name now, also a deleted one.
func (t *declaredTransition) relationNamed(name schema.SchemaQualifiedName) *declaredRelation {
	for _, r := range t.relations {
		if r.current == name {
			return r
		}
	}
	return nil
}

func (t *declaredTransition) relation(line declarationLine, name schema.SchemaQualifiedName) (*declaredRelation, error) {
	relation := t.relationNamed(name)
	switch {
	case relation == nil:
		return nil, line.stale("the database has no %s", name.GetFQEscapedName())
	case relation.isDeleted:
		return nil, line.stale("an earlier declaration deletes %s", name.GetFQEscapedName())
	}
	return relation, nil
}

func (t *declaredTransition) table(line declarationLine, name schema.SchemaQualifiedName) (*declaredRelation, error) {
	relation, err := t.relation(line, name)
	if err != nil {
		return nil, err
	}
	if !relation.isTable {
		return nil, line.stale("%s is not a table", name.GetFQEscapedName())
	}
	return relation, nil
}

func (t *declaredTransition) column(line declarationLine, tableName schema.SchemaQualifiedName, name string) (*declaredColumn, error) {
	table, err := t.table(line, tableName)
	if err != nil {
		return nil, err
	}
	column := table.columnNamed(name)
	switch {
	case column == nil:
		return nil, line.stale("the database has no column %s", schema.FQEscapedColumnName(tableName, name))
	case column.isDeleted:
		return nil, line.stale("an earlier declaration deletes %s", schema.FQEscapedColumnName(tableName, name))
	}
	return column, nil
}

// staysUnlogged reports whether the target has a table or a sequence of that name that is unlogged.
func (t *declaredTransition) staysUnlogged(name schema.SchemaQualifiedName) bool {
	return buildSchemaObjByNameMap(t.target.Tables)[name.GetName()].IsUnlogged ||
		buildSchemaObjByNameMap(t.target.Sequences)[name.GetName()].IsUnlogged
}

// declaredObject is what a rename changes the name of.
type declaredObject interface {
	renameStatement(newName string) Statement
	setName(newName string)
}

func (c *declaredColumn) renameStatement(newName string) Statement {
	return renameStatement(alterTablePrefix(c.relation.current)+" RENAME COLUMN "+schema.EscapeIdentifier(c.current), newName)
}

func (c *declaredColumn) setName(newName string) { c.current = newName }

func (r *declaredRelation) renameStatement(newName string) Statement {
	prefix := alterTablePrefix(r.current)
	if !r.isTable {
		prefix = "ALTER SEQUENCE " + r.current.GetFQEscapedName()
	}
	return renameStatement(prefix+" RENAME", newName)
}

func (r *declaredRelation) setName(newName string) {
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

func (t *declaredTransition) rename(object declaredObject, newName string) {
	stmt := object.renameStatement(newName)
	t.steps = append(t.steps, declaredStep{rename: &stmt})
	object.setName(newName)
}

// setAside frees the name of an object that the plan drops, for a later declaration that gives the name to
// another one.
func (t *declaredTransition) setAside(object declaredObject) error {
	name, err := temporaryName(t.randReader)
	if err != nil {
		return err
	}
	t.rename(object, name)
	return nil
}

func temporaryName(randReader io.Reader) (string, error) {
	id, err := pgidentifier.RandomUUID(randReader)
	if err != nil {
		return "", fmt.Errorf("generating a temporary name: %w", err)
	}
	return tmpObjNamePrefix + "_" + id, nil
}

func (t *declaredTransition) retype(column *declaredColumn, declaration *retypeColumn) {
	column.typeExpression = declaration.expression
	t.steps = append(t.steps, declaredStep{retype: declaration, table: column.relation.current})
}

// followOwners renames the sequences of the renamed columns and tables to the names the target gives the
// sequences of the same columns: PostgreSQL names them after the table and the column.
func (t *declaredTransition) followOwners(current schema.Schema) {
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
		if sequence.isDeleted || owner.isDeleted || owner.relation.isDeleted ||
			(owner.original == owner.current && !owner.relation.isRenamed()) {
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

func (t *declaredTransition) relationOriginallyNamed(name schema.SchemaQualifiedName) *declaredRelation {
	i := slices.IndexFunc(t.relations, func(r *declaredRelation) bool { return r.original == name })
	if i < 0 {
		return nil
	}
	return t.relations[i]
}

func (r *declaredRelation) columnOriginallyNamed(name string) *declaredColumn {
	return r.columns[slices.IndexFunc(r.columns, func(c *declaredColumn) bool { return c.original == name })]
}

func (t *declaredTransition) renames() []Statement {
	var statements []Statement
	for _, step := range t.steps {
		if step.rename != nil {
			statements = append(statements, *step.rename)
		}
	}
	return statements
}
