package diff

import (
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// replicaIdentityIndexPartialGraph sets the replica identity of every table whose target identity is an
// index. It is a vertex of its own because the index is created after the table's statements. The mark is
// on the index, so an index the plan creates again gets it again. The other identities are set by the
// table's own statements.
func replicaIdentityIndexPartialGraph(diff schemaDiff) partialSQLGraph {
	createdIndexesByName := buildSchemaObjByNameMap(diff.indexDiffs.adds)
	addedTablesByName := buildSchemaObjByNameMap(diff.tableDiffs.adds)
	oldTablesByName := buildSchemaObjByNameMap(diff.old.Tables)
	tablesByName := buildSchemaObjByNameMap(diff.new.Tables)

	var graph partialSQLGraph
	for _, index := range diff.new.Indexes {
		table, isOnTable := tablesByName[index.OwningRelName.GetName()]
		if !isOnTable || table.ReplicaIdentity != schema.ReplicaIdentityUsingIndex(index.Name) {
			continue
		}
		_, isNewTable := addedTablesByName[table.GetName()]
		_, isCreated := createdIndexesByName[index.GetName()]
		isChanged := isNewTable || oldTablesByName[table.GetName()].ReplicaIdentity != table.ReplicaIdentity
		if !isChanged && !isCreated {
			continue
		}
		stmts := []Statement{alterReplicaIdentityStatement(table.SchemaQualifiedName, table.ReplicaIdentity)}
		if isNewTable || !isChanged {
			// The table is new, or keeps the identity it has.
			stmts = stripMigrationHazards(stmts...)
		}
		id := buildReplicaIdentityVertexId(table.SchemaQualifiedName)
		graph.vertices = append(graph.vertices, sqlVertex{id: id, priority: sqlPrioritySooner, statements: stmts})
		graph.dependencies = append(graph.dependencies,
			mustRun(id).after(buildTableVertexId(table.SchemaQualifiedName, diffTypeAddAlter)),
			mustRun(id).after(buildIndexVertexId(index.GetSchemaQualifiedName(), diffTypeAddAlter)),
		)
	}
	return graph
}

func buildReplicaIdentityVertexId(table schema.SchemaQualifiedName) sqlVertexId {
	return buildSchemaObjVertexId("replica_identity", table.GetFQEscapedName(), diffTypeAddAlter)
}
