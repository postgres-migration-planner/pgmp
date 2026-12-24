package diff

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/postgres-migration-planner/pgmp/internal/set"
)

// refuseUnmodelledChanges fails the plan when it would have to change something the schema model does
// not hold (schema.UnmodelledObject), or would change it without saying so, and names each of them.
// What stays as it is, and is not lost on the way, is not refused.
func refuseUnmodelledChanges(diff schemaDiff) error {
	planned := newPlannedReferences(diff)
	newByName := buildSchemaObjByNameMap(diff.new.UnmodelledObjects)
	oldByName := buildSchemaObjByNameMap(diff.old.UnmodelledObjects)

	var refusals []string
	refuse := func(object schema.UnmodelledObject, reason string) {
		refusals = append(refusals, fmt.Sprintf("%s: %s", object.Name, reason))
	}
	hasOtherRulesOutsideFilter := !slices.Equal(rulesOutsideFilter(diff.old), rulesOutsideFilter(diff.new))
	for _, extension := range diff.extensionDiffs.adds {
		if hasOtherRulesOutsideFilter {
			refusals = append(refusals, fmt.Sprintf("extension %s: the plan is limited to given schemas and leaves the "+
				"database-wide default privileges as they are. They are not the ones of the target, so the objects of the "+
				"extension could get other privileges. Make these default privileges the same, or create the extension by hand",
				extension.EscapedName))
			continue
		}
		if extension.PrecedesDefaultPrivileges {
			refusals = append(refusals, fmt.Sprintf("extension %s: the target creates it before default privileges "+
				"that would change the privileges of its objects, or changes these by hand. %s",
				extension.EscapedName, declareDefaultPrivilegesFirst))
		}
	}
	for _, old := range diff.old.UnmodelledObjects {
		goesWithItsHolder := old.PartOf != nil && planned.dropped.includes(*old.PartOf)
		if used, ok := planned.droppedUnder(old, goesWithItsHolder); ok {
			refuse(old, fmt.Sprintf("it uses %s, which the plan drops or changes the type of. %s", used, takeOffBothSides))
			continue
		}
		new, isInTarget := newByName[old.Name]
		if planned.setByUpdate(old) && (!isInTarget || planned.setByUpdate(new)) {
			continue
		}
		switch {
		case !isInTarget && !goesWithItsHolder:
			refuse(old, "the current schema has it and the target does not. Remove it by hand, or add it to the target")
		case isInTarget && old.Definition != new.Definition:
			names, err := differingKeys(old.Definition, new.Definition)
			if err != nil {
				return fmt.Errorf("comparing the definitions of %s: %w", old.Name, err)
			}
			refuse(old, fmt.Sprintf("its %s is not the same in the current schema and in the target. Change it by hand on one side",
				strings.Join(names, ", ")))
		case isInTarget && new.PartOf != nil && !new.ComesWithPartOf && planned.created.includes(*new.PartOf):
			refuse(old, fmt.Sprintf("the plan would lose it when it re-creates %s. %s", new.PartOf, takeOffBothSides))
		}
	}
	for _, new := range diff.new.UnmodelledObjects {
		if _, isInCurrent := oldByName[new.Name]; isInCurrent || planned.setByUpdate(new) {
			continue
		}
		if new.PartOf != nil && planned.created.includes(*new.PartOf) {
			if new.ComesWithPartOf {
				continue
			}
			if new.PartOf.Kind == schema.ObjectReferenceKindExtension {
				refuse(new, fmt.Sprintf("the target has it and the plan that creates %s cannot be sure to give it. %s",
					new.PartOf, declareDefaultPrivilegesFirst))
				continue
			}
			refuse(new, fmt.Sprintf("the target has it and the plan creates %s without it. "+
				"Leave it out of the target, apply the plan, then add it by hand and to the target", new.PartOf))
			continue
		}
		refuse(new, "the target has it and the current schema does not. "+
			"Add it by hand, or leave it out of the target until what it needs exists")
	}
	if len(refusals) == 0 {
		return nil
	}
	return fmt.Errorf("the migration changes what no statement is planned for:\n- %s\n%w",
		strings.Join(refusals, "\n- "), ErrNotImplemented)
}

// rulesOutsideFilter returns the database-wide default privileges that a plan limited to given schemas does not
// change, as far as they reach the objects of an extension that the plan creates. No extension creates a large
// object.
func rulesOutsideFilter(s schema.Schema) []schema.DefaultPrivilege {
	var rules []schema.DefaultPrivilege
	for _, rule := range s.DefaultPrivilegesOutsideFilter {
		if rule.TargetRole != s.ApplyingRole || rule.ObjectType == "LARGE OBJECTS" {
			continue
		}
		rule.TargetRole = "" // The two schemas can come from servers with different roles.
		rules = append(rules, rule)
	}
	return rules
}

const takeOffBothSides = "Remove it by hand and leave it out of the target, apply the plan, then add it back to both"

// declareDefaultPrivilegesFirst says what to do about an extension the plan creates whose objects have
// other privileges in the target. PostgreSQL does not record whether the default privileges, the script
// of the extension or a statement after it gave them.
const declareDefaultPrivilegesFirst = "Declare the default privileges before the extension. If they already are, its objects " +
	"have privileges of their own: create the extension and set them by hand, then plan again"

// differingKeys returns the names of what differs between two definitions, which are JSON objects. A
// value is never part of it: it can be a hash of credentials.
func differingKeys(old, new string) ([]string, error) {
	var oldValue, newValue map[string]any
	if err := json.Unmarshal([]byte(old), &oldValue); err != nil {
		return nil, fmt.Errorf("json.Unmarshal: %w", err)
	}
	if err := json.Unmarshal([]byte(new), &newValue); err != nil {
		return nil, fmt.Errorf("json.Unmarshal: %w", err)
	}
	return differingKeysOf(oldValue, newValue), nil
}

func differingKeysOf(old, new map[string]any) []string {
	keys := maps.Clone(old)
	maps.Copy(keys, new)
	var names []string
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if reflect.DeepEqual(old[key], new[key]) {
			continue
		}
		oldObject, isOldObject := old[key].(map[string]any)
		newObject, isNewObject := new[key].(map[string]any)
		if isOldObject && isNewObject {
			names = append(names, differingKeysOf(oldObject, newObject)...)
			continue
		}
		names = append(names, key)
	}
	return names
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
	// updated are the extensions whose version the plan changes, when no default privileges are around:
	// only their scripts then decide the privileges of their objects.
	updated referenceSet
}

// setByUpdate reports whether the object is a privilege that the script of an extension sets and the
// plan runs that script.
func (p plannedReferences) setByUpdate(object schema.UnmodelledObject) bool {
	return object.ComesWithPartOf && p.updated[*object.PartOf]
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
		dropped: make(referenceSet),
		created: make(referenceSet),
		retyped: make(referenceSet),
		updated: make(referenceSet),
	}
	addPlannedReferences(p, diff.tableDiffs, objectReferences[schema.Table](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.viewDiff, objectReferences[schema.View](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.materializedViewDiffs, objectReferences[schema.MaterializedView](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.indexDiffs, objectReferences[schema.Index](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.sequenceDiffs, objectReferences[schema.Sequence](schema.ObjectReferenceKindRelation))
	addPlannedReferences(p, diff.functionDiffs, objectReferences[schema.Function](schema.ObjectReferenceKindFunction))
	addPlannedReferences(p, diff.proceduresDiffs, objectReferences[schema.Procedure](schema.ObjectReferenceKindFunction))
	addPlannedReferences(p, diff.enumDiffs, objectReferences[schema.Enum](schema.ObjectReferenceKindType))
	addPlannedReferences(p, diff.compositeTypeDiffs, objectReferences[schema.CompositeType](schema.ObjectReferenceKindType))
	addPlannedReferences(p, diff.domainDiffs, objectReferences[schema.Domain](schema.ObjectReferenceKindType))
	addPlannedReferences(p, diff.extensionDiffs, objectReferences[schema.Extension](schema.ObjectReferenceKindExtension))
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

	hasDefaultPrivileges := len(diff.old.DefaultPrivileges)+len(diff.old.DefaultPrivilegesOutsideFilter)+
		len(diff.new.DefaultPrivileges)+len(diff.new.DefaultPrivilegesOutsideFilter) > 0
	for _, d := range diff.extensionDiffs.alters {
		if d.old.Version != d.new.Version && !hasDefaultPrivileges {
			p.updated[schema.ObjectReference{Kind: schema.ObjectReferenceKindExtension, Name: d.new.SchemaQualifiedName}] = true
		}
	}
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
		p.addTableParts(d)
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

func (p plannedReferences) addTableParts(d tableDiff) {
	column := func(kind schema.ObjectReferenceKind, name string) schema.ObjectReference {
		return schema.ObjectReference{Kind: kind, Name: d.new.SchemaQualifiedName, EscapedPart: schema.EscapeIdentifier(name)}
	}
	for _, c := range d.columnsDiff.deletes {
		p.dropped[column(schema.ObjectReferenceKindColumn, c.Name)] = true
		p.dropped[column(schema.ObjectReferenceKindColumnStorage, c.Name)] = true
	}
	for _, c := range d.columnsDiff.adds {
		p.created[column(schema.ObjectReferenceKindColumn, c.Name)] = true
		p.created[column(schema.ObjectReferenceKindColumnStorage, c.Name)] = true
	}
	for _, c := range recreatedColumns(d.columnsDiff.alters) {
		p.recreate(column(schema.ObjectReferenceKindColumn, c.Name))
		p.recreate(column(schema.ObjectReferenceKindColumnStorage, c.Name))
	}
	for name := range typeChangedColumnNames(d) {
		p.retyped[column(schema.ObjectReferenceKindColumn, name)] = true
		p.recreate(column(schema.ObjectReferenceKindColumnStorage, name))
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

// objectReferences names an object by its schema-qualified name.
func objectReferences[S interface {
	GetSchemaQualifiedName() schema.SchemaQualifiedName
}](kind schema.ObjectReferenceKind) func(S) []schema.ObjectReference {
	return func(object S) []schema.ObjectReference {
		return []schema.ObjectReference{{Kind: kind, Name: object.GetSchemaQualifiedName()}}
	}
}

func constraintReference(table schema.SchemaQualifiedName, escapedName string) schema.ObjectReference {
	return schema.ObjectReference{Kind: schema.ObjectReferenceKindConstraint, Name: table, EscapedPart: escapedName}
}
