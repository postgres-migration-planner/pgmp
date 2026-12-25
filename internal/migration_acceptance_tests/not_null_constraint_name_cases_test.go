package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

// namedNotNullMinServerVersion is the first server on which a NOT NULL is a constraint with a name.
const namedNotNullMinServerVersion = 180000

// The dump that a case compares shows a name that PostgreSQL would not give by itself.
var notNullConstraintNameCases = []acceptanceTestCase{
	{
		name: "Create two tables whose NOT NULL constraints share a generated name",
		newSchemaDDL: []string{`
            CREATE TABLE t_o (c text PRIMARY KEY);
            CREATE TABLE t (id int PRIMARY KEY, o_c text NOT NULL);
		`},
	},
	{
		name: "Create the same two tables in the other order",
		newSchemaDDL: []string{`
            CREATE TABLE t (id int PRIMARY KEY, o_c text NOT NULL);
            CREATE TABLE t_o (c text PRIMARY KEY);
		`},
	},
	{
		name:         "Create one of them beside the other, which has the name already",
		oldSchemaDDL: []string{`CREATE TABLE t (id int, o_c text NOT NULL);`},
		newSchemaDDL: []string{`
            CREATE TABLE t_o (c text NOT NULL);
            CREATE TABLE t (id int, o_c text NOT NULL);
		`},
	},
	{
		name: "Write only the names that PostgreSQL would not give",
		newSchemaDDL: []string{`
            CREATE TABLE foobar (id int NOT NULL, code int CONSTRAINT "The code" NOT NULL);
		`},
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"foobar\" (\n\t\"id\" integer NOT NULL,\n\t\"code\" integer CONSTRAINT \"The code\" NOT NULL\n)",
			"ALTER TABLE \"public\".\"foobar\" OWNER TO \"postgres\"",
		},
	},
	{
		name:         "Add a column and make one NOT NULL, each with a name of its own",
		oldSchemaDDL: []string{`CREATE TABLE foobar (id int);`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar (id int CONSTRAINT has_id NOT NULL, code int CONSTRAINT has_code NOT NULL DEFAULT 1);
		`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" ADD CONSTRAINT "pgmp_tmpnn_EBESExQVRheYGRobHB0eHw" CHECK("id" IS NOT NULL) NOT VALID`,
			`ALTER TABLE "public"."foobar" VALIDATE CONSTRAINT "pgmp_tmpnn_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."foobar" ADD COLUMN "code" integer DEFAULT 1 CONSTRAINT "has_code" NOT NULL`,
			`ALTER TABLE "public"."foobar" ADD CONSTRAINT "has_id" NOT NULL "id"`,
			`ALTER TABLE "public"."foobar" DROP CONSTRAINT "pgmp_tmpnn_EBESExQVRheYGRobHB0eHw"`,
		},
	},
	{
		name:         "Give a NOT NULL that exists another name",
		oldSchemaDDL: []string{`CREATE TABLE foobar (id int CONSTRAINT has_id NOT NULL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar (id int NOT NULL);`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" RENAME CONSTRAINT "has_id" TO "foobar_id_not_null"`,
		},
	},
	{
		name:         "Rename a column with its NOT NULL",
		keptOptions:  []string{`rename-to "id"`},
		oldSchemaDDL: []string{`CREATE TABLE foobar (old_id int NOT NULL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar (id int NOT NULL);`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" RENAME COLUMN "old_id" TO "id"`,
			`ALTER TABLE "public"."foobar" RENAME CONSTRAINT "foobar_old_id_not_null" TO "foobar_id_not_null"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name:         "Create a column again that might have been renamed, with its NOT NULL",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE foobar (old_id int NOT NULL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar (id int NOT NULL);`},
	},
	{
		name:         "Rename a table with its NOT NULL constraints",
		keptOptions:  []string{`rename-to "public"."foobar"`},
		oldSchemaDDL: []string{`CREATE TABLE old_foobar (id int NOT NULL, code int CONSTRAINT has_code NOT NULL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar (id int NOT NULL, code int CONSTRAINT has_code NOT NULL);`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."old_foobar" RENAME TO "foobar"`,
			`ALTER TABLE "public"."foobar" RENAME CONSTRAINT "old_foobar_id_not_null" TO "foobar_id_not_null"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
}

func TestNotNullConstraintNames(t *testing.T) {
	version := serverVersion(t)
	cases := append([]acceptanceTestCase(nil), notNullConstraintNameCases...)
	if version < namedNotNullMinServerVersion {
		// The names are read and dropped there, so nothing about them is planned.
		for i := range cases {
			cases[i].expectedPlanDDL = nil
			if cases[i].name == "Give a NOT NULL that exists another name" {
				cases[i].expectEmptyPlan = true
			}
		}
	}
	runTestCases(t, cases)
}
