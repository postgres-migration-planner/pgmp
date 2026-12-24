package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var domainAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "no-op",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                DEFAULT 1.0
                NOT NULL
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                DEFAULT 1.0
                NOT NULL
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},

		expectEmptyPlan: true,
	},
	{
		name: "create domain used by a table column",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foo();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                DEFAULT 1.0
                NOT NULL
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
	},
	{
		name: "create domain in a non-public schema used by a table column added to an existing table",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foo(
                id INT PRIMARY KEY
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE DOMAIN schema_1.positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                id INT PRIMARY KEY,
                amount schema_1.positive_numeric
            );
			`,
		},
	},
	{
		name: "create domain used by a function parameter and return type",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foo();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE DOMAIN schema_1.positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo();
            CREATE FUNCTION schema_1.double(val schema_1.positive_numeric)
                RETURNS schema_1.positive_numeric
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT (val * 2)::schema_1.positive_numeric $$;
			`,
		},
	},
	{
		name:        "drop domain and the column using it",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE DOMAIN schema_1.positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                id INT PRIMARY KEY,
                amount schema_1.positive_numeric
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE foo(
                id INT PRIMARY KEY
            );
			`,
		},
	},
	{
		name: "drop domain used by a function, dropping the function too",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE FUNCTION double(val positive_numeric)
                RETURNS positive_numeric
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT (val * 2)::positive_numeric $$;
			`,
		},
		newSchemaDDL: []string{
			``,
		},
	},
	{
		name: "add a constraint",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
		},
	},
	{
		name: "drop a constraint",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
	},
	{
		name: "change a constraint expression, keeping its name",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN positive_numeric AS NUMERIC(10, 2)
                CONSTRAINT positive_numeric_check CHECK (VALUE > 10);
            CREATE TABLE foo(
                amount positive_numeric
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
		},
	},
	{
		name: "set and drop the default and not null",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN with_default AS TEXT DEFAULT 'a';
            CREATE DOMAIN with_not_null AS TEXT NOT NULL;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN with_default AS TEXT NOT NULL;
            CREATE DOMAIN with_not_null AS TEXT DEFAULT 'b';
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
		},
	},
	{
		name:        "rename a domain is a drop and a create",
		keptOptions: []string{`change-type: "amount"::new_name`},
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN old_name AS NUMERIC(10, 2)
                CONSTRAINT old_name_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount old_name
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN new_name AS NUMERIC(10, 2)
                CONSTRAINT new_name_check CHECK (VALUE > 0);
            CREATE TABLE foo(
                amount new_name
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name: "change the base type of an unused domain re-creates it",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN some_domain AS NUMERIC(10, 2);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN some_domain AS NUMERIC(20, 4);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name: "change the base type of a domain used by a function re-creates both",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN some_domain AS NUMERIC(10, 2);
            CREATE FUNCTION identity(val some_domain)
                RETURNS some_domain
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT val $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN some_domain AS NUMERIC(20, 4);
            CREATE FUNCTION identity(val some_domain)
                RETURNS some_domain
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT val $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name: "change the base type of a domain used by a table column is unsupported",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN some_domain AS NUMERIC(10, 2);
            CREATE TABLE foo(
                amount some_domain
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN some_domain AS NUMERIC(20, 4);
            CREATE TABLE foo(
                amount some_domain
            );
			`,
		},
		expectedPlanErrorIs: diff.ErrNotImplemented,
	},
	{
		name: "create a domain built on another domain",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE DOMAIN schema_1.base_domain AS NUMERIC(10, 2)
                CONSTRAINT base_domain_check CHECK (VALUE > 0);
            CREATE DOMAIN schema_1.derived_domain AS schema_1.base_domain
                CONSTRAINT derived_domain_check CHECK (VALUE < 100);
            CREATE TABLE foo(
                amount schema_1.derived_domain
            );
			`,
		},
	},
	{
		name: "create a domain whose CHECK calls an immutable function",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.assert_finite_numeric(val NUMERIC)
                RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$
                BEGIN
                    IF val IS NULL OR val = 'NaN'::NUMERIC THEN
                        RAISE EXCEPTION 'SCHEMA_1.ASSERT_FINITE_NUMERIC.NOT_FINITE';
                    END IF;
                    RETURN TRUE;
                END;
                $$;
            CREATE DOMAIN schema_1.finite_numeric AS NUMERIC
                CONSTRAINT finite_numeric_check CHECK (schema_1.assert_finite_numeric(VALUE));
            CREATE TABLE foo(
                amount schema_1.finite_numeric
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:        "drop a domain whose CHECK calls an immutable function, dropping the function too",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.assert_finite_numeric(val NUMERIC)
                RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$
                BEGIN
                    IF val IS NULL OR val = 'NaN'::NUMERIC THEN
                        RAISE EXCEPTION 'SCHEMA_1.ASSERT_FINITE_NUMERIC.NOT_FINITE';
                    END IF;
                    RETURN TRUE;
                END;
                $$;
            CREATE DOMAIN schema_1.finite_numeric AS NUMERIC
                CONSTRAINT finite_numeric_check CHECK (schema_1.assert_finite_numeric(VALUE));
            CREATE TABLE foo(
                amount schema_1.finite_numeric
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE foo();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name: "change the CHECK of a domain that calls an immutable function",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.assert_finite_numeric(val NUMERIC)
                RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$
                BEGIN
                    IF val IS NULL OR val = 'NaN'::NUMERIC THEN
                        RAISE EXCEPTION 'SCHEMA_1.ASSERT_FINITE_NUMERIC.NOT_FINITE';
                    END IF;
                    RETURN TRUE;
                END;
                $$;
            CREATE DOMAIN schema_1.finite_numeric AS NUMERIC
                CONSTRAINT finite_numeric_check CHECK (schema_1.assert_finite_numeric(VALUE));
            CREATE TABLE foo(
                amount schema_1.finite_numeric
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE FUNCTION schema_1.assert_finite_numeric(val NUMERIC)
                RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$
                BEGIN
                    IF val IS NULL OR val = 'NaN'::NUMERIC THEN
                        RAISE EXCEPTION 'SCHEMA_1.ASSERT_FINITE_NUMERIC.NOT_FINITE';
                    END IF;
                    RETURN TRUE;
                END;
                $$;
            CREATE DOMAIN schema_1.finite_numeric AS NUMERIC
                CONSTRAINT finite_numeric_check CHECK (
                    schema_1.assert_finite_numeric(VALUE) AND VALUE >= 0
                );
            CREATE TABLE foo(
                amount schema_1.finite_numeric
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
		},
	},
	{
		name: "create, change and remove a domain comment",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN with_comment AS NUMERIC(10, 2);
            COMMENT ON DOMAIN with_comment IS 'the old comment';
            CREATE DOMAIN losing_comment AS NUMERIC(10, 2);
            COMMENT ON DOMAIN losing_comment IS 'to be removed';
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN with_comment AS NUMERIC(10, 2);
            COMMENT ON DOMAIN with_comment IS 'the new comment';
            CREATE DOMAIN losing_comment AS NUMERIC(10, 2);
            CREATE DOMAIN gaining_comment AS NUMERIC(10, 2);
            COMMENT ON DOMAIN gaining_comment IS 'a brand new comment';
			`,
		},
	},
	{
		name: "create a domain with a collation",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN c_text AS TEXT COLLATE "C"
                CONSTRAINT c_text_check CHECK (VALUE <> '');
            CREATE TABLE foo(
                val c_text
            );
			`,
		},
	},
	{
		name: "create a domain referenced by a composite type attribute",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN purpose_code AS TEXT;
            CREATE TYPE outbound_call AS (
                purpose_code purpose_code,
                attempt_no SMALLINT
            );
			`,
		},
		// The domain must exist before the composite type that is typed with it.
		expectedPlanDDL: []string{
			`CREATE DOMAIN "public"."purpose_code" AS text`,
			`ALTER DOMAIN "public"."purpose_code" OWNER TO "postgres"`,
			"CREATE TYPE \"public\".\"outbound_call\" AS (\n\t\"purpose_code\" purpose_code COLLATE \"pg_catalog\".\"default\",\n\t\"attempt_no\" smallint\n)",
			`ALTER TYPE "public"."outbound_call" OWNER TO "postgres"`,
		},
	},
	{
		name: "drop a composite type before the domain it is typed with",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN purpose_code AS TEXT;
            CREATE TYPE outbound_call AS (
                purpose_code purpose_code,
                attempt_no SMALLINT
            );
			`,
		},
		newSchemaDDL: []string{
			``,
		},
		// The composite type must be dropped before the domain it depends on.
		expectedPlanDDL: []string{
			`DROP TYPE "public"."outbound_call"`,
			`DROP DOMAIN "public"."purpose_code"`,
		},
	},
	{
		name:        "drop a domain a view casts to before dropping the view",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN purpose_code AS TEXT;
            CREATE TABLE some_table(val text);
            CREATE VIEW some_view AS SELECT val::purpose_code AS code FROM some_table;
		`},
		newSchemaDDL: []string{
			``,
		},
	},
	{
		name:        "drop a domain a materialized view casts to before dropping the view",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN purpose_code AS TEXT;
            CREATE TABLE some_table(val text);
            CREATE MATERIALIZED VIEW some_view AS SELECT val::purpose_code AS code FROM some_table;
		`},
		newSchemaDDL: []string{
			``,
		},
	},
	{
		name: "recreate a domain used by a composite type",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN purpose_code AS TEXT;
            CREATE TYPE outbound_call AS (
                purpose_code purpose_code,
                attempt_no SMALLINT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN purpose_code AS VARCHAR(32);
            CREATE TYPE outbound_call AS (
                purpose_code purpose_code,
                attempt_no SMALLINT
            );
			`,
		},
		// The composite type is re-created alongside the domain: its DROP precedes the domain's
		// DROP, and its CREATE follows the domain's CREATE.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
		expectedPlanDDL: []string{
			`DROP TYPE "public"."outbound_call"`,
			`DROP DOMAIN "public"."purpose_code"`,
			`CREATE DOMAIN "public"."purpose_code" AS character varying(32)`,
			`ALTER DOMAIN "public"."purpose_code" OWNER TO "postgres"`,
			"CREATE TYPE \"public\".\"outbound_call\" AS (\n\t\"purpose_code\" purpose_code COLLATE \"pg_catalog\".\"default\",\n\t\"attempt_no\" smallint\n)",
			`ALTER TYPE "public"."outbound_call" OWNER TO "postgres"`,
		},
	},
	{
		// PostgreSQL stores a row IS DISTINCT FROM as a chain of binary ORs nested to the left, and
		// pg_get_constraintdef and pg_get_expr print that chain with every parenthesis; the grammar
		// flattens it back into one OR, so a domain created from the printed text would hold a
		// different constraint or default. A domain has no columns, so an IN list over VALUE becomes an
		// array comparison and only the row comparison nests.
		name: "Create domains whose constraints and defaults compare rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foo();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN shifted AS INT
                CONSTRAINT shifted_check CHECK ((VALUE, VALUE + 1, VALUE + 2) IS DISTINCT FROM (1, 2, 3));
            CREATE DOMAIN flag AS BOOLEAN
                DEFAULT ((1, 2, 3) IS DISTINCT FROM (4, 5, 6));
            CREATE TABLE foo();
			`,
		},
	},
	{
		// A `::regtype` constant in a CHECK is resolved when the domain is created, and PostgreSQL
		// records it against the constraint's pg_constraint entry, not the domain's pg_type entry.
		// The names put the dependent domain first by name.
		name: "create a domain whose CHECK names another domain as a regtype constant",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foo();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN z_referenced_code AS TEXT
                CONSTRAINT z_referenced_code_check CHECK (strpos(VALUE, '.') > 0);
            CREATE DOMAIN a_dependent_code AS TEXT
                CONSTRAINT a_dependent_code_check CHECK (pg_typeof(VALUE) <> 'z_referenced_code'::regtype);
            CREATE TABLE foo();
			`,
		},
	},
	{
		name: "drop a domain whose CHECK names another domain as a regtype constant, and the domain it names",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN z_referenced_code AS TEXT
                CONSTRAINT z_referenced_code_check CHECK (strpos(VALUE, '.') > 0);
            CREATE DOMAIN a_dependent_code AS TEXT
                CONSTRAINT a_dependent_code_check CHECK (pg_typeof(VALUE) <> 'z_referenced_code'::regtype);
            CREATE TABLE foo();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foo();
			`,
		},
	},
	{
		name: "add to an existing domain a CHECK that names a new domain as a regtype constant",
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN a_dependent_code AS TEXT;
            CREATE TABLE foo();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN z_referenced_code AS TEXT
                CONSTRAINT z_referenced_code_check CHECK (strpos(VALUE, '.') > 0);
            CREATE DOMAIN a_dependent_code AS TEXT
                CONSTRAINT a_dependent_code_check CHECK (pg_typeof(VALUE) <> 'z_referenced_code'::regtype);
            CREATE TABLE foo();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
		},
	},
	{
		name: "refuse to re-create a domain check constraint around a function that loses a parameter default",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_above(p INT, threshold INT DEFAULT 0) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT p > threshold $$;

            CREATE DOMAIN positive_int AS INT CONSTRAINT positive_int_check CHECK (is_above(VALUE));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_above(p INT, threshold INT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT p > threshold $$;

            CREATE DOMAIN positive_int AS INT CONSTRAINT positive_int_check CHECK (is_above(VALUE, 0));
			`,
		},
		// Re-adding the constraint would validate every column of the domain, so the plan names the
		// function and the domain instead.
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: "domain \"public\".\"positive_int\"",
	},
	{
		name: "Drop a domain check constraint together with the function it calls",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p INT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                AS $$ SELECT p > 0 $$;

            CREATE DOMAIN positive_int AS INT CONSTRAINT positive_int_check CHECK (is_positive(VALUE));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN positive_int AS INT;
			`,
		},
	},
	{
		name: "Plan from a schema whose domain default names a sequence",
		oldSchemaDDL: []string{
			`
            CREATE SEQUENCE z_number;
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('z_number');
            CREATE TABLE foo(id numbered);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SEQUENCE z_number;
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('z_number');
            CREATE TABLE foo(id numbered, note TEXT);
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foo\" ADD COLUMN \"note\" text COLLATE \"pg_catalog\".\"default\"",
		},
	},
	{
		name: "Create a domain with the sequence that its default and its CHECK name",
		newSchemaDDL: []string{
			`
            CREATE SEQUENCE z_number;
            CREATE SEQUENCE z_other;
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('z_number')
                CONSTRAINT not_the_other CHECK (VALUE <> 'z_other'::regclass::oid::bigint);
            CREATE DOMAIN also_numbered AS numbered;
            CREATE TABLE foo(id also_numbered);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name:        "Drop a domain with the sequence that its default names",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE SEQUENCE a_number;
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('a_number');
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name:        "Drop the default of a domain with the sequence that it names",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE SEQUENCE a_number;
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('a_number');
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN numbered AS BIGINT;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name:        "Drop the default of a domain with the table that owns the sequence that it names",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE a_table(id BIGSERIAL, note TEXT);
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('a_table_id_seq');
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE DOMAIN numbered AS BIGINT;
			`,
		},
	},
	{
		name:        "Drop the default of a domain with the column that owns the sequence that it names",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE a_table(id BIGSERIAL, note TEXT);
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('a_table_id_seq');
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE a_table(note TEXT);
            CREATE DOMAIN numbered AS BIGINT;
			`,
		},
	},
	{
		name:        "Give an existing domain a default that names a new sequence",
		keptOptions: []string{"set-default"},
		oldSchemaDDL: []string{
			`
            CREATE DOMAIN numbered AS BIGINT;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SEQUENCE z_number;
            CREATE DOMAIN numbered AS BIGINT DEFAULT nextval('z_number');
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
}

func TestDomainTestCases(t *testing.T) {
	runTestCases(t, domainAcceptanceTestCases)
}
