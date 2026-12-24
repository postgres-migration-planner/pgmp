package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

const (
	partitionedTable = `CREATE SCHEMA parents; CREATE TABLE parents.foobar(id INT) PARTITION BY LIST (id);`
	partition        = `CREATE SCHEMA children; CREATE TABLE children.foobar_1 PARTITION OF parents.foobar FOR VALUES IN (1);`
)

var partitionedTableCases = []acceptanceTestCase{
	{
		name:                      "Refuse a partitioned table that the current schema has",
		oldSchemaDDL:              []string{partitionedTable},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `table "parents"."foobar" is partitioned: partitioned tables are not supported`,
	},
	{
		name:                      "Refuse a partitioned table that the target has",
		newSchemaDDL:              []string{partitionedTable},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `table "parents"."foobar" is partitioned: partitioned tables are not supported`,
	},
	{
		name:                      "Refuse a partition that the current schema has",
		oldSchemaDDL:              []string{partitionedTable, partition},
		planOpts:                  []diff.PlanOpt{diff.WithIncludeSchemas("children")},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `table "children"."foobar_1" is partitioned: partitioned tables are not supported`,
	},
	{
		name:                      "Refuse a partition that the target has",
		newSchemaDDL:              []string{partitionedTable, partition},
		planOpts:                  []diff.PlanOpt{diff.WithIncludeSchemas("children")},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `table "children"."foobar_1" is partitioned: partitioned tables are not supported`,
	},
}

func TestPartitionedTableCases(t *testing.T) {
	runTestCases(t, partitionedTableCases)
}
