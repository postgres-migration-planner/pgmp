package diff

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/graph"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// A composite type of which table columns hold values is only changed in place: ALTER TYPE drops attributes and adds
// others at the end without rewriting a table. Any other change of its attributes is refused, and so is re-creating
// the type. A type that no table column holds is re-created with what uses it, unless attributes are only added at
// its end.

// attributeChanges are the changes of a composite type's attributes that ALTER TYPE makes in place.
type attributeChanges struct {
	removed, appended []schema.CompositeTypeAttribute
}

// inPlaceAttributeChanges returns the changes that lead from the old attributes to the new ones in place, and false
// when there are others too. A changed comment is not one: it has a statement of its own.
func inPlaceAttributeChanges(old, new []schema.CompositeTypeAttribute) (attributeChanges, bool) {
	newByName := buildSchemaObjByNameMap(new)
	var changes attributeChanges
	var kept []schema.CompositeTypeAttribute
	for _, attr := range old {
		if _, isKept := newByName[attr.Name]; isKept {
			kept = append(kept, attr)
		} else {
			changes.removed = append(changes.removed, attr)
		}
	}
	changes.appended = new[len(kept):]
	return changes, slices.EqualFunc(kept, new[:len(kept)], isSameAttribute)
}

func isSameAttribute(old, new schema.CompositeTypeAttribute) bool {
	old.Description = new.Description
	return old == new
}

// identifyCompositeTypesToRecreate returns the types that the plan drops and creates again. The error names every
// type that would have to be and cannot, because a table column holds values of it.
func identifyCompositeTypesToRecreate(old, new []schema.CompositeType, recreatedDomains map[string]bool) (map[string]bool, error) {
	oldByName := buildSchemaObjByNameMap(old)
	recreated, refused := make(map[string]bool), make(map[string]bool)
	var refusals []string
	recreate := func(oldType schema.CompositeType, reasons []string) {
		if len(oldType.TableColumns) == 0 {
			recreated[oldType.GetName()] = true
			return
		}
		refused[oldType.GetName()] = true
		refusals = append(refusals, fmt.Sprintf("%s, which %s has: %s",
			oldType.GetFQEscapedName(), tableColumnNames(oldType.TableColumns), strings.Join(reasons, "; ")))
	}

	for _, newType := range new {
		oldType, ok := oldByName[newType.GetName()]
		if !ok {
			continue
		}
		changes, isInPlace := inPlaceAttributeChanges(oldType.Attributes, newType.Attributes)
		if !isInPlace || (len(changes.removed) > 0 && len(oldType.TableColumns) == 0) {
			recreate(oldType, otherAttributeChanges(oldType.Attributes, newType.Attributes))
		}
	}

	for changed := true; changed; {
		changed = false
		for _, newType := range new {
			oldType, ok := oldByName[newType.GetName()]
			if !ok || recreated[newType.GetName()] || refused[newType.GetName()] {
				continue
			}
			var reasons []string
			for _, dep := range slices.Concat(
				recreatedAmong(newType.DependsOnCompositeTypes, recreated),
				recreatedAmong(newType.DependsOnDomains, recreatedDomains),
			) {
				reasons = append(reasons, fmt.Sprintf("an attribute has the type %s, which the plan would re-create", dep.GetFQEscapedName()))
			}
			if len(reasons) > 0 {
				recreate(oldType, reasons)
				changed = true
			}
		}
	}

	if len(refusals) > 0 {
		return nil, fmt.Errorf("changing attributes of composite types used by table columns, other than dropping some and "+
			"adding others at the end:\n- %s\n%w", strings.Join(refusals, "\n- "), ErrNotImplemented)
	}
	return recreated, nil
}

func recreatedAmong(types []schema.SchemaQualifiedName, recreated map[string]bool) []schema.SchemaQualifiedName {
	return slices.DeleteFunc(slices.Clone(types), func(name schema.SchemaQualifiedName) bool { return !recreated[name.GetName()] })
}

// otherAttributeChanges says what changes in a way that ALTER TYPE does not do in place.
func otherAttributeChanges(old, new []schema.CompositeTypeAttribute) []string {
	oldByName, newByName := buildSchemaObjByNameMap(old), buildSchemaObjByNameMap(new)
	var changes, keptBefore, keptAfter, added []string
	for _, attr := range old {
		newAttr, isKept := newByName[attr.Name]
		if !isKept {
			continue
		}
		keptBefore = append(keptBefore, schema.EscapeIdentifier(attr.Name))
		if !isSameAttribute(attr, newAttr) {
			changes = append(changes, fmt.Sprintf("attribute %s becomes %s", buildAttributeDefinition(attr), buildAttributeDefinition(newAttr)))
		}
	}
	for _, attr := range new {
		name := schema.EscapeIdentifier(attr.Name)
		if _, isKept := oldByName[attr.Name]; !isKept {
			added = append(added, name)
			continue
		}
		keptAfter = append(keptAfter, name)
		for _, inserted := range added {
			changes = append(changes, fmt.Sprintf("attribute %s is new before %s", inserted, name))
		}
		added = nil
	}
	if !slices.Equal(keptBefore, keptAfter) {
		changes = append(changes, fmt.Sprintf("the order of the attributes %s becomes %s",
			strings.Join(keptBefore, ", "), strings.Join(keptAfter, ", ")))
	}
	return changes
}

func tableColumnNames(columns []schema.TableColumn) string {
	var names []string
	for _, c := range columns {
		names = append(names, columnObject(c.Table, c.Column))
	}
	return strings.Join(names, ", ")
}

// droppedAttributeReader is an object of the current schema that reads an attribute which the plan drops in place.
type droppedAttributeReader struct {
	schema.AttributeReader
	compositeType schema.SchemaQualifiedName
}

func (r droppedAttributeReader) String() string {
	return fmt.Sprintf("%s, which reads %s", r.Description, attributeObject(r.compositeType, r.Attribute))
}

// objectName is the name that the schema model gives the object.
func (r droppedAttributeReader) objectName() string {
	if r.Kind == schema.AttributeReaderKindTrigger {
		return schema.Trigger{EscapedName: r.Name.EscapedName, OwningTable: r.Table}.GetName()
	}
	return r.Name.GetName()
}

type droppedAttributeReaders []droppedAttributeReader

func readersOfDroppedAttributes(old, new []schema.CompositeType, recreatedTypes map[string]bool) droppedAttributeReaders {
	newByName := buildSchemaObjByNameMap(new)
	var readers droppedAttributeReaders
	for _, oldType := range old {
		newType, isKept := newByName[oldType.GetName()]
		if !isKept || recreatedTypes[oldType.GetName()] {
			continue
		}
		changes, _ := inPlaceAttributeChanges(oldType.Attributes, newType.Attributes)
		removed := buildSchemaObjByNameMap(changes.removed)
		for _, reader := range oldType.AttributeReaders {
			if _, isRemoved := removed[reader.Attribute]; isRemoved {
				readers = append(readers, droppedAttributeReader{AttributeReader: reader, compositeType: oldType.SchemaQualifiedName})
			}
		}
	}
	return readers
}

// include reports whether the object reads an attribute that the plan drops in place. PostgreSQL refuses the drop
// while it does, so the object is dropped before and, if the target has it, created again after.
func (r droppedAttributeReaders) include(kind schema.AttributeReaderKind, objectName string) bool {
	return slices.ContainsFunc(r, func(reader droppedAttributeReader) bool {
		return reader.Kind == kind && reader.objectName() == objectName
	})
}

// attributeDropsAfterReaders orders the drops of attributes after the drops of what reads them. The plan is refused
// when it does not drop a reader in a statement of its own.
func attributeDropsAfterReaders(diff schemaDiff) ([]dependency, error) {
	var deps []dependency
	var refusals []string
	for _, reader := range diff.droppedAttributeReaders {
		drop, ok := reader.dropVertexId(diff)
		if !ok {
			refusals = append(refusals, reader.String())
			continue
		}
		deps = append(deps, mustRun(buildCompositeTypeVertexId(reader.compositeType, diffTypeAddAlter)).after(drop))
	}
	if len(refusals) > 0 {
		return nil, fmt.Errorf("dropping attributes of composite types before these objects stop reading them, which PostgreSQL "+
			"refuses. Change or drop these objects in a change of their own first:\n- %s\n%w",
			strings.Join(refusals, "\n- "), ErrNotImplemented)
	}
	return deps, nil
}

// dropVertexId returns the vertex that drops the object, and false when the plan has none.
func (r droppedAttributeReader) dropVertexId(diff schemaDiff) (sqlVertexId, bool) {
	if hasObjectNamed(diff.tableDiffs.deletes, r.Table.GetName()) {
		return buildTableVertexId(r.Table, diffTypeDelete), true
	}
	name := r.objectName()
	switch r.Kind {
	case schema.AttributeReaderKindFunction:
		return buildFunctionVertexId(r.Name, diffTypeDelete), hasObjectNamed(diff.functionDiffs.deletes, name)
	case schema.AttributeReaderKindView:
		return buildViewVertexId(r.Name, diffTypeDelete), hasObjectNamed(diff.viewDiff.deletes, name)
	case schema.AttributeReaderKindMaterializedView:
		return buildMaterializedViewVertexId(r.Name, diffTypeDelete), hasObjectNamed(diff.materializedViewDiffs.deletes, name)
	case schema.AttributeReaderKindIndex:
		return buildIndexVertexId(r.Name, diffTypeDelete), hasObjectNamed(diff.indexDiffs.deletes, name)
	case schema.AttributeReaderKindTrigger:
		return buildTriggerVertexId(name, diffTypeDelete), hasObjectNamed(diff.triggerDiffs.deletes, name)
	case schema.AttributeReaderKindStatistics:
		return buildExtendedStatisticsVertexId(r.Name, diffTypeDelete), hasObjectNamed(diff.extendedStatisticsDiffs.deletes, name)
	default:
		return nil, false
	}
}

func hasObjectNamed[S schema.Object](objects []S, name string) bool {
	return slices.ContainsFunc(objects, func(object S) bool { return object.GetName() == name })
}

// nameAttributeReadersOnCycle adds to the error of statements that have no order the readers of dropped attributes
// that are among them.
func nameAttributeReadersOnCycle(err error, diff schemaDiff) error {
	var cycleErr *graph.CycleError
	if !errors.As(err, &cycleErr) {
		return err
	}
	var names []string
	for _, reader := range diff.droppedAttributeReaders {
		drop, ok := reader.dropVertexId(diff)
		if ok && slices.Contains(cycleErr.OnCycle, drop.String()) &&
			slices.Contains(cycleErr.OnCycle, buildCompositeTypeVertexId(reader.compositeType, diffTypeAddAlter).String()) {
			names = append(names, reader.String())
		}
	}
	if len(names) == 0 {
		return err
	}
	return fmt.Errorf("no order of the statements drops the attribute after %s. Change or drop it in a change of its own first: %w: %w",
		strings.Join(names, " and after "), ErrNotImplemented, err)
}

func attributeObject(compositeType schema.SchemaQualifiedName, attribute string) string {
	return "attribute " + schema.FQEscapedColumnName(compositeType, attribute)
}

var migrationHazardDroppedAttributeCannotTrackDependencies = MigrationHazard{
	Type: MigrationHazardTypeHasUntrackableDependencies,
	Message: "A query that reads the attribute, or that gives it a value, fails from here on. PostgreSQL does not record " +
		"the ones in the bodies of PL/pgSQL functions, of functions with a string body and of applications.",
}

// droppedAttribute is an attribute of a composite type of which table columns hold values.
type droppedAttribute struct {
	compositeType schema.CompositeType
	attribute     schema.CompositeTypeAttribute
	// appended are the attributes that the type gets. The dropped one could have become any of them.
	appended []schema.CompositeTypeAttribute
}

func (d droppedAttribute) object() string {
	return attributeObject(d.compositeType.SchemaQualifiedName, d.attribute.Name)
}

func (d droppedAttribute) reason() string {
	return "every value of the attribute is lost when it is dropped"
}

func (d droppedAttribute) options() []StopOption {
	comment := fmt.Sprintf("Loses every value of the attribute in %s.", tableColumnNames(d.compositeType.TableColumns))
	if len(d.appended) > 0 {
		var names []string
		for _, attr := range d.appended {
			names = append(names, attributeObject(d.compositeType.SchemaQualifiedName, attr.Name))
		}
		comment += renameWithoutOption(strings.Join(names, " or "), errors.New("only tables and columns have one"))
	}
	return []StopOption{{Name: optionDrop, Comment: comment, Statements: []Statement{{
		DDL: fmt.Sprintf("ALTER TYPE %s DROP ATTRIBUTE %s",
			d.compositeType.GetFQEscapedName(), schema.EscapeIdentifier(d.attribute.Name)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardDroppedAttributeCannotTrackDependencies},
	}}}}
}
