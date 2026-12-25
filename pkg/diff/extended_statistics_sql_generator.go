package diff

import (
	"fmt"

	"github.com/google/go-cmp/cmp"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

var migrationHazardExtendedStatisticsDropped = MigrationHazard{
	Type: MigrationHazardTypeImpactsDatabasePerformance,
	Message: "Dropping these statistics means PostgreSQL estimates the queries that relied on them without them, " +
		"which might make them slower. Statistics that are created again are empty until the next ANALYZE of the table.",
}

type extendedStatisticsSQLVertexGenerator struct {
	// droppedRelationsByName holds every relation the plan drops, re-created ones included: it drops
	// its statistics with it.
	droppedRelationsByName map[string]bool
}

func newExtendedStatisticsSQLVertexGenerator(droppedRelationsByName map[string]bool) sqlVertexGenerator[schema.ExtendedStatistics, extendedStatisticsDiff] {
	return legacyToNewSqlVertexGenerator[schema.ExtendedStatistics, extendedStatisticsDiff](&extendedStatisticsSQLVertexGenerator{
		droppedRelationsByName: droppedRelationsByName,
	})
}

func (e *extendedStatisticsSQLVertexGenerator) Add(stats schema.ExtendedStatistics) ([]Statement, error) {
	stmts := []Statement{keepsStoredData(Statement{
		DDL:         stats.Def,
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}
	stmts = append(stmts, ownerDDLForAdd(ownershipTarget("STATISTICS", stats.SchemaQualifiedName), stats.Owner)...)
	if stats.Target != schema.ExtendedStatisticsDefaultTarget {
		stmts = append(stmts, extendedStatisticsTargetStatement(stats))
	}
	return append(stmts, commentDDLForAdd(commentTargetExtendedStatistics(stats.SchemaQualifiedName), stats.Description)...), nil
}

func (e *extendedStatisticsSQLVertexGenerator) Delete(stats schema.ExtendedStatistics) ([]Statement, error) {
	if e.droppedRelationsByName[stats.OwningRelName.GetName()] {
		return nil, nil
	}
	return []Statement{keepsStoredData(Statement{
		DDL:         fmt.Sprintf("DROP STATISTICS %s", stats.GetFQEscapedName()),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardExtendedStatisticsDropped},
	})}, nil
}

func (e *extendedStatisticsSQLVertexGenerator) Alter(diff extendedStatisticsDiff) ([]Statement, error) {
	stmts := ownerDDLForAlter(ownershipTarget("STATISTICS", diff.new.SchemaQualifiedName), diff.old.Owner, diff.new.Owner)
	if diff.old.Target != diff.new.Target {
		stmts = append(stmts, extendedStatisticsTargetStatement(diff.new))
	}
	stmts = append(stmts, commentDDLForAlter(commentTargetExtendedStatistics(diff.new.SchemaQualifiedName), diff.old.Description, diff.new.Description)...)

	oldCopy := diff.old
	oldCopy.Owner = diff.new.Owner
	oldCopy.Target = diff.new.Target
	oldCopy.Description = diff.new.Description
	if d := cmp.Diff(oldCopy, diff.new); d != "" {
		return nil, fmt.Errorf("altering extended statistics to resolve the following diff %s: %w", d, ErrNotImplemented)
	}
	return stmts, nil
}

func extendedStatisticsTargetStatement(stats schema.ExtendedStatistics) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("ALTER STATISTICS %s SET STATISTICS %d", stats.GetFQEscapedName(), stats.Target),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
}

func (e *extendedStatisticsSQLVertexGenerator) GetSQLVertexId(stats schema.ExtendedStatistics, diffType diffType) sqlVertexId {
	return buildExtendedStatisticsVertexId(stats.SchemaQualifiedName, diffType)
}

func buildExtendedStatisticsVertexId(name schema.SchemaQualifiedName, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("extended_statistics", name.GetFQEscapedName(), diffType)
}

func (e *extendedStatisticsSQLVertexGenerator) owningRelationVertexId(stats schema.ExtendedStatistics, diffType diffType) sqlVertexId {
	return buildRelationKindVertexId(schema.RelationKind(stats.OwningRelKind), stats.OwningRelName, diffType)
}

func (e *extendedStatisticsSQLVertexGenerator) GetAddAlterDependencies(stats, _ schema.ExtendedStatistics) ([]dependency, error) {
	id := e.GetSQLVertexId(stats, diffTypeAddAlter)
	deps := []dependency{
		mustRun(id).after(e.GetSQLVertexId(stats, diffTypeDelete)),
		mustRun(id).after(e.owningRelationVertexId(stats, diffTypeAddAlter)),
	}
	for _, f := range stats.DependsOnFunctions {
		deps = append(deps, mustRun(id).after(buildFunctionVertexId(f, diffTypeAddAlter)))
	}
	return deps, nil
}

func (e *extendedStatisticsSQLVertexGenerator) GetDeleteDependencies(stats schema.ExtendedStatistics) ([]dependency, error) {
	id := e.GetSQLVertexId(stats, diffTypeDelete)
	if e.droppedRelationsByName[stats.OwningRelName.GetName()] {
		return []dependency{mustRun(id).after(e.owningRelationVertexId(stats, diffTypeDelete))}, nil
	}
	// PostgreSQL drops the statistics itself with a column they read, and refuses to drop a function
	// they call.
	deps := []dependency{mustRun(id).before(e.owningRelationVertexId(stats, diffTypeAddAlter))}
	for _, f := range stats.DependsOnFunctions {
		deps = append(deps, mustRun(id).before(buildFunctionVertexId(f, diffTypeDelete)))
	}
	return deps, nil
}

// commentTargetExtendedStatistics formats `STATISTICS <fq>`.
func commentTargetExtendedStatistics(name schema.SchemaQualifiedName) string {
	return fmt.Sprintf("STATISTICS %s", name.GetFQEscapedName())
}
