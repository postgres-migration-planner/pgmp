package diff

import (
	"fmt"
	"strings"

	"github.com/dilame/postgres-migration-planner/internal/schema"
	"github.com/dilame/postgres-migration-planner/internal/set"
)

// refuseUnmodelledChanges fails the plan when it would have to change something the schema model does
// not hold (schema.UnmodelledObject), or would change it without saying so, and names each of them.
// What stays as it is does not get in the way of a plan.
func refuseUnmodelledChanges(diff schemaDiff) error {
	planned := newPlannedReferences(diff)
	newByName := buildSchemaObjByNameMap(diff.new.UnmodelledObjects)
	oldByName := buildSchemaObjByNameMap(diff.old.UnmodelledObjects)

	var refusals []string
	refuse := func(object schema.UnmodelledObject, reason string) {
		refusals = append(refusals, fmt.Sprintf("%s: %s", object.Name, reason))
	}
	for _, old := range diff.old.UnmodelledObjects {
		if old.PartOf != nil && planned.followed[*old.PartOf] {
			continue
		}
		goesWithItsHolder := old.PartOf != nil && planned.dropped.includes(*old.PartOf)
		if used, ok := planned.droppedUnder(old, goesWithItsHolder); ok {
			refuse(old, fmt.Sprintf("it uses %s, which the plan drops or changes the type of", used))
			continue
		}
		new, isInTarget := newByName[old.Name]
		switch {
		case !isInTarget && !goesWithItsHolder:
			refuse(old, "the current schema has it and the target does not")
		case isInTarget && old.Definition != new.Definition:
			refuse(old, fmt.Sprintf("it is %s in the current schema and %s in the target", old.Definition, new.Definition))
		case isInTarget && new.PartOf != nil && planned.created.includes(*new.PartOf):
			refuse(old, fmt.Sprintf("the plan would lose it when it re-creates %s", new.PartOf))
		}
	}
	for _, new := range diff.new.UnmodelledObjects {
		if new.PartOf != nil && planned.followed[*new.PartOf] {
			continue
		}
		if _, isInCurrent := oldByName[new.Name]; !isInCurrent {
			refuse(new, "the target has it and the current schema does not")
		}
	}
	if len(refusals) == 0 {
		return nil
	}
	return fmt.Errorf("the migration changes what no statement is planned for. Make these the same on both sides first:\n- %s\n%w",
		strings.Join(refusals, "\n- "), ErrNotImplemented)
}

type referenceSet map[schema.ObjectReference]bool

// includes reports whether the set has the object, or the object that holds it.
func (s referenceSet) includes(reference schema.ObjectReference) bool {
	if s[reference] {
		return true
	}
	if reference.EscapedPart == "" {
		return false
	}
	holder := schema.ObjectReferenceKindRelation
	if reference.Kind == schema.ObjectReferenceKindDomainConstraint {
		holder = schema.ObjectReferenceKindType
	}
	return s[schema.ObjectReference{Kind: holder, Name: reference.Name}]
}

// plannedReferences are the modelled objects a plan touches in a way that reaches the unmodelled ones
// around them. One that is dropped and created again is in both dropped and created.
type plannedReferences struct {
	dropped referenceSet
	created referenceSet
	// retyped are the columns whose type or collation the plan changes.
	retyped referenceSet
	// followed are the properties that a statement of the plan brings to the target by itself.
	followed referenceSet
}

// droppedUnder returns an object that the unmodelled one uses and the plan takes from under it.
// PostgreSQL refuses that, and validation cannot see it: the temporary database lacks the unmodelled
// objects.
func (p plannedReferences) droppedUnder(object schema.UnmodelledObject, goesWithItsHolder bool) (schema.ObjectReference, bool) {
	for _, used := range object.DependsOn {
		if goesWithItsHolder && used.Name == object.PartOf.Name {
			continue
		}
		// PostgreSQL re-creates a constraint itself around a column's new type.
		isConstraint := object.PartOf != nil && object.PartOf.Kind == schema.ObjectReferenceKindConstraint
		if p.dropped.includes(used) || (p.retyped[used] && !isConstraint) {
			return used, true
		}
	}
	return schema.ObjectReference{}, false
}

func newPlannedReferences(diff schemaDiff) plannedReferences {
	p := plannedReferences{
		dropped:  make(referenceSet),
		created:  make(referenceSet),
		retyped:  make(referenceSet),
		followed: make(referenceSet),
	}
	addPlannedReferences(p, diff.tableDiffs, objectReferences[schema.Table](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.viewDiff, objectReferences[schema.View](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.materializedViewDiffs, objectReferences[schema.MaterializedView](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.indexDiffs, objectReferences[schema.Index](
		schema.ObjectReferenceKindRelation, schema.ObjectReferenceKindReplicaIdentityIndex))
	addPlannedReferences(p, diff.sequenceDiffs, objectReferences[schema.Sequence](
		schema.ObjectReferenceKindRelation, schema.ObjectReferenceKindSequencePersistence))
	addPlannedReferences(p, diff.functionDiffs, objectReferences[schema.Function](schema.ObjectReferenceKindFunction))
	addPlannedReferences(p, diff.proceduresDiffs, objectReferences[schema.Procedure](schema.ObjectReferenceKindFunction))
	addPlannedReferences(p, diff.enumDiffs, objectReferences[schema.Enum](schema.ObjectReferenceKindType))
	addPlannedReferences(p, diff.compositeTypeDiffs, objectReferences[schema.CompositeType](schema.ObjectReferenceKindType))
	addPlannedReferences(p, diff.domainDiffs, objectReferences[schema.Domain](schema.ObjectReferenceKindType))
	addPlannedReferences(p, diff.namedSchemaDiffs, func(s schema.NamedSchema) []schema.ObjectReference {
		return []schema.ObjectReference{{
			Kind: schema.ObjectReferenceKindSchema,
			Name: schema.SchemaQualifiedName{EscapedName: schema.EscapeIdentifier(s.Name)},
		}}
	})
	addPlannedReferences(p, diff.foreignKeyConstraintDiffs, func(fk schema.ForeignKeyConstraint) []schema.ObjectReference {
		return []schema.ObjectReference{constraintReference(fk.OwningTable, fk.EscapedName)}
	})
	addPlannedReferences(p, diff.triggerDiffs, func(t schema.Trigger) []schema.ObjectReference {
		return []schema.ObjectReference{constraintReference(t.OwningTable, t.EscapedName)}
	})

	for _, d := range diff.triggerDiffs.alters {
		// A changed constraint trigger is dropped and created again (see triggerSQLVertexGenerator).
		if d.old.GetTriggerDefStmt != d.new.GetTriggerDefStmt && (d.old.IsConstraint || d.new.IsConstraint) {
			p.recreate(constraintReference(d.new.OwningTable, d.new.EscapedName))
		}
	}
	for _, d := range diff.enumDiffs.alters {
		// An enum that loses a label is dropped and created again (see enumSQLGenerator).
		if len(set.Difference(set.NewSet(d.old.Labels...), set.NewSet(d.new.Labels...))) > 0 {
			p.recreate(schema.ObjectReference{Kind: schema.ObjectReferenceKindType, Name: d.new.SchemaQualifiedName})
		}
	}
	for _, d := range diff.domainDiffs.alters {
		p.addDomainConstraints(d)
	}
	for _, d := range diff.tableDiffs.alters {
		p.addTableParts(d, diff.old)
	}
	return p
}

func (p plannedReferences) recreate(reference schema.ObjectReference) {
	p.dropped[reference] = true
	p.created[reference] = true
}

func (p plannedReferences) addDomainConstraints(d domainDiff) {
	add := func(to referenceSet, constraints, others []schema.DomainConstraint) {
		otherDefs := make(map[string]string)
		for _, c := range others {
			otherDefs[c.Name] = c.Def
		}
		for _, c := range constraints {
			if def, ok := otherDefs[c.Name]; !ok || def != c.Def {
				to[schema.ObjectReference{
					Kind:        schema.ObjectReferenceKindDomainConstraint,
					Name:        d.new.SchemaQualifiedName,
					EscapedPart: schema.EscapeIdentifier(c.Name),
				}] = true
			}
		}
	}
	add(p.dropped, d.old.Constraints, d.new.Constraints)
	add(p.created, d.new.Constraints, d.old.Constraints)
}

func (p plannedReferences) addTableParts(d tableDiff, old schema.Schema) {
	column := func(kind schema.ObjectReferenceKind, name string) schema.ObjectReference {
		return schema.ObjectReference{Kind: kind, Name: d.new.SchemaQualifiedName, EscapedPart: schema.EscapeIdentifier(name)}
	}
	for _, c := range d.columnsDiff.deletes {
		p.dropped[column(schema.ObjectReferenceKindColumn, c.Name)] = true
		p.dropped[column(schema.ObjectReferenceKindColumnStorage, c.Name)] = true
	}
	for name := range typeChangedColumnNames(d) {
		p.retyped[column(schema.ObjectReferenceKindColumn, name)] = true
		p.recreate(column(schema.ObjectReferenceKindColumnStorage, name))
	}
	if d.old.IsUnlogged != d.new.IsUnlogged {
		for _, s := range old.Sequences {
			if s.Owner != nil && s.Owner.TableName == d.old.SchemaQualifiedName {
				p.followed[schema.ObjectReference{Kind: schema.ObjectReferenceKindSequencePersistence, Name: s.SchemaQualifiedName}] = true
			}
		}
	}
	if d.old.ReplicaIdentity != d.new.ReplicaIdentity {
		for _, i := range old.Indexes {
			if i.OwningRelName == d.old.SchemaQualifiedName {
				p.dropped[schema.ObjectReference{Kind: schema.ObjectReferenceKindReplicaIdentityIndex, Name: i.GetSchemaQualifiedName()}] = true
			}
		}
	}
}

func addPlannedReferences[S schema.Object, D diff[S]](p plannedReferences, d listDiff[S, D], references func(S) []schema.ObjectReference) {
	for _, object := range d.deletes {
		for _, r := range references(object) {
			p.dropped[r] = true
		}
	}
	for _, object := range d.adds {
		for _, r := range references(object) {
			p.created[r] = true
		}
	}
}

// objectReferences names an object by its schema-qualified name, once for each kind.
func objectReferences[S interface {
	GetSchemaQualifiedName() schema.SchemaQualifiedName
}](kinds ...schema.ObjectReferenceKind) func(S) []schema.ObjectReference {
	return func(object S) []schema.ObjectReference {
		var references []schema.ObjectReference
		for _, kind := range kinds {
			references = append(references, schema.ObjectReference{Kind: kind, Name: object.GetSchemaQualifiedName()})
		}
		return references
	}
}

func constraintReference(table schema.SchemaQualifiedName, escapedName string) schema.ObjectReference {
	return schema.ObjectReference{Kind: schema.ObjectReferenceKindConstraint, Name: table, EscapedPart: escapedName}
}
