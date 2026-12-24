package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var withoutOverlapsConstraintCases = []acceptanceTestCase{
	{
		name:         "Create a table with a primary key WITHOUT OVERLAPS",
		oldSchemaDDL: []string{`CREATE EXTENSION btree_gist;`},
		newSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            CREATE TABLE booking(room INT, during TSRANGE, CONSTRAINT one_at_a_time PRIMARY KEY (room, during WITHOUT OVERLAPS));
		`},
	},
	{
		name:         "Add a unique constraint WITHOUT OVERLAPS to an existing table",
		oldSchemaDDL: []string{`CREATE EXTENSION btree_gist; CREATE TABLE booking(room INT, during TSRANGE);`},
		newSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            CREATE TABLE booking(room INT, during TSRANGE, CONSTRAINT one_at_a_time UNIQUE (room, during WITHOUT OVERLAPS));
		`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."booking" ADD CONSTRAINT "one_at_a_time" UNIQUE (room, during WITHOUT OVERLAPS)`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
	{
		name: "Replace an ordinary unique constraint of the same name",
		oldSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            CREATE TABLE booking(room INT, during TSRANGE, CONSTRAINT one_at_a_time UNIQUE (room, during));
		`},
		newSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            CREATE TABLE booking(room INT, during TSRANGE, CONSTRAINT one_at_a_time UNIQUE (room, during WITHOUT OVERLAPS));
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
}

func TestWithoutOverlapsConstraints(t *testing.T) {
	if serverVersion(t) < 180000 {
		// PostgreSQL 17 and earlier have no WITHOUT OVERLAPS.
		return
	}
	runTestCases(t, withoutOverlapsConstraintCases)
}
