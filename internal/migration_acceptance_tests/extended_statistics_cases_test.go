package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var droppedStatisticsHazards = []diff.MigrationHazardType{diff.MigrationHazardTypeImpactsDatabasePerformance}

var extendedStatisticsCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats (dependencies, mcv) ON a, b FROM foobar;
            ALTER STATISTICS ab_stats SET STATISTICS 500;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats (dependencies, mcv) ON a, b FROM foobar;
            ALTER STATISTICS ab_stats SET STATISTICS 500;
		`},
		expectEmptyPlan: true,
	},
	{
		name:  "Create a table with statistics in another schema, with an owner, a target and a comment",
		roles: []string{"stats_owner"},
		newSchemaDDL: []string{`
            CREATE SCHEMA stats;
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS stats.ab_stats (ndistinct) ON a, b, (a + b) FROM foobar;
            ALTER STATISTICS stats.ab_stats SET STATISTICS 500;
            ALTER STATISTICS stats.ab_stats OWNER TO stats_owner;
            COMMENT ON STATISTICS stats.ab_stats IS 'a and b go together';
		`},
	},
	{
		name:         "Add statistics to an existing table",
		oldSchemaDDL: []string{`CREATE TABLE foobar(a INT, b INT);`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats (dependencies) ON a, b FROM foobar;
		`},
		expectedPlanDDL: []string{
			`CREATE STATISTICS public.ab_stats (dependencies) ON a, b FROM foobar`,
			`ALTER STATISTICS "public"."ab_stats" OWNER TO "postgres"`,
		},
	},
	{
		name: "Drop statistics",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, b FROM foobar;
		`},
		newSchemaDDL:        []string{`CREATE TABLE foobar(a INT, b INT);`},
		expectedPlanDDL:     []string{`DROP STATISTICS "public"."ab_stats"`},
		expectedHazardTypes: droppedStatisticsHazards,
	},
	{
		name: "Change the kinds of statistics",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats (dependencies) ON a, b FROM foobar;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats (mcv) ON a, b FROM foobar;
		`},
		expectedPlanDDL: []string{
			`DROP STATISTICS "public"."ab_stats"`,
			`CREATE STATISTICS public.ab_stats (mcv) ON a, b FROM foobar`,
			`ALTER STATISTICS "public"."ab_stats" OWNER TO "postgres"`,
		},
		expectedHazardTypes: droppedStatisticsHazards,
	},
	{
		name:  "Change the target, the owner and the comment",
		roles: []string{"stats_owner"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, b FROM foobar;
            ALTER STATISTICS ab_stats SET STATISTICS 500;
            COMMENT ON STATISTICS ab_stats IS 'old';
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, b FROM foobar;
            ALTER STATISTICS ab_stats OWNER TO stats_owner;
		`},
		expectedPlanDDL: []string{
			`ALTER STATISTICS "public"."ab_stats" OWNER TO "stats_owner"`,
			`ALTER STATISTICS "public"."ab_stats" SET STATISTICS -1`,
			`COMMENT ON STATISTICS "public"."ab_stats" IS NULL`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:        "Drop a column the statistics read",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, b FROM foobar;
		`},
		newSchemaDDL: []string{`CREATE TABLE foobar(a INT);`},
		expectedPlanDDL: []string{
			`DROP STATISTICS "public"."ab_stats"`,
			`ALTER TABLE "public"."foobar" DROP COLUMN "b"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name:        "Drop a table with its statistics",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, b FROM foobar;
		`},
		expectedPlanDDL: []string{`DROP TABLE "public"."foobar"`},
	},
	{
		name: "Change the type of a column the statistics read",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, b FROM foobar;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(a BIGINT, b INT);
            CREATE STATISTICS ab_stats ON a, b FROM foobar;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name: "Re-create statistics around a function they call",
		oldSchemaDDL: []string{`
            CREATE FUNCTION doubled(i INT) RETURNS INT LANGUAGE sql IMMUTABLE RETURN i * 2;
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, (doubled(b)) FROM foobar;
            COMMENT ON STATISTICS ab_stats IS 'some comment';
		`},
		newSchemaDDL: []string{`
            CREATE FUNCTION doubled(i INT) RETURNS BIGINT LANGUAGE sql IMMUTABLE RETURN i * 2;
            CREATE TABLE foobar(a INT, b INT);
            CREATE STATISTICS ab_stats ON a, (doubled(b)) FROM foobar;
            COMMENT ON STATISTICS ab_stats IS 'some comment';
		`},
		expectedHazardTypes: droppedStatisticsHazards,
	},
	{
		name: "Re-create statistics with their materialized view",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE MATERIALIZED VIEW foobar_view AS SELECT a, b FROM foobar;
            CREATE STATISTICS ab_stats ON a, b FROM foobar_view;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(a INT, b INT);
            CREATE MATERIALIZED VIEW foobar_view AS SELECT a, b FROM foobar WHERE a > 0;
            CREATE STATISTICS ab_stats ON a, b FROM foobar_view;
		`},
	},
}

func TestExtendedStatistics(t *testing.T) {
	runTestCases(t, extendedStatisticsCases)
}
