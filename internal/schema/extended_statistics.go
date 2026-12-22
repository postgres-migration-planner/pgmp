package schema

import (
	"context"
	"fmt"
)

// ExtendedStatisticsDefaultTarget is the statistics target of an object that declares none.
const ExtendedStatisticsDefaultTarget = -1

// ExtendedStatistics is an extended statistics object (`CREATE STATISTICS`). It has a schema of its
// own, which can differ from its relation's.
type ExtendedStatistics struct {
	SchemaQualifiedName
	// Owner is the role that owns the statistics object.
	Owner string
	// OwningRelName is the table or materialized view the statistics are collected on. Dropping it
	// drops them.
	OwningRelName SchemaQualifiedName
	OwningRelKind RelKind
	// Def is the output of pg_get_statisticsobjdef, with every nested OR and AND kept nested
	// (keepNestedChains). It is a `CREATE STATISTICS` statement.
	Def string
	// Target is the object's statistics target (`ALTER STATISTICS ... SET STATISTICS`).
	Target int
	// Description is the comment attached to the object (pg_description). Empty means no comment.
	Description string
	// DependsOnFunctions is the list of functions the object's expressions call. PostgreSQL refuses
	// to drop such a function while the object exists.
	DependsOnFunctions []SchemaQualifiedName
}

func (s *schemaFetcher) fetchExtendedStatistics(ctx context.Context) ([]ExtendedStatistics, error) {
	rows, err := s.q.GetExtendedStatistics(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetExtendedStatistics: %w", err)
	}

	var statistics []ExtendedStatistics
	for _, row := range rows {
		dependsOnFunctions, err := s.fetchDependsOnFunctions(ctx, "pg_statistic_ext", row.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnFunctions(%s): %w", row.Oid, err)
		}
		statistics = append(statistics, ExtendedStatistics{
			SchemaQualifiedName: buildNameFromUnescaped(row.StatisticsName, row.StatisticsSchemaName),
			Owner:               row.Owner,
			OwningRelName:       buildNameFromUnescaped(row.OwningRelationName, row.OwningRelationSchemaName),
			OwningRelKind:       RelKind(row.OwningRelationKind),
			Def:                 keepNestedChains(row.DefStmt),
			Target:              int(row.StatisticsTarget),
			Description:         row.Description,
			DependsOnFunctions:  dependsOnFunctions,
		})
	}

	return filterSliceByName(
		statistics,
		func(stats ExtendedStatistics) SchemaQualifiedName {
			return stats.SchemaQualifiedName
		},
		s.nameFilter,
	), nil
}
