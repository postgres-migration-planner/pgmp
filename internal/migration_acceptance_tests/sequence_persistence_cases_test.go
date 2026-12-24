package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var sequencePersistenceCases = []acceptanceTestCase{
	{
		name:         "Create an unlogged sequence",
		newSchemaDDL: []string{`CREATE UNLOGGED SEQUENCE counter;`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:            "Make a sequence unlogged",
		keptOptions:     []string{"set-unlogged"},
		oldSchemaDDL:    []string{`CREATE SEQUENCE counter;`},
		newSchemaDDL:    []string{`CREATE UNLOGGED SEQUENCE counter;`},
		expectedPlanDDL: []string{`ALTER SEQUENCE "public"."counter" SET UNLOGGED`},
	},
	{
		name:            "Make a sequence logged",
		oldSchemaDDL:    []string{`CREATE UNLOGGED SEQUENCE counter;`},
		newSchemaDDL:    []string{`CREATE SEQUENCE counter;`},
		expectedPlanDDL: []string{`ALTER SEQUENCE "public"."counter" SET LOGGED`},
	},
	{
		name:                "Make a table with an identity and a serial column unlogged",
		keptOptions:         []string{"set-unlogged"},
		oldSchemaDDL:        []string{`CREATE TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY, bar SERIAL);`},
		newSchemaDDL:        []string{`CREATE UNLOGGED TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY, bar SERIAL);`},
		expectedPlanDDL:     []string{`ALTER TABLE "public"."foobar" SET UNLOGGED`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
	{
		name:         "Make a table unlogged and keep its sequences logged",
		keptOptions:  []string{"set-unlogged"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY, bar SERIAL);`},
		newSchemaDDL: []string{`
            CREATE UNLOGGED TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY, bar SERIAL);
            ALTER SEQUENCE foobar_id_seq SET LOGGED;
            ALTER SEQUENCE foobar_bar_seq SET LOGGED;
		`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" SET UNLOGGED`,
			`ALTER SEQUENCE "public"."foobar_bar_seq" SET LOGGED`,
			`ALTER SEQUENCE "public"."foobar_id_seq" SET LOGGED`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
	{
		name:         "Make the sequence of an identity column unlogged",
		keptOptions:  []string{"set-unlogged"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY);`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY);
            ALTER SEQUENCE foobar_id_seq SET UNLOGGED;
		`},
		expectedPlanDDL: []string{`ALTER SEQUENCE "public"."foobar_id_seq" SET UNLOGGED`},
	},
	{
		name: "Create an unlogged table with a logged identity and an unlogged serial column",
		newSchemaDDL: []string{`
            CREATE UNLOGGED TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY, bar SERIAL);
            ALTER SEQUENCE foobar_id_seq SET LOGGED;
		`},
	},
	{
		name:        "Move a logged sequence away from a table that becomes unlogged",
		keptOptions: []string{"set-unlogged"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT);
            CREATE TABLE other(id INT);
            CREATE SEQUENCE counter OWNED BY foobar.id;
		`},
		newSchemaDDL: []string{`
            CREATE UNLOGGED TABLE foobar(id INT);
            CREATE TABLE other(id INT);
            CREATE SEQUENCE counter OWNED BY other.id;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
}

func TestSequencePersistence(t *testing.T) {
	if serverVersion(t) < 150000 {
		// PostgreSQL 14 has no unlogged sequences.
		runTestCases(t, []acceptanceTestCase{{
			name:         "Create an unlogged table with an identity and a serial column",
			newSchemaDDL: []string{`CREATE UNLOGGED TABLE foobar(id INT GENERATED ALWAYS AS IDENTITY, bar SERIAL);`},
		}})
		return
	}
	runTestCases(t, sequencePersistenceCases)
}
