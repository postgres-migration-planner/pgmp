package diff

import (
	"fmt"

	"github.com/google/go-cmp/cmp"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// unloggedSequenceMinServerVersion is the first server that has ALTER SEQUENCE ... SET UNLOGGED.
const unloggedSequenceMinServerVersion = 150000

// sequencePersistencePartialGraph sets the persistence of every sequence that does not come to it by
// itself. A sequence that is not an identity column's is created with its persistence. PostgreSQL gives
// an identity column's sequence the persistence of its table, and changes that of every owned sequence
// together with its table's; so the statement runs after the table's.
func sequencePersistencePartialGraph(diff schemaDiff) partialSQLGraph {
	if diff.old.ServerVersionNum < unloggedSequenceMinServerVersion {
		return partialSQLGraph{}
	}
	tablesByName := buildSchemaObjByNameMap(diff.new.Tables)
	tableExists := make(map[string]bool)
	changedTables := make(map[string]bool)
	for _, d := range diff.tableDiffs.alters {
		tableExists[d.new.GetName()] = true
		changedTables[d.new.GetName()] = d.old.IsUnlogged != d.new.IsUnlogged
	}

	var graph partialSQLGraph
	set := func(seq schema.Sequence, statement Statement, owners ...*schema.SequenceOwner) {
		id := buildSchemaObjVertexId("sequence_persistence", seq.GetFQEscapedName(), diffTypeAddAlter)
		graph.vertices = append(graph.vertices, sqlVertex{
			id:         id,
			priority:   sqlPrioritySooner,
			statements: []Statement{statement},
		})
		graph.dependencies = append(graph.dependencies,
			mustRun(id).after(buildSequenceVertexId(seq.SchemaQualifiedName, diffTypeAddAlter)),
			mustRun(id).after(sequenceOwnershipSQLVertexGenerator{}.GetSQLVertexId(seq, diffTypeAddAlter)),
		)
		for _, owner := range owners {
			if owner != nil {
				graph.dependencies = append(graph.dependencies, mustRun(id).after(buildTableVertexId(owner.TableName, diffTypeAddAlter)))
			}
		}
	}

	for _, seq := range diff.sequenceDiffs.adds {
		if seq.IsIdentity && seq.Owner != nil && seq.IsUnlogged != tablesByName[seq.Owner.TableName.GetName()].IsUnlogged {
			statement := sequencePersistenceStatement(seq)
			if seq.IsUnlogged && tableExists[seq.Owner.TableName.GetName()] {
				// Its rows stay after a crash, which sets the sequence back.
				statement = stopFor(unloggedRelation{name: sequenceObject(seq.SchemaQualifiedName), set: statement})
			} else {
				statement = keepsStoredData(statement)
			}
			set(seq, statement, seq.Owner)
		}
	}
	for _, d := range diff.sequenceDiffs.alters {
		changesWith := func(owner *schema.SequenceOwner) bool {
			return owner != nil && changedTables[owner.TableName.GetName()]
		}
		var isReached bool
		switch {
		case !cmp.Equal(d.old.Owner, d.new.Owner):
			// The sequence changes with a table or not, depending on when it moves.
			isReached = d.old.IsUnlogged == d.new.IsUnlogged && !changesWith(d.old.Owner) && !changesWith(d.new.Owner)
		case changesWith(d.new.Owner):
			isReached = d.new.IsUnlogged == tablesByName[d.new.Owner.TableName.GetName()].IsUnlogged
		default:
			isReached = d.old.IsUnlogged == d.new.IsUnlogged
		}
		if !isReached {
			statement := sequencePersistenceStatement(d.new)
			if !d.old.IsUnlogged && d.new.IsUnlogged {
				statement = stopFor(unloggedRelation{name: sequenceObject(d.new.SchemaQualifiedName), set: statement})
			} else {
				statement = keepsStoredData(statement)
			}
			set(d.new, statement, d.old.Owner, d.new.Owner)
		}
	}
	return graph
}

func sequencePersistenceStatement(seq schema.Sequence) Statement {
	persistence := "LOGGED"
	if seq.IsUnlogged {
		persistence = "UNLOGGED"
	}
	return Statement{
		DDL:         fmt.Sprintf("ALTER SEQUENCE %s SET %s", seq.GetFQEscapedName(), persistence),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}
}
