package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

// addedExclusionHazards are the hazards of adding an EXCLUDE constraint to a table the plan keeps.
var addedExclusionHazards = []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock}

// droppedExclusionHazards are the hazards of dropping one, or of replacing one with another.
var droppedExclusionHazards = []diff.MigrationHazardType{
	diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
	diff.MigrationHazardTypeIndexDropped,
}

var exclusionConstraintCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            CREATE TABLE booking(room INT, during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (room WITH =, during WITH &&));
		`},
		newSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            CREATE TABLE booking(room INT, during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (room WITH =, during WITH &&));
		`},
		expectEmptyPlan: true,
	},
	{
		name:         "Create a table with a deferrable partial constraint that carries a comment",
		oldSchemaDDL: []string{`CREATE EXTENSION btree_gist;`},
		newSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            CREATE TABLE booking(
                room INT, starts INT, ends INT, is_cancelled BOOLEAN,
                CONSTRAINT no_overlap EXCLUDE USING gist (room WITH =, int4range(starts, ends) WITH &&)
                    WITH (fillfactor = 70) WHERE (NOT is_cancelled) DEFERRABLE INITIALLY DEFERRED
            );
            COMMENT ON CONSTRAINT no_overlap ON booking IS 'one booking at a time';
		`},
	},
	{
		name:         "Add a constraint to an existing table",
		oldSchemaDDL: []string{`CREATE TABLE booking(during TSRANGE);`},
		newSchemaDDL: []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."booking" ADD CONSTRAINT "no_overlap" EXCLUDE USING gist (during WITH &&)`,
		},
		expectedHazardTypes: addedExclusionHazards,
	},
	{
		name:                "Drop a constraint",
		oldSchemaDDL:        []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));`},
		newSchemaDDL:        []string{`CREATE TABLE booking(during TSRANGE);`},
		expectedPlanDDL:     []string{`ALTER TABLE "public"."booking" DROP CONSTRAINT "no_overlap"`},
		expectedHazardTypes: droppedExclusionHazards,
	},
	{
		name:         "Change an operator: the old constraint holds until the new one does",
		oldSchemaDDL: []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));`},
		newSchemaDDL: []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH -|-));`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."no_overlap" RENAME TO "pgmp_tmpidx_no_overlap_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."booking" ADD CONSTRAINT "no_overlap" EXCLUDE USING gist (during WITH -|-)`,
			`ALTER TABLE "public"."booking" DROP CONSTRAINT "pgmp_tmpidx_no_overlap_EBESExQVRheYGRobHB0eHw"`,
		},
		expectedHazardTypes: droppedExclusionHazards,
	},
	{
		name:                "Make a constraint deferrable",
		oldSchemaDDL:        []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));`},
		newSchemaDDL:        []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&) DEFERRABLE);`},
		expectedHazardTypes: droppedExclusionHazards,
	},
	{
		name:         "Change only the comment",
		oldSchemaDDL: []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));`},
		newSchemaDDL: []string{`
            CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));
            COMMENT ON CONSTRAINT no_overlap ON booking IS 'one booking at a time';
		`},
		expectedPlanDDL: []string{`COMMENT ON CONSTRAINT "no_overlap" ON "public"."booking" IS 'one booking at a time'`},
	},
	{
		name:                "Replace an ordinary index of the same name with the constraint",
		oldSchemaDDL:        []string{`CREATE TABLE booking(during TSRANGE); CREATE INDEX no_overlap ON booking USING gist (during);`},
		newSchemaDDL:        []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));`},
		expectedHazardTypes: droppedExclusionHazards,
	},
	{
		name:         "Replace the constraint with an ordinary index of the same name",
		oldSchemaDDL: []string{`CREATE TABLE booking(during TSRANGE, CONSTRAINT no_overlap EXCLUDE USING gist (during WITH &&));`},
		newSchemaDDL: []string{`CREATE TABLE booking(during TSRANGE); CREATE INDEX no_overlap ON booking USING gist (during);`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name:        "Drop a column that only an expression of the constraint reads",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE booking(id INT, starts INT, ends INT, CONSTRAINT no_overlap EXCLUDE USING gist (int4range(starts, ends) WITH &&));
		`},
		newSchemaDDL: []string{`CREATE TABLE booking(id INT, starts INT);`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."booking" DROP CONSTRAINT "no_overlap"`,
			`ALTER TABLE "public"."booking" DROP COLUMN "ends"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:         "Change the type of a compared column together with the constraint",
		keptOptions:  []string{`change-type: "area"::circle`},
		oldSchemaDDL: []string{`CREATE TABLE booking(area BOX, CONSTRAINT no_overlap EXCLUDE USING gist (area WITH ~=));`},
		newSchemaDDL: []string{`CREATE TABLE booking(area CIRCLE, CONSTRAINT no_overlap EXCLUDE USING gist (area WITH &&));`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."no_overlap" RENAME TO "pgmp_tmpidx_no_overlap_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."booking" DROP CONSTRAINT "pgmp_tmpidx_no_overlap_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."booking" ALTER COLUMN "area" SET DATA TYPE circle using "area"::circle`,
			`ANALYZE "public"."booking" ("area")`,
			`ALTER TABLE "public"."booking" ADD CONSTRAINT "no_overlap" EXCLUDE USING gist (area WITH &&)`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeCorrectness,
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:         "Add a constraint that calls a new function",
		oldSchemaDDL: []string{`CREATE TABLE booking(starts INT);`},
		newSchemaDDL: []string{`
            CREATE FUNCTION a_day_from(INT) RETURNS INT4RANGE LANGUAGE sql IMMUTABLE AS 'SELECT int4range($1, $1 + 24)';
            CREATE TABLE booking(starts INT, CONSTRAINT no_overlap EXCLUDE USING gist (a_day_from(starts) WITH &&));
		`},
		expectedHazardTypes: addedExclusionHazards,
	},
}

func TestExclusionConstraints(t *testing.T) {
	runTestCases(t, exclusionConstraintCases)
}
