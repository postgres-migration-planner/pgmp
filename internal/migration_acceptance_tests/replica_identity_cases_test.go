package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var replicaIdentityCases = []acceptanceTestCase{
	{
		name: "Create a table with an index as its replica identity",
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL);
            CREATE UNIQUE INDEX "Foobar_idx" ON foobar (id);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX "Foobar_idx";
		`},
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"foobar\" (\n\t\"id\" integer NOT NULL\n)",
			`ALTER TABLE "public"."foobar" OWNER TO "postgres"`,
			`CREATE UNIQUE INDEX CONCURRENTLY "Foobar_idx" ON public.foobar USING btree (id)`,
			`ALTER TABLE "public"."foobar" REPLICA IDENTITY USING INDEX "Foobar_idx"`,
		},
	},
	{
		name: "Change something else of a table whose replica identity is an index",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_idx;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_idx;
		`},
		expectedPlanDDL: []string{`ALTER TABLE "public"."foobar" ADD COLUMN "bar" integer`},
	},
	{
		name: "Move the replica identity from an index to the default",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_idx;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id);
		`},
		expectedPlanDDL:     []string{`ALTER TABLE "public"."foobar" REPLICA IDENTITY DEFAULT`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeCorrectness},
	},
	{
		name: "Move the replica identity to a new index before the old one is dropped",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT NOT NULL);
            CREATE UNIQUE INDEX id_idx ON foobar (id);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX id_idx;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT NOT NULL);
            CREATE UNIQUE INDEX bar_idx ON foobar (bar);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX bar_idx;
		`},
		expectedPlanDDL: []string{
			`CREATE UNIQUE INDEX CONCURRENTLY bar_idx ON public.foobar USING btree (bar)`,
			`ALTER TABLE "public"."foobar" REPLICA IDENTITY USING INDEX "bar_idx"`,
			`DROP INDEX CONCURRENTLY "public"."id_idx"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeCorrectness,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Give the mark to the index that replaces the marked one",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT NOT NULL);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_idx;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT NOT NULL);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id, bar);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_idx;
		`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."foobar_idx" RENAME TO "pgmp_tmpidx_foobar_idx_EBESExQVRheYGRobHB0eHw"`,
			`CREATE UNIQUE INDEX CONCURRENTLY foobar_idx ON public.foobar USING btree (id, bar)`,
			`ALTER TABLE "public"."foobar" REPLICA IDENTITY USING INDEX "foobar_idx"`,
			`DROP INDEX CONCURRENTLY "public"."pgmp_tmpidx_foobar_idx_EBESExQVRheYGRobHB0eHw"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:        "Replace the marked index together with a column it has",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT NOT NULL);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id, bar);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_idx;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL);
            CREATE UNIQUE INDEX foobar_idx ON foobar (id);
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_idx;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeCorrectness,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Replace a primary key that is the replica identity",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT NOT NULL, PRIMARY KEY (id));
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_pkey;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, bar INT NOT NULL, PRIMARY KEY (bar));
            ALTER TABLE foobar REPLICA IDENTITY USING INDEX foobar_pkey;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
}

func TestReplicaIdentity(t *testing.T) {
	runTestCases(t, replicaIdentityCases)
}
