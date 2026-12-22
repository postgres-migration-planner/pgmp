package diff

import (
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// Tables, views and materialized views share one namespace. A relation that becomes another kind
// under its old name is a delete in one of the three lists and an add in another, and no generator
// sees both, so what follows from the pair is decided here.

// plannedRelation is a table, view or materialized view the plan drops or creates.
type plannedRelation struct {
	kind schema.RelationKind
	name schema.SchemaQualifiedName
}

func plannedRelations(tables []schema.Table, views []schema.View, materializedViews []schema.MaterializedView) []plannedRelation {
	var relations []plannedRelation
	for _, t := range tables {
		relations = append(relations, plannedRelation{kind: schema.RelationKindTable, name: t.SchemaQualifiedName})
	}
	for _, v := range views {
		relations = append(relations, plannedRelation{kind: schema.RelationKindView, name: v.SchemaQualifiedName})
	}
	for _, mv := range materializedViews {
		relations = append(relations, plannedRelation{kind: schema.RelationKindMaterializedView, name: mv.SchemaQualifiedName})
	}
	return relations
}

// orderRelationDropsBeforeOtherKindCreates runs the drop of a relation before the create of a
// relation of another kind that takes its name. A relation re-created as the same kind is ordered
// by its own generator.
func orderRelationDropsBeforeOtherKindCreates(diff schemaDiff) []dependency {
	droppedByName := make(map[string]plannedRelation)
	for _, r := range plannedRelations(diff.tableDiffs.deletes, diff.viewDiff.deletes, diff.materializedViewDiffs.deletes) {
		droppedByName[r.name.GetName()] = r
	}
	var deps []dependency
	for _, created := range plannedRelations(diff.tableDiffs.adds, diff.viewDiff.adds, diff.materializedViewDiffs.adds) {
		dropped, ok := droppedByName[created.name.GetName()]
		if !ok || dropped.kind == created.kind {
			continue
		}
		deps = append(deps, mustRun(buildRelationKindVertexId(created.kind, created.name, diffTypeAddAlter)).
			after(buildRelationKindVertexId(dropped.kind, dropped.name, diffTypeDelete)))
	}
	return deps
}

// tablesReplacedByViews returns the names of the dropped tables whose name a view or a materialized
// view of the new schema takes. A function whose SQL-standard body keeps reading that name is
// re-created around the change, like around a re-created view.
func tablesReplacedByViews(deletedTables []schema.Table, new schema.Schema) map[string]bool {
	viewNames := make(map[string]bool)
	for _, r := range plannedRelations(nil, new.Views, new.MaterializedViews) {
		viewNames[r.name.GetName()] = true
	}
	replaced := make(map[string]bool)
	for _, t := range deletedTables {
		if viewNames[t.GetName()] {
			replaced[t.GetName()] = true
		}
	}
	return replaced
}
