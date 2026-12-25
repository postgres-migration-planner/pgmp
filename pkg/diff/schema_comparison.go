package diff

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// compareSchemas returns every property in which the two schemas differ, one per line, named by the
// objects that hold it. It is empty when they are the same schema.
func compareSchemas(migrated, target schema.Schema, planOptions *planOptions) string {
	differences := &schemaDifferences{}
	cmp.Equal(migrated.Normalize(), target.Normalize(), append(schemaComparisonOptions(planOptions), notNullNamesOption(migrated, target)), cmp.Reporter(differences))
	return strings.Join(differences.lines, "\n")
}

// notNullNamesOption leaves the names of NOT NULL constraints out when one of the schemas comes from a server that
// has none.
func notNullNamesOption(migrated, target schema.Schema) cmp.Option {
	if haveNamedNotNull(migrated, target) {
		return cmp.Options{}
	}
	return cmpopts.IgnoreFields(schema.Schema{}, "NotNullConstraints")
}

// schemaComparisonOptions names everything two schemas may differ in and still be the same schema.
func schemaComparisonOptions(planOptions *planOptions) cmp.Options {
	options := cmp.Options{
		cmpopts.EquateEmpty(),
		// The session and the server a schema was read from, not the schema: the target may come from others.
		cmpopts.IgnoreFields(schema.Schema{}, "ApplyingRole", "ServerVersionNum"),
		// The printed definition names an output column that the definition it was created from left
		// unnamed, so it changes when an object is created from it. The canonical one does not, and is
		// compared.
		cmpopts.IgnoreFields(schema.Function{}, "FunctionDef"),
		cmpopts.IgnoreFields(schema.View{}, "ViewDefinition"),
		cmpopts.IgnoreFields(schema.MaterializedView{}, "ViewDefinition"),
		// Validation re-creates every index as a valid one (see setSchemaForEmptyDatabase), so the migrated
		// schema has no invalid index to compare.
		cmpopts.IgnoreFields(schema.Index{}, "IsInvalid"),
		// The plan changes none of them, or it is refused (see refuseUnmodelledChanges), and validation
		// re-creates the current schema without them.
		cmpopts.IgnoreFields(schema.Schema{}, "UnmodelledObjects"),
		cmpopts.IgnoreFields(schema.Table{}, "IsNamedByPublication"),
		// It decides whether a plan is refused. Validation skips default privileges, so the migrated schema has
		// none to precede.
		cmpopts.IgnoreFields(schema.Extension{}, "PrecedesDefaultPrivileges"),
		// They follow from the other objects, which are compared, or belong to objects that validation re-creates
		// the current schema without.
		cmpopts.IgnoreFields(schema.CompositeType{}, "TableColumns", "AttributeReaders"),
		// How a column added to existing rows is stored, not what it is.
		cmpopts.IgnoreFields(schema.Column{}, "HasMissingValOptimization"),
		// What an object depends on is read from the catalog in no particular order.
		cmpopts.SortSlices(func(a, b schema.SchemaQualifiedName) bool { return a.GetName() < b.GetName() }),
		cmpopts.SortSlices(func(a, b schema.RelationColumnDependency) bool {
			return a.GetName() < b.GetName() || (a.GetName() == b.GetName() && a.Column < b.Column)
		}),
	}
	if planOptions.ignoreChangesToColOrder {
		options = append(options,
			cmpopts.SortSlices(func(a, b schema.Column) bool { return a.Name < b.Name }),
			// Listed in the table's physical order.
			cmp.FilterPath(func(p cmp.Path) bool { return p.Last().String() == ".GenerationDependsOnColumns" },
				cmpopts.SortSlices(func(a, b string) bool { return a < b })),
		)
	}
	return options
}

// schemaDifferences is a cmp reporter that keeps only what differs. The printed difference of two whole
// schemas is mostly the objects around it, and does not always name the one that differs.
type schemaDifferences struct {
	path  cmp.Path
	lines []string
}

func (d *schemaDifferences) PushStep(step cmp.PathStep) {
	d.path = append(d.path, step)
}

func (d *schemaDifferences) PopStep() {
	d.path = d.path[:len(d.path)-1]
}

func (d *schemaDifferences) Report(result cmp.Result) {
	if result.Equal() {
		return
	}
	migrated, target := d.path.Last().Values()
	d.lines = append(d.lines, fmt.Sprintf("%s: migrated %s, target %s",
		d.describePath(), describeValue(migrated), describeValue(target)))
}

func (d *schemaDifferences) describePath() string {
	var sb strings.Builder
	for _, step := range d.path {
		switch step := step.(type) {
		case cmp.StructField:
			sb.WriteString("." + step.Name())
		case cmp.SliceIndex:
			sb.WriteString("[" + elementName(step) + "]")
		case cmp.MapIndex:
			sb.WriteString(fmt.Sprintf("[%v]", step.Key()))
		}
	}
	return strings.TrimPrefix(sb.String(), ".")
}

// elementName is the name of the schema object at the step, or its position when it has none.
func elementName(step cmp.SliceIndex) string {
	migrated, target := step.Values()
	for _, v := range []reflect.Value{target, migrated} {
		if v.IsValid() {
			if object, ok := v.Interface().(schema.Object); ok {
				return object.GetName()
			}
		}
	}
	return fmt.Sprint(step.Key())
}

func describeValue(v reflect.Value) string {
	if !v.IsValid() {
		return "has none"
	}
	return fmt.Sprintf("%+v", v)
}
