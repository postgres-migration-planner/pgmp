package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var procedureAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{
			`
            CREATE OR REPLACE PROCEDURE some_procedure(i integer) AS $$
                    BEGIN
                            RAISE NOTICE 'foobar';
                    END;
            $$ LANGUAGE plpgsql;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE OR REPLACE PROCEDURE some_procedure(i integer) AS $$
                    BEGIN
                            RAISE NOTICE 'foobar';
                    END;
            $$ LANGUAGE plpgsql;
			`,
		},

		expectEmptyPlan: true,
	},
	{
		name:         "Create procedure with no dependencies",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE OR REPLACE PROCEDURE some_procedure(val INTEGER) LANGUAGE plpgsql AS $$
            BEGIN
                RAISE NOTICE 'Val, %', val;
            END
            $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name:         "Create procedure with dependencies that also must be created",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE SEQUENCE user_id_seq;

            CREATE TABLE users (
                id INTEGER PRIMARY KEY,
                name TEXT NOT NULL
            );

            CREATE OR REPLACE FUNCTION get_name(input_name TEXT) RETURNS TEXT AS $$
                SELECT input_name || '_some_fixed_val'
            $$ LANGUAGE SQL;

            CREATE OR REPLACE PROCEDURE "Add User"(name TEXT) LANGUAGE SQL AS $$
            INSERT INTO users (id, name) VALUES (NEXTVAL('user_id_seq'), get_name(name));
            $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Alter a procedure to have dependencies that must be created",
		oldSchemaDDL: []string{
			`
            CREATE TABLE users (); 
            CREATE OR REPLACE PROCEDURE "Add User"(name TEXT) LANGUAGE SQL AS $$
            INSERT INTO users DEFAULT VALUES; 
            $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SEQUENCE user_id_seq;

            CREATE TABLE users (
                id INTEGER, 
                name TEXT NOT NULL
            );

            CREATE OR REPLACE FUNCTION get_name(input_name TEXT) RETURNS TEXT AS $$
                SELECT input_name || '_some_fixed_val'
            $$ LANGUAGE SQL;

            CREATE OR REPLACE PROCEDURE "Add User"(name TEXT) LANGUAGE SQL AS $$
            INSERT INTO users (id, name) VALUES (NEXTVAL('user_id_seq'), get_name(name));
            $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name: "Drop procedure and its dependencies",
		oldSchemaDDL: []string{
			`
            CREATE SEQUENCE user_id_seq;

            CREATE TABLE users (
                id INTEGER PRIMARY KEY,
                name TEXT NOT NULL
            );

            CREATE OR REPLACE FUNCTION get_name(input_name TEXT) RETURNS TEXT AS $$
                SELECT input_name || '_some_fixed_val'
            $$ LANGUAGE SQL;

            CREATE OR REPLACE PROCEDURE "Add User"(name TEXT) LANGUAGE SQL AS $$
            INSERT INTO users (id, name) VALUES (NEXTVAL('user_id_seq'), get_name(name));
            $$;
			`,
		},
		newSchemaDDL: []string{
			`
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		// This reveals Postgres does not actually track dependencies of procedures outside of creation time.
		name: "Drop a procedure's dependencies but not the procedure",
		oldSchemaDDL: []string{
			`
            CREATE TABLE users ();

            CREATE OR REPLACE PROCEDURE "Add User"(name TEXT) LANGUAGE SQL AS $$
            INSERT INTO users DEFAULT VALUES;
            $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE users();

            CREATE OR REPLACE PROCEDURE "Add User"(name TEXT) LANGUAGE SQL AS $$
            INSERT INTO users DEFAULT VALUES;
            $$;

            -- Drop the table the procedure depends on. This allows us to actually create a database with this schema.
            DROP TABLE users;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
		planOpts: []diff.PlanOpt{
			// Skip plan validation because the acceptance test attempts to regenerate the plan after migrating and
			// assert it's empty. As part of this plan regeneration, plan validation attempts to create a database with
			// just an "Add User" procedure through normal SQL generation, which inherently fails because the users
			// table does not exist.
			diff.WithDoNotValidatePlan(),
		},
	},
	{
		name: "create a procedure whose argument is a view row type",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE VIEW foo_view AS SELECT id FROM foo;
            CREATE PROCEDURE count_view(v foo_view) LANGUAGE SQL AS $$
            SELECT v.id;
            $$;
			`,
		},
		// The view's row type is resolved at CREATE time. The blanket "after every table" ordering
		// the procedure generator relies on does not cover views.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"foo\" (\n\t\"id\" integer\n)",
			"ALTER TABLE \"public\".\"foo\" OWNER TO \"postgres\"",
			"CREATE VIEW \"public\".\"foo_view\" AS\n SELECT id\n   FROM foo;",
			"ALTER VIEW \"public\".\"foo_view\" OWNER TO \"postgres\"",
			"SET check_function_bodies = off",
			"CREATE OR REPLACE PROCEDURE public.count_view(IN v foo_view)\n LANGUAGE sql\nAS $procedure$\n            SELECT v.id;\n            $procedure$\n",
			"RESET check_function_bodies",
			"ALTER PROCEDURE \"public\".\"count_view\"(IN v foo_view) OWNER TO \"postgres\"",
		},
	},
	{
		name:         "create a plpgsql procedure whose body declares a variable of a new view's row type",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE VIEW foo_view AS SELECT id FROM foo;
            CREATE PROCEDURE touch_view() LANGUAGE plpgsql AS $$
                DECLARE
                    v foo_view;
                BEGIN
                    v.id := 1;
                END;
                $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		// PostgreSQL stores an IN list whose items read columns, and a row IS DISTINCT FROM, as a chain
		// of binary ORs nested to the left, and pg_get_functiondef prints that chain in a SQL-standard
		// body with every parenthesis; the grammar flattens it back into one OR, so a procedure created
		// from the printed text would hold a different body.
		name: "Create a procedure whose body compares values with lists of columns and compares rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);

            CREATE PROCEDURE clear_matches()
                LANGUAGE SQL
            BEGIN ATOMIC
                DELETE FROM foobar
                WHERE foobar.a IN (foobar.b, foobar.c, foobar.d)
                   OR (foobar.a, foobar.b, foobar.c) IS DISTINCT FROM (foobar.d, foobar.e, foobar.f);
            END;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
}

func TestProcedureTestCases(t *testing.T) {
	runTestCases(t, procedureAcceptanceTestCases)
}
