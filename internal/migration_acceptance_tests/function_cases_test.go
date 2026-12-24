package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var functionAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE OR REPLACE FUNCTION increment(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE OR REPLACE FUNCTION increment(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;
			`,
		},

		expectEmptyPlan: true,
	},
	{
		name:         "Create functions (with conflicting names)",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
            CREATE FUNCTION add(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);

            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
            CREATE FUNCTION schema_1.add(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
	},
	{
		name:         "Create sql function whose string body references a table created in the same plan",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE SCHEMA app;
            CREATE TABLE app.dead_letter(id int);
            CREATE FUNCTION app.record_dead_letter()
            RETURNS void
            LANGUAGE sql
            AS $$ INSERT INTO app.dead_letter(id) VALUES (1) $$;
			`,
		},
		// PostgreSQL resolves the body at CREATE time, and a string-body function records no
		// reference to the relation it reads, so the plan cannot order the function after the table.
	},
	{
		name:         "Create functions with quoted names (with conflicting names)",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE FUNCTION "some add"(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
            CREATE FUNCTION "some add"(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
	},
	{
		name:         "Create non-sql function",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE FUNCTION non_sql_func(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name:         "Create function with dependencies",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION "increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN schema_1.add(a, b) + "increment func"(a);

            -- function with conflicting name to ensure the deps specify param name
            CREATE FUNCTION add(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);

            -- identical function on a different schema
            CREATE SCHEMA schema_2;
            CREATE FUNCTION schema_2.add(a integer, b integer) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Create function with an extension that also creates functions installed",
		oldSchemaDDL: []string{
			`
            CREATE EXTENSION amcheck;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE EXTENSION amcheck;

            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
			`,
		},
	},
	{
		name: "Drop functions (with conflicting names)",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
            CREATE FUNCTION add(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
		newSchemaDDL: nil,
	},
	{
		name: "Drop functions with quoted names (with conflicting names)",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION "some add"(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
            CREATE FUNCTION "some add"(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
		newSchemaDDL: nil,
	},
	{
		name: "Drop non-sql function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION non_sql_func(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;
		`},
		newSchemaDDL:        nil,
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Drop function with dependencies",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION "increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN schema_1.add(a, b) + "increment func"(a);

            -- function with conflicting name to ensure the deps specify param name
            CREATE FUNCTION add(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);

            -- identical function on a different schema to ensure schemas are specified correctly
            CREATE SCHEMA schema_2;
            CREATE FUNCTION schema_2.add(a integer, b integer) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Add and drop functions with dependencies (conflicting schemas)",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION schema_1."increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION schema_1.function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN schema_1.add(a, b) + schema_1."increment func"(a);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_2;
            CREATE FUNCTION schema_2.add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION schema_2."increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION schema_2.function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN schema_2.add(a, b) + schema_2."increment func"(a);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Alter functions (with conflicting names)",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
            CREATE FUNCTION add(a TEXT, b TEXT) RETURNS TEXT
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + a + b;
            CREATE FUNCTION add(a TEXT, b TEXT) RETURNS TEXT
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(CONCAT(a, a), b);
			`,
		},
	},
	{
		name: "Alter functions with quoted names (with conflicting names)",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION "some add"(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;
            CREATE FUNCTION "some add"(a TEXT, b TEXT) RETURNS TEXT
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION "some add"(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + a + b;
            CREATE FUNCTION "some add"(a TEXT, b TEXT) RETURNS TEXT
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(CONCAT(a, a), b);
			`,
		},
	},
	{
		name: "Alter function argument list (OUT parameter renamed) drops the old signature before creating the new one",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION identity_change(a integer, OUT x integer, OUT y integer)
                LANGUAGE SQL
                AS $$ SELECT a, a + 1 $$;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION identity_change(a integer, OUT z integer, OUT y integer)
                LANGUAGE SQL
                AS $$ SELECT a, a + 1 $$;
		`},
	},
	{
		name: "Alter function result type drops the old signature before creating the new one",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION result_change(a integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                AS $$ SELECT a + 1 $$;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION result_change(a integer) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                AS $$ SELECT (a + 1)::text $$;
		`},
	},
	{
		name: "Alter a string body to a SQL-standard body whose deparse is not a fixed point converges",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION pick() RETURNS TABLE(kind TEXT, id INT)
                LANGUAGE SQL
                AS $$ SELECT 'a'::text AS kind, foobar.id FROM foobar UNION ALL SELECT 'b', foobar.id FROM foobar $$;
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION pick() RETURNS TABLE(kind TEXT, id INT)
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT 'a'::text AS kind, foobar.id FROM foobar
                UNION ALL
                SELECT 'b', foobar.id FROM foobar;
            END;
		`},
		// Deparsing names the second UNION branch's unnamed literal (`'b'` becomes `'b'::text AS
		// text`), so the statement the plan emits deparses to a different text than the function it
		// was created from. The plan is applied and the harness re-plans; comparing definitions
		// through their canonical form is what makes the re-plan empty instead of an endless
		// CREATE OR REPLACE. The expected database names that column explicitly, the way PostgreSQL
		// deparses it, so the dump comparison sees the same function the migration produces.
		expectedDBSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION pick() RETURNS TABLE(kind TEXT, id INT)
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT 'a'::text AS kind, foobar.id FROM foobar
                UNION ALL
                SELECT 'b'::text AS text, foobar.id FROM foobar;
            END;
		`},
	},
	{
		name:         "A SQL-standard body function whose body reads a table created in the same plan is ordered after it",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION row_count() RETURNS BIGINT
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT count(*) FROM foobar WHERE id > 0;
            END;
		`},
	},
	{
		name: "Alter a SQL-standard body (BEGIN ATOMIC) emits CREATE OR REPLACE",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo INT);

            CREATE FUNCTION count_positive_foo() RETURNS BIGINT
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT count(*) FROM foobar WHERE foo > 0;
            END;
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo INT);

            CREATE FUNCTION count_positive_foo() RETURNS BIGINT
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT count(*) FROM foobar WHERE id > 0;
            END;
		`},
	},
	{
		name: "Alter a column type a SQL-standard body function reads re-creates the function",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo INT);

            CREATE FUNCTION count_positive_foo() RETURNS BIGINT
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT count(*) FROM foobar WHERE foo > 0;
            END;
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo BIGINT);

            CREATE FUNCTION count_positive_foo() RETURNS BIGINT
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT count(*) FROM foobar WHERE foo > 0;
            END;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name:        "Drop a column a SQL-standard body function reads re-creates the function",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo INT);

            CREATE FUNCTION count_positive_foo() RETURNS BIGINT
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT count(*) FROM foobar WHERE foo > 0;
            END;
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION count_positive_foo() RETURNS BIGINT
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT count(*) FROM foobar WHERE id > 0;
            END;
		`},
	},
	{
		name: "Alter non-sql function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION non_sql_func(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION non_sql_func(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 5;
                    END;
            $$ LANGUAGE plpgsql;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Alter sql function to be non-sql function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION some_func(i integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURN i + 5;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION some_func(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Alter non-sql function to be sql function (no dependency tracking error)",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION some_func(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION some_func(i integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURN i + 5;
		`},
	},
	{
		name: "Alter a function's dependencies",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION "increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN add(a, b) + "increment func"(a);

            -- function with conflicting name to ensure the deps specify param name
            CREATE FUNCTION add(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
		newSchemaDDL: []string{
			`
        CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION "increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION "decrement func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN add(a, b) + "decrement func"(a);

            -- function with conflicting name to ensure the deps specify param name
            CREATE FUNCTION add(a text, b text) RETURNS text
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN CONCAT(a, b);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Alter a dependent function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION "increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN add(a, b) + "increment func"(a);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION "increment func"(i integer) RETURNS int AS $$
                    BEGIN
                            RETURN i + 5;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN add(a, b) + "increment func"(a);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Alter a function to no longer depend on a function and drop that function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE FUNCTION "increment func"(i integer) RETURNS integer AS $$
                    BEGIN
                            RETURN i + 1;
                    END;
            $$ LANGUAGE plpgsql;

            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN add(a, b) + "increment func"(a);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;


            CREATE FUNCTION function_with_dependencies(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN add(a, b);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name:         "Create function with name containing double quote",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE FUNCTION "evil""func"(a integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + 1;
			`,
		},
	},
	{
		name: "Drop function with name containing double quote",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION "evil""func"(a integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + 1;
			`,
		},
		newSchemaDDL: nil,
	},
	{
		name: "Create function with SQL injection in name",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foo(id integer);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id integer);
            CREATE FUNCTION "x""; DROP TABLE foo; --"(a integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a;
			`,
		},
	},
	{
		name: "create a function whose argument is a table row type",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER, name TEXT);
            CREATE FUNCTION takes_foo(f foo) RETURNS INTEGER
                LANGUAGE SQL
                IMMUTABLE
                RETURN f.id;
			`,
		},
		// The table row type is resolved at CREATE time, so the table must come first.
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"foo\" (\n\t\"id\" integer,\n\t\"name\" text COLLATE \"pg_catalog\".\"default\"\n)",
			"ALTER TABLE \"public\".\"foo\" OWNER TO \"postgres\"",
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.takes_foo(f foo)\n RETURNS integer\n LANGUAGE sql\n IMMUTABLE\nRETURN (f).id\n",
			"RESET check_function_bodies",
			"ALTER FUNCTION \"public\".\"takes_foo\"(f foo) OWNER TO \"postgres\"",
		},
	},
	{
		name: "create a plpgsql function whose body names a table row type created in the same plan",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE FUNCTION body_refs_foo() RETURNS INTEGER
                LANGUAGE plpgsql
                AS $$
                DECLARE
                    v foo;
                BEGIN
                    v.id := 1;
                    RETURN v.id;
                END;
                $$;
			`,
		},
		// plpgsql resolves a body variable declared as a relation's row type at CREATE time, and that
		// reference is not recorded in pg_depend, so the plan cannot order the function after the
		// table. The plan creates its routines with the body check off, the way pg_dump does, and
		// validation checks each body once the plan has run.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
		expectedPlanDDL: []string{
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.body_refs_foo()\n RETURNS integer\n LANGUAGE plpgsql\nAS $function$\n                DECLARE\n                    v foo;\n                BEGIN\n                    v.id := 1;\n                    RETURN v.id;\n                END;\n                $function$\n",
			"RESET check_function_bodies",
			"ALTER FUNCTION \"public\".\"body_refs_foo\"() OWNER TO \"postgres\"",
			"CREATE TABLE \"public\".\"foo\" (\n\t\"id\" integer\n)",
			"ALTER TABLE \"public\".\"foo\" OWNER TO \"postgres\"",
		},
	},
	{
		name: "create a function whose RETURNS TABLE column is a table row type",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE FUNCTION returns_foo()
                RETURNS TABLE(whole foo)
                LANGUAGE SQL
                IMMUTABLE
                AS $$ SELECT f FROM foo f $$;
			`,
		},
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"foo\" (\n\t\"id\" integer\n)",
			"ALTER TABLE \"public\".\"foo\" OWNER TO \"postgres\"",
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.returns_foo()\n RETURNS TABLE(whole foo)\n LANGUAGE sql\n IMMUTABLE\nAS $function$ SELECT f FROM foo f $function$\n",
			"RESET check_function_bodies",
			"ALTER FUNCTION \"public\".\"returns_foo\"() OWNER TO \"postgres\"",
		},
	},
	{
		name: "create a function whose argument is a view row type",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE VIEW foo_view AS SELECT id FROM foo;
            CREATE FUNCTION takes_view(v foo_view) RETURNS INTEGER
                LANGUAGE SQL
                IMMUTABLE
                RETURN v.id;
			`,
		},
		// The view's row type is resolved at CREATE time, so the view must come first.
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"foo\" (\n\t\"id\" integer\n)",
			"ALTER TABLE \"public\".\"foo\" OWNER TO \"postgres\"",
			"CREATE VIEW \"public\".\"foo_view\" AS\n SELECT id\n   FROM foo;",
			"ALTER VIEW \"public\".\"foo_view\" OWNER TO \"postgres\"",
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.takes_view(v foo_view)\n RETURNS integer\n LANGUAGE sql\n IMMUTABLE\nRETURN (v).id\n",
			"RESET check_function_bodies",
			"ALTER FUNCTION \"public\".\"takes_view\"(v foo_view) OWNER TO \"postgres\"",
		},
	},
	{
		name:        "drop a function before the table row type it references",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE FUNCTION takes_foo(f foo) RETURNS INTEGER
                LANGUAGE SQL
                IMMUTABLE
                RETURN f.id;
			`,
		},
		newSchemaDDL: []string{
			``,
		},
		expectedPlanDDL: []string{
			"DROP FUNCTION \"public\".\"takes_foo\"(f foo)",
			"DROP TABLE \"public\".\"foo\"",
		},
	},
	{
		name: "domain CHECK calling a routine does not cycle with relation ordering",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION public.is_nonnegative(n NUMERIC) RETURNS BOOLEAN
                LANGUAGE plpgsql
                IMMUTABLE
                AS $$ BEGIN RETURN n >= 0; END; $$;
            CREATE DOMAIN positive_amount AS NUMERIC
                CONSTRAINT positive_amount_check CHECK (public.is_nonnegative(VALUE));
            CREATE TABLE foo(amount positive_amount);
			`,
		},
		// The routine must precede the domain (the CHECK calls it) and the domain must precede the
		// table (the column is typed with it). The routine's signature references no relation, so
		// ordering routines after their row-type dependencies must not add a table edge that would
		// close the cycle routine -> table -> domain -> routine. Applying the plan is the assertion:
		// a closing edge would order the table first and fail. This is glue between #306 and the
		// relation row-type ordering branch, so it lives here rather than in either PR.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:  "re-create a function whose result type changes with its grants, comment and owner, and the view that calls it with its own",
		roles: []string{"reader", "routine_owner"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION widen(p INT) RETURNS INT
                LANGUAGE sql IMMUTABLE
                RETURN p;
            ALTER FUNCTION widen(INT) OWNER TO routine_owner;
            REVOKE EXECUTE ON FUNCTION widen(INT) FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION widen(INT) TO reader;
            COMMENT ON FUNCTION widen(INT) IS 'widens';

            CREATE VIEW foobar_widened WITH (security_barrier = true) AS
                SELECT widen(id) AS id
                FROM foobar;
            ALTER VIEW foobar_widened OWNER TO routine_owner;
            GRANT SELECT ON foobar_widened TO reader;
            COMMENT ON VIEW foobar_widened IS 'widened';
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION widen(p INT) RETURNS BIGINT
                LANGUAGE sql IMMUTABLE
                RETURN p;
            ALTER FUNCTION widen(INT) OWNER TO routine_owner;
            REVOKE EXECUTE ON FUNCTION widen(INT) FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION widen(INT) TO reader;
            COMMENT ON FUNCTION widen(INT) IS 'widens';

            CREATE VIEW foobar_widened WITH (security_barrier = true) AS
                SELECT widen(id) AS id
                FROM foobar;
            ALTER VIEW foobar_widened OWNER TO routine_owner;
            GRANT SELECT ON foobar_widened TO reader;
            COMMENT ON VIEW foobar_widened IS 'widened';
		`},
		// A result type cannot be changed in place, so the function is dropped and created again,
		// and the view that calls it has to be dropped before and created after it. Each comes back
		// with everything it carried: the database after the plan matches the target's dump.
	},
	{
		name:  "re-create a view that calls a function whose argument type changes",
		roles: []string{"reader"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION describe_id(p INT) RETURNS TEXT
                LANGUAGE sql IMMUTABLE
                RETURN p::TEXT;

            CREATE VIEW foobar_described AS
                SELECT describe_id(id) AS described
                FROM foobar;
            GRANT SELECT ON foobar_described TO reader;
            COMMENT ON VIEW foobar_described IS 'described';
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION describe_id(p BIGINT) RETURNS TEXT
                LANGUAGE sql IMMUTABLE
                RETURN p::TEXT;

            CREATE VIEW foobar_described AS
                SELECT describe_id(id) AS described
                FROM foobar;
            GRANT SELECT ON foobar_described TO reader;
            COMMENT ON VIEW foobar_described IS 'described';
		`},
		// The old signature is dropped, and the view that calls it has to go first and come back
		// afterwards, calling the new one, with its grant and comment.
	},
	{
		name:  "re-create a SQL-standard body with its grants, comment and owner around a function whose result type changes",
		roles: []string{"reader", "routine_owner"},
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION base_value() RETURNS INT
                LANGUAGE sql IMMUTABLE
                RETURN 1;

            CREATE FUNCTION doubled_value() RETURNS BIGINT
                LANGUAGE sql IMMUTABLE
                BEGIN ATOMIC
                    SELECT base_value() * 2;
                END;
            ALTER FUNCTION doubled_value() OWNER TO routine_owner;
            REVOKE EXECUTE ON FUNCTION doubled_value() FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION doubled_value() TO reader;
            COMMENT ON FUNCTION doubled_value() IS 'doubled';
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION base_value() RETURNS BIGINT
                LANGUAGE sql IMMUTABLE
                RETURN 1;

            CREATE FUNCTION doubled_value() RETURNS BIGINT
                LANGUAGE sql IMMUTABLE
                BEGIN ATOMIC
                    SELECT base_value() * 2;
                END;
            ALTER FUNCTION doubled_value() OWNER TO routine_owner;
            REVOKE EXECUTE ON FUNCTION doubled_value() FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION doubled_value() TO reader;
            COMMENT ON FUNCTION doubled_value() IS 'doubled';
		`},
		// The SQL-standard body records the function it calls, so it is dropped before that function
		// and created again after it, with its owner, grants and comment.
	},
	{
		name:         "create a plpgsql function that returns one new table's row type and declares a variable of another's",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE SCHEMA pool;
            CREATE SCHEMA pool_core;
            CREATE TABLE pool.domain(id INTEGER, hostname TEXT);
            CREATE TABLE pool.purchase_order(id INTEGER, domain_count INTEGER);
            CREATE FUNCTION pool_core.create_domain(p_purchase_order_id INTEGER, p_hostname TEXT)
                RETURNS pool.domain
                LANGUAGE plpgsql
                AS $$
                DECLARE
                    v_order  pool.purchase_order;
                    v_domain pool.domain;
                BEGIN
                    SELECT purchase_order.* INTO v_order
                    FROM pool.purchase_order purchase_order
                    WHERE purchase_order.id = p_purchase_order_id;
                    v_domain.id := v_order.domain_count;
                    v_domain.hostname := p_hostname;
                    RETURN v_domain;
                END;
                $$;
			`,
		},
		// The RETURNS type orders the function after pool.domain, but the type of a variable is named
		// only in the body, which PostgreSQL resolves at CREATE time and records nowhere the plan can
		// read.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:         "create a plpgsql function whose body declares a variable with a new table's %ROWTYPE",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE FUNCTION body_rowtype_foo() RETURNS INTEGER
                LANGUAGE plpgsql
                AS $$
                DECLARE
                    v foo%ROWTYPE;
                BEGIN
                    v.id := 1;
                    RETURN v.id;
                END;
                $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:         "create a plpgsql function whose nested block declares a variable with a new table column's %TYPE",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE FUNCTION body_column_type_foo() RETURNS INTEGER
                LANGUAGE plpgsql
                AS $$
                BEGIN
                    DECLARE
                        v foo.id%TYPE := 1;
                    BEGIN
                        RETURN v;
                    END;
                END;
                $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name: "replace a plpgsql function whose new body declares a variable of a new table's row type",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION body_refs_foo() RETURNS INTEGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN 1; END; $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo(id INTEGER);
            CREATE FUNCTION body_refs_foo() RETURNS INTEGER
                LANGUAGE plpgsql
                AS $$
                DECLARE
                    v foo;
                BEGIN
                    v.id := 2;
                    RETURN v.id;
                END;
                $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:         "create a table whose column default calls a function whose body declares a variable of that table's row type",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            SET check_function_bodies = off;
            CREATE FUNCTION next_foo_id() RETURNS INTEGER
                LANGUAGE plpgsql
                AS $$
                DECLARE
                    v foo;
                BEGIN
                    SELECT foo.* INTO v FROM foo ORDER BY id DESC LIMIT 1;
                    RETURN COALESCE(v.id, 0) + 1;
                END;
                $$;
            CREATE TABLE foo(id INTEGER DEFAULT next_foo_id());
			`,
		},
		// The table needs the function (its default calls it) and the function's body needs the
		// table's row type, so no order of the two creates satisfies the body check; the body is
		// checked once both exist.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:         "create a table after the function its column default calls",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE FUNCTION next_artwork_id() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT 1::bigint;
                END;
            CREATE TABLE z_artwork (id bigint NOT NULL);
            CREATE TYPE artwork_outcome AS (artwork z_artwork);
            CREATE TABLE a_holder
            (
                id bigint DEFAULT next_artwork_id(),
                note text,
                created_note text,
                updated_note text,
                deleted_note text,
                archived_note text
            );
            COMMENT ON TABLE a_holder IS 'A table whose column default calls a function created in the same plan.';
            COMMENT ON COLUMN a_holder.id IS 'The id from the function.';
            COMMENT ON COLUMN a_holder.note IS 'A note.';
            COMMENT ON COLUMN a_holder.created_note IS 'The creation note.';
            COMMENT ON COLUMN a_holder.updated_note IS 'The update note.';
            COMMENT ON COLUMN a_holder.deleted_note IS 'The deletion note.';
            COMMENT ON COLUMN a_holder.archived_note IS 'The archive note.';
			`,
		},
	},
	{
		name: "alter a function that reads the table whose column default calls it",
		// The schema itself needs the ALTER after the function because the table default
		// and the function's BEGIN ATOMIC body depend on each other at CREATE time, so
		// plan validation cannot rebuild it from an empty database. The test checks the
		// plan's ordering of the function's create and the table's statements.
		planOpts: []diff.PlanOpt{diff.WithDoNotValidatePlan()},
		oldSchemaDDL: []string{`
            CREATE TABLE items (id bigint, sort_order integer);
            CREATE FUNCTION next_sort_order() RETURNS integer
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COALESCE(max(sort_order), 0) + 1 FROM items;
                END;
            ALTER TABLE items ALTER COLUMN sort_order SET DEFAULT next_sort_order();
		`},
		newSchemaDDL: []string{`
            CREATE TABLE items (id bigint, sort_order integer);
            CREATE FUNCTION next_sort_order() RETURNS integer
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COALESCE(max(sort_order), 0) + 2 FROM items;
                END;
            ALTER TABLE items ALTER COLUMN sort_order SET DEFAULT next_sort_order();
		`},
	},
	{
		name:            "empty plan for a table whose column default calls a function that reads the table",
		expectEmptyPlan: true,
		planOpts:        []diff.PlanOpt{diff.WithDoNotValidatePlan()},
		oldSchemaDDL: []string{`
            CREATE TABLE items (id bigint, sort_order integer);
            CREATE FUNCTION next_sort_order() RETURNS integer
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COALESCE(max(sort_order), 0) + 1 FROM items;
                END;
            ALTER TABLE items ALTER COLUMN sort_order SET DEFAULT next_sort_order();
		`},
		newSchemaDDL: []string{`
            CREATE TABLE items (id bigint, sort_order integer);
            CREATE FUNCTION next_sort_order() RETURNS integer
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COALESCE(max(sort_order), 0) + 1 FROM items;
                END;
            ALTER TABLE items ALTER COLUMN sort_order SET DEFAULT next_sort_order();
		`},
	},
	{
		name:         "a function whose body declares a variable of a type that exists nowhere fails validation",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			// The target can only hold such a function if it was created without the body check.
			`
            SET check_function_bodies = off;
            CREATE TABLE foo(id INTEGER);
            CREATE FUNCTION body_refs_missing() RETURNS INTEGER
                LANGUAGE plpgsql
                AS $$
                DECLARE
                    v no_such_type;
                BEGIN
                    RETURN 1;
                END;
                $$;
			`,
		},
		// The plan creates the function with the body check off; validation checks the body after the
		// plan has run, and that check is what rejects it.
		expectedPlanErrorContains: `checking the body of "public"."body_refs_missing"(): ERROR: type "no_such_type" does not exist`,
	},
	{
		name:         "a sql function whose string body reads a relation that exists nowhere fails validation",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            SET check_function_bodies = off;
            CREATE FUNCTION count_missing() RETURNS BIGINT
                LANGUAGE sql
                AS $$ SELECT count(*) FROM no_such_table $$;
			`,
		},
		expectedPlanErrorContains: `checking the body of "public"."count_missing"(): ERROR: relation "no_such_table" does not exist`,
	},
	{
		// PostgreSQL stores an IN list whose items read columns, and a row IS DISTINCT FROM, as a chain
		// of binary ORs nested to the left, and pg_get_functiondef prints that chain in a SQL-standard
		// body and in a parameter's default with every parenthesis; the grammar flattens it back into
		// one OR, so a function created from the printed text would hold a different body or default.
		name: "Create functions whose bodies and parameter defaults compare values with lists of columns and compare rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);

            CREATE FUNCTION comparisons() RETURNS TABLE(a_in_bcd BOOLEAN, abc_differs BOOLEAN)
                LANGUAGE SQL
            BEGIN ATOMIC
                SELECT foobar.a IN (foobar.b, foobar.c, foobar.d),
                       (foobar.a, foobar.b, foobar.c) IS DISTINCT FROM (foobar.d, foobar.e, foobar.f)
                FROM foobar;
            END;

            CREATE FUNCTION flag(p BOOLEAN DEFAULT ((1, 2, 3) IS DISTINCT FROM (4, 5, 6))) RETURNS BOOLEAN
                LANGUAGE SQL
                AS $$ SELECT p $$;
			`,
		},
	},
	{
		name: "Remove the default of one function parameter drops the function before creating it again",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add_step(a INT, step INT DEFAULT 1) RETURNS INT
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT a + step $$;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add_step(a INT, step INT) RETURNS INT
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT a + step $$;
		`},
		expectedPlanDDL: []string{
			"DROP FUNCTION \"public\".\"add_step\"(a integer, step integer)",
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.add_step(a integer, step integer)\n RETURNS integer\n LANGUAGE sql\n IMMUTABLE\nAS $function$ SELECT a + step $function$\n",
			"RESET check_function_bodies",
			"ALTER FUNCTION \"public\".\"add_step\"(a integer, step integer) OWNER TO \"postgres\"",
		},
	},
	{
		name: "Remove the defaults of some function parameters and keep the last one's",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add_steps(a INT DEFAULT 1, b INT DEFAULT 2, c INT DEFAULT 3) RETURNS INT
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT a + b + c $$;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add_steps(a INT, b INT, c INT DEFAULT 3) RETURNS INT
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT a + b + c $$;
		`},
	},
	{
		name:  "Remove a function parameter default keeps the function's grants, comment and owner",
		roles: []string{"reader", "routine_owner"},
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION scaled(p INT, factor INT DEFAULT 2) RETURNS INT
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN p * factor; END $$;
            ALTER FUNCTION scaled(INT, INT) OWNER TO routine_owner;
            REVOKE EXECUTE ON FUNCTION scaled(INT, INT) FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION scaled(INT, INT) TO reader;
            COMMENT ON FUNCTION scaled(INT, INT) IS 'scales';
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION scaled(p INT, factor INT) RETURNS INT
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN p * factor; END $$;
            ALTER FUNCTION scaled(INT, INT) OWNER TO routine_owner;
            REVOKE EXECUTE ON FUNCTION scaled(INT, INT) FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION scaled(INT, INT) TO reader;
            COMMENT ON FUNCTION scaled(INT, INT) IS 'scales';
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:  "Remove a function parameter default re-creates the view, policy, column default and SQL-standard body that call the function",
		roles: []string{"reader"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, label INT);

            CREATE FUNCTION scaled(p INT, factor INT DEFAULT 2) RETURNS INT
                LANGUAGE sql IMMUTABLE
                RETURN p * factor;

            CREATE FUNCTION scaled_twice(p INT) RETURNS INT
                LANGUAGE sql IMMUTABLE
                BEGIN ATOMIC
                    SELECT scaled(p) * 2;
                END;

            CREATE VIEW foobar_scaled AS
                SELECT scaled(id) AS id
                FROM foobar;
            GRANT SELECT ON foobar_scaled TO reader;
            COMMENT ON VIEW foobar_scaled IS 'scaled';

            ALTER TABLE foobar ALTER COLUMN label SET DEFAULT scaled(7);
            ALTER TABLE foobar ENABLE ROW LEVEL SECURITY;
            CREATE POLICY scaled_only ON foobar FOR SELECT TO reader
                USING (scaled(id) > 0);
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, label INT);

            CREATE FUNCTION scaled(p INT, factor INT) RETURNS INT
                LANGUAGE sql IMMUTABLE
                RETURN p * factor;

            CREATE FUNCTION scaled_twice(p INT) RETURNS INT
                LANGUAGE sql IMMUTABLE
                BEGIN ATOMIC
                    SELECT scaled(p, 2) * 2;
                END;

            CREATE VIEW foobar_scaled AS
                SELECT scaled(id, 2) AS id
                FROM foobar;
            GRANT SELECT ON foobar_scaled TO reader;
            COMMENT ON VIEW foobar_scaled IS 'scaled';

            ALTER TABLE foobar ALTER COLUMN label SET DEFAULT scaled(7, 2);
            ALTER TABLE foobar ENABLE ROW LEVEL SECURITY;
            CREATE POLICY scaled_only ON foobar FOR SELECT TO reader
                USING (scaled(id, 2) > 0);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name: "Add a function parameter default replaces the function in place",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add_steps(a INT, b INT, c INT DEFAULT 3) RETURNS INT
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT a + b + c $$;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add_steps(a INT, b INT DEFAULT 2, c INT DEFAULT 4) RETURNS INT
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT a + b - c $$;
		`},
		expectedPlanDDL: []string{
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.add_steps(a integer, b integer DEFAULT 2, c integer DEFAULT 4)\n RETURNS integer\n LANGUAGE sql\n IMMUTABLE\nAS $function$ SELECT a + b - c $function$\n",
			"RESET check_function_bodies",
		},
	},
	{
		name:  "Revoke the execute grants of a function the source still grants and the target does not, while its body changes",
		roles: []string{"reader", "writer"},
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION current_marker() RETURNS INT
                LANGUAGE sql STABLE
                RETURN 1;
            GRANT EXECUTE ON FUNCTION current_marker() TO reader;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION current_marker() RETURNS INT
                LANGUAGE sql STABLE
                RETURN 2;
            REVOKE EXECUTE ON FUNCTION current_marker() FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION current_marker() TO writer;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:  "Revoke the execute grants of a function the source still grants and the target does not, unchanged otherwise",
		roles: []string{"reader", "writer"},
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION current_marker() RETURNS INT
                LANGUAGE sql STABLE
                RETURN 1;
            REVOKE EXECUTE ON FUNCTION current_marker() FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION current_marker() TO reader, writer;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION current_marker() RETURNS INT
                LANGUAGE sql STABLE
                RETURN 1;
            REVOKE EXECUTE ON FUNCTION current_marker() FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION current_marker() TO reader;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:  "Revoke the execute grant a function got from default privileges the target does not have",
		roles: []string{"reader"},
		oldSchemaDDL: []string{
			`
            ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT EXECUTE ON FUNCTIONS TO reader;
            CREATE FUNCTION current_marker() RETURNS INT
                LANGUAGE sql STABLE
                RETURN 1;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION current_marker() RETURNS INT
                LANGUAGE sql STABLE
                RETURN 2;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
}

func TestFunctionTestCases(t *testing.T) {
	runTestCases(t, functionAcceptanceTestCases)
}
