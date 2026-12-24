package migration_acceptance_tests

import (
	"context"
	"fmt"
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/postgres-migration-planner/pgmp/pkg/sqldb"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

func databaseSchemaSourcePlan(ctx context.Context, connPool sqldb.Queryable, tempDbFactory tempdb.Factory, newSchemaDDL []string, opts ...diff.PlanOpt) (_ diff.Plan, retErr error) {
	newSchemaDb, err := tempDbFactory.Create(ctx)
	if err != nil {
		return diff.Plan{}, fmt.Errorf("creating temp database: %w", err)
	}

	defer func() {
		tempDbErr := newSchemaDb.Close(ctx)
		if retErr == nil {
			retErr = tempDbErr
		}
	}()

	for _, stmt := range newSchemaDDL {
		if _, err := newSchemaDb.ConnPool.ExecContext(ctx, stmt); err != nil {
			return diff.Plan{}, fmt.Errorf("running DDL: %w", err)
		}
	}

	// Clone the opts so we don't modify the original.
	opts = append([]diff.PlanOpt(nil), opts...)
	opts = append(opts, diff.WithTempDbFactory(tempDbFactory))
	for _, o := range newSchemaDb.ExcludeMetadataOptions {
		opts = append(opts, diff.WithGetSchemaOpts(o))
	}

	return diff.Generate(ctx, diff.DBSchemaSource(connPool), diff.DBSchemaSource(newSchemaDb.ConnPool), opts...)
}

func dirSchemaSourcePlanFactory(schemaDirs []string) planFactory {
	return func(ctx context.Context, connPool sqldb.Queryable, tempDbFactory tempdb.Factory, newSchemaDDL []string, opts ...diff.PlanOpt) (_ diff.Plan, retErr error) {
		// Clone the opts so we don't modify the original.
		opts = append([]diff.PlanOpt(nil), opts...)
		opts = append(opts, diff.WithTempDbFactory(tempDbFactory))

		if len(newSchemaDDL) != 0 {
			panic("newSchemaDDL should be empty for dir schema sources")
		}

		schemaSource, err := diff.DirSchemaSource(schemaDirs)
		if err != nil {
			return diff.Plan{}, fmt.Errorf("creating schema source: %w", err)
		}

		connSource := diff.DBSchemaSource(connPool)

		return diff.Generate(ctx, connSource, schemaSource, opts...)
	}
}

var databaseSchemaSourceTestCases = []acceptanceTestCase{
	{
		planFactory: databaseSchemaSourcePlan,

		name: "Take the target from a database",
		oldSchemaDDL: []string{`
            CREATE TABLE bar(id VARCHAR(255) PRIMARY KEY, foo INT);
		`},
		newSchemaDDL: []string{`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(id INT PRIMARY KEY, foo VARCHAR(255) DEFAULT 'some default' NOT NULL CHECK (LENGTH(foo) > 0));
            CREATE TABLE bar(id VARCHAR(255) PRIMARY KEY, foo INT REFERENCES schema_1.foobar (id));
            CREATE INDEX bar_foo ON bar(foo);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeIndexBuild},
	},
	{
		planFactory: dirSchemaSourcePlanFactory([]string{"testdata/dirsrc_happy_path/schema_0", "testdata/dirsrc_happy_path/schema_1"}),

		name: "Dir src - happy path",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar( );
			`,
		},

		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
		expectedDBSchemaDDL: []string{
			`
                CREATE TYPE color AS ENUM ('red', 'green', 'blue');
                CREATE TABLE foobar(
                    id varchar(255) PRIMARY KEY,
                    color color
                );
                CREATE TABLE foobar_fk(
                    id TEXT REFERENCES foobar(id)
                );
                CREATE TABLE fizzbuzz(
                    id            TEXT,
                    primary_color color,
                    other_color   color
				);			`,
		},
	},
	{
		planFactory: dirSchemaSourcePlanFactory([]string{"testdata/dirsrc_invalid_sql/schema_0"}),

		name: "Dir src - invalid sql",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar( );
			`,
		},

		expectedPlanErrorContains: "testdata/dirsrc_invalid_sql/schema_0/1.sql",
	},
}

func TestDatabaseSchemaSourceTestCases(t *testing.T) {
	runTestCases(t, databaseSchemaSourceTestCases)
}
