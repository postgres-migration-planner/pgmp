package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var compositeTypeAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "no-op",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
		`},
		expectEmptyPlan: true,
	},
	{
		name:         "create composite type",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
		`},
	},
	{
		name: "drop composite type",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
		`},
		newSchemaDDL: []string{},
	},
	{
		name: "drop nested composite types",
		oldSchemaDDL: []string{`
            CREATE TYPE inner_t AS (n int);
            CREATE TYPE outer_t AS (i inner_t, label text);
		`},
		newSchemaDDL: []string{},
	},
	{
		name:         "create composite type with comment",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON TYPE pair IS 'pair of values';
		`},
	},
	{
		name: "add comment to composite type",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON TYPE pair IS 'pair of values';
		`},
	},
	{
		name: "change composite type comment",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON TYPE pair IS 'old';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON TYPE pair IS 'new';
		`},
	},
	{
		name: "remove composite type comment",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON TYPE pair IS 'old';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
		`},
	},
	{
		name:         "create composite type with attribute comments",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON TYPE pair IS 'pair of values';
            COMMENT ON COLUMN pair.a IS 'the first value';
            COMMENT ON COLUMN pair.b IS 'the second value''s label';
		`},
		expectedPlanDDL: []string{
			"CREATE TYPE \"public\".\"pair\" AS (\n\t\"a\" integer,\n\t\"b\" text COLLATE \"pg_catalog\".\"default\"\n)",
			"COMMENT ON TYPE \"public\".\"pair\" IS 'pair of values'",
			"COMMENT ON COLUMN \"public\".\"pair\".\"a\" IS 'the first value'",
			"COMMENT ON COLUMN \"public\".\"pair\".\"b\" IS 'the second value''s label'",
			`ALTER TYPE "public"."pair" OWNER TO "postgres"`,
		},
	},
	{
		name: "add comment to composite type attribute",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON COLUMN pair.b IS 'the second value';
		`},
		expectedPlanDDL: []string{
			"COMMENT ON COLUMN \"public\".\"pair\".\"b\" IS 'the second value'",
		},
	},
	{
		name: "change and remove composite type attribute comments",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON COLUMN pair.a IS 'the first value';
            COMMENT ON COLUMN pair.b IS 'the second value';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON COLUMN pair.a IS 'the leading value';
		`},
		expectedPlanDDL: []string{
			"COMMENT ON COLUMN \"public\".\"pair\".\"a\" IS 'the leading value'",
			"COMMENT ON COLUMN \"public\".\"pair\".\"b\" IS NULL",
		},
	},
	{
		name: "change attribute comment of composite type used by a table column and a function",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE TABLE holder (id int PRIMARY KEY, p pair);
            CREATE FUNCTION first_of(p pair) RETURNS int LANGUAGE sql AS $$ SELECT (p).a $$;
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            COMMENT ON COLUMN pair.a IS 'the first value';
            CREATE TABLE holder (id int PRIMARY KEY, p pair);
            CREATE FUNCTION first_of(p pair) RETURNS int LANGUAGE sql AS $$ SELECT (p).a $$;
		`},
		expectedPlanDDL: []string{
			"COMMENT ON COLUMN \"public\".\"pair\".\"a\" IS 'the first value'",
		},
	},
	{
		name:         "create composite type used by function",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE FUNCTION mk_pair(x int, y text) RETURNS pair LANGUAGE sql AS 'SELECT (x, y)::pair';
		`},
	},
	{
		name:         "create schema-qualified composite type used by plpgsql function",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE SCHEMA app;
            CREATE TYPE app.result AS (status text, reason text);
            CREATE FUNCTION app.resolve() RETURNS app.result LANGUAGE plpgsql AS $$
            DECLARE
                v_result app.result;
            BEGIN
                SELECT ROW('ok', 'ready')::app.result INTO v_result;
                RETURN v_result;
            END
            $$;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:         "create composite types before functions that use them in signatures",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE SCHEMA casino_wager_stats;
            CREATE TYPE casino_wager_stats.peak_source_row AS (
                id bigint,
                round_id bigint
            );
            CREATE TYPE casino_wager_stats.peak_candidate_row AS (
                metric_code text,
                round_id bigint
            );
            CREATE FUNCTION casino_wager_stats.project_peak_candidates(p_peak_sources casino_wager_stats.peak_source_row[])
                RETURNS SETOF casino_wager_stats.peak_candidate_row
                LANGUAGE sql
                STABLE
                AS 'SELECT ''payout''::text AS metric_code, source$.round_id FROM pg_catalog.unnest(p_peak_sources) AS source$';
            CREATE FUNCTION casino_wager_stats.refresh_peaks(p_peak_sources casino_wager_stats.peak_source_row[])
                RETURNS void
                LANGUAGE plpgsql
                AS $$
                DECLARE
                    v_candidates casino_wager_stats.peak_candidate_row[];
                BEGIN
                    SELECT COALESCE(array_agg(candidate$), ARRAY[]::casino_wager_stats.peak_candidate_row[])
                    INTO v_candidates
                    FROM casino_wager_stats.project_peak_candidates(p_peak_sources) candidate$;
                END;
                $$;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
		expectedPlanDDL: []string{
			`CREATE SCHEMA "casino_wager_stats" AUTHORIZATION "postgres"`,
			"CREATE TYPE \"casino_wager_stats\".\"peak_candidate_row\" AS (\n\t\"metric_code\" text COLLATE \"pg_catalog\".\"default\",\n\t\"round_id\" bigint\n)",
			`ALTER TYPE "casino_wager_stats"."peak_candidate_row" OWNER TO "postgres"`,
			"CREATE TYPE \"casino_wager_stats\".\"peak_source_row\" AS (\n\t\"id\" bigint,\n\t\"round_id\" bigint\n)",
			`ALTER TYPE "casino_wager_stats"."peak_source_row" OWNER TO "postgres"`,
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION casino_wager_stats.project_peak_candidates(p_peak_sources casino_wager_stats.peak_source_row[])\n RETURNS SETOF casino_wager_stats.peak_candidate_row\n LANGUAGE sql\n STABLE\nAS $function$SELECT 'payout'::text AS metric_code, source$.round_id FROM pg_catalog.unnest(p_peak_sources) AS source$$function$\n",
			`ALTER FUNCTION "casino_wager_stats"."project_peak_candidates"(p_peak_sources casino_wager_stats.peak_source_row[]) OWNER TO "postgres"`,
			"CREATE OR REPLACE FUNCTION casino_wager_stats.refresh_peaks(p_peak_sources casino_wager_stats.peak_source_row[])\n RETURNS void\n LANGUAGE plpgsql\nAS $function$\n                DECLARE\n                    v_candidates casino_wager_stats.peak_candidate_row[];\n                BEGIN\n                    SELECT COALESCE(array_agg(candidate$), ARRAY[]::casino_wager_stats.peak_candidate_row[])\n                    INTO v_candidates\n                    FROM casino_wager_stats.project_peak_candidates(p_peak_sources) candidate$;\n                END;\n                $function$\n",
			"RESET check_function_bodies",
			`ALTER FUNCTION "casino_wager_stats"."refresh_peaks"(p_peak_sources casino_wager_stats.peak_source_row[]) OWNER TO "postgres"`,
		},
	},
	{
		name: "drop composite type after dropping function that used it",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE FUNCTION mk_pair(x int, y text) RETURNS pair LANGUAGE sql AS 'SELECT (x, y)::pair';
		`},
		newSchemaDDL: []string{},
	},
	{
		name:         "create composite type with attributes that have collation",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TYPE labelled AS (id int, label text COLLATE "C");
		`},
	},
	{
		name:         "create nested composite types (one references the other)",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TYPE inner_t AS (n int);
            CREATE TYPE outer_t AS (i inner_t, label text);
		`},
	},
	// Any other change than attributes added at the end re-creates the type and what uses it.
	{
		name: "alter composite type attrs - cascade through dependent function",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE FUNCTION mk_pair(x int, y text) RETURNS pair LANGUAGE sql AS 'SELECT (x, y)::pair';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b varchar, c boolean);
            CREATE FUNCTION mk_pair(x int, y text, z boolean) RETURNS pair LANGUAGE sql AS 'SELECT (x, y, z)::pair';
		`},
	},
	{
		name: "alter composite type attrs - cascade through dependent procedure",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE PROCEDURE use_pair(p pair) LANGUAGE plpgsql AS $$ BEGIN END $$;
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b varchar, c boolean);
            CREATE PROCEDURE use_pair(p pair) LANGUAGE plpgsql AS $$ BEGIN END $$;
		`},
		// Procedures always carry the untrackable-deps hazard regardless of the
		// underlying composite-type recreation; the tool cannot follow plpgsql
		// body references through pg_depend.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name: "alter composite type attrs - cascade through multiple dependent functions",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE FUNCTION f_a(p pair) RETURNS int LANGUAGE sql AS 'SELECT (p).a';
            CREATE FUNCTION f_b(p pair) RETURNS text LANGUAGE sql AS 'SELECT (p).b';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b varchar, c boolean);
            CREATE FUNCTION f_a(p pair) RETURNS int LANGUAGE sql AS 'SELECT (p).a';
            CREATE FUNCTION f_b(p pair) RETURNS text LANGUAGE sql AS 'SELECT (p).b';
		`},
	},
	{
		name: "alter composite type attrs - cascade through dependent function using array argument",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE FUNCTION f_items(p pair[]) RETURNS int LANGUAGE sql AS 'SELECT pg_catalog.cardinality(p)';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b varchar, c boolean);
            CREATE FUNCTION f_items(p pair[]) RETURNS int LANGUAGE sql AS 'SELECT pg_catalog.cardinality(p)';
		`},
	},
	{
		name: "alter composite type attrs - cascade through dependent composite type and function",
		oldSchemaDDL: []string{`
            CREATE TYPE inner_t AS (n int);
            CREATE TYPE outer_t AS (i inner_t, label text);
            CREATE FUNCTION f_outer(p outer_t) RETURNS int LANGUAGE sql AS 'SELECT ((p).i).n';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE inner_t AS (extra text, n int);
            CREATE TYPE outer_t AS (i inner_t, label text);
            CREATE FUNCTION f_outer(p outer_t) RETURNS int LANGUAGE sql AS 'SELECT ((p).i).n';
		`},
	},
	{
		name: "alter composite type attrs is unsupported when used by a table column",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE TABLE users (id int, attrs pair);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b varchar, c boolean);
            CREATE TABLE users (id int, attrs pair);
		`},
		expectedPlanErrorIs: diff.ErrNotImplemented,
	},
	{
		name: "alter composite type attrs is unsupported when dependent composite type is used by a table column",
		oldSchemaDDL: []string{`
            CREATE TYPE inner_t AS (n int);
            CREATE TYPE outer_t AS (i inner_t, label text);
            CREATE TABLE users (id int, attrs outer_t);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE inner_t AS (extra text, n int);
            CREATE TYPE outer_t AS (i inner_t, label text);
            CREATE TABLE users (id int, attrs outer_t);
		`},
		expectedPlanErrorIs: diff.ErrNotImplemented,
	},
	{
		name: "alter composite type attrs is unsupported when used by a table array column",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE TABLE users (id int, attrs pair[]);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b varchar, c boolean);
            CREATE TABLE users (id int, attrs pair[]);
		`},
		expectedPlanErrorIs: diff.ErrNotImplemented,
	},
	{
		name:         "create composite type with attribute typed by the row type of a newly created table",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_write_outcome AS (artwork artwork, reason text);
		`},
	},
	{
		name:         "create composite type with array attribute typed by the row type of a newly created table",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_batch AS (artworks artwork[], reason text);
		`},
	},
	{
		name:         "create two composite types each with an attribute typed by the row type of its own new table",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE posting (id bigint, amount numeric);
            CREATE TABLE allocation (posting_id bigint, amount numeric);
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE booked_posting AS (posting posting, allocations allocation[]);
            CREATE TYPE artwork_write_outcome AS (artwork artwork, reason text);
            CREATE FUNCTION book(p_amount numeric) RETURNS booked_posting
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT ROW (ROW (1, p_amount)::posting, ARRAY []::allocation[])::booked_posting;
                END;
            CREATE FUNCTION amount_outside(p booked_posting) RETURNS numeric
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT (p.posting).amount;
                END;
		`},
	},
	{
		name:         "create a table whose check names a composite type created after another table, while another type uses the table's row type",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE y (id bigint);
            CREATE TYPE flag AS (yy y, v int);
            CREATE TABLE x (id bigint, CHECK ((NULL::flag) IS NULL));
            CREATE TYPE x_wrap AS (xx x, yy y);
		`},
	},
	{
		name:         "create a table whose column default names a composite type created after another table, while another type uses the table's row type",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE y (id bigint);
            CREATE TYPE flag AS (yy y, v int);
            CREATE TABLE x (id bigint, ok boolean DEFAULT ((NULL::flag) IS NULL));
            CREATE TYPE x_wrap AS (xx x, yy y);
		`},
	},
	{
		name:         "create a table whose index and policy name a composite type created after another table, while another type uses the table's row type",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE y (id bigint);
            CREATE TYPE flag AS (yy y, v int);
            CREATE TABLE x (id bigint);
            CREATE INDEX x_flag_idx ON x ((id > 0 OR (NULL::flag) IS NULL));
            ALTER TABLE x ENABLE ROW LEVEL SECURITY;
            CREATE POLICY x_flag_policy ON x USING ((NULL::flag) IS NULL);
            CREATE TYPE x_wrap AS (xx x, yy y);
		`},
	},
	{
		name: "add a check naming a new composite type to an existing table whose row type another type uses",
		oldSchemaDDL: []string{`
            CREATE TABLE y (id bigint);
            CREATE TABLE x (id bigint);
            CREATE TYPE x_wrap AS (xx x, yy y);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE y (id bigint);
            CREATE TYPE flag AS (yy y, v int);
            CREATE TABLE x (id bigint, CHECK ((NULL::flag) IS NULL));
            CREATE TYPE x_wrap AS (xx x, yy y);
		`},
	},
	{
		name:         "create composite type with attribute typed by the row type of a new view that reads a new table",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE t (id bigint);
            CREATE VIEW v AS SELECT id FROM t;
            CREATE TYPE w AS (vv v);
		`},
	},
	{
		name:         "create composite type over the row type of a new table whose column default calls a function reading another new table",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE t (id bigint);
            CREATE FUNCTION next_id() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT coalesce(max(id), 0) + 1 FROM t;
                END;
            CREATE TABLE x (id bigint DEFAULT next_id());
            CREATE TYPE w AS (xx x);
		`},
	},
	{
		name: "create composite type with attribute typed by the row type of an existing table",
		oldSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_write_outcome AS (artwork artwork, reason text);
		`},
	},
	{
		name:        "drop composite type before dropping the table whose row type it uses",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_write_outcome AS (artwork artwork, reason text);
		`},
		newSchemaDDL: []string{},
	},
	{
		name: "add attribute typed by the row type of a newly created table to an existing composite type",
		oldSchemaDDL: []string{`
            CREATE TYPE artwork_write_outcome AS (reason text);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_write_outcome AS (reason text, artwork artwork);
		`},
	},
	{
		name: "add attribute typed by the row type of an existing table to an existing composite type",
		oldSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_write_outcome AS (reason text);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_write_outcome AS (reason text, artwork artwork);
		`},
	},
	{
		name:        "remove attribute typed by a table's row type while dropping the table",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE artwork (id bigint, title text);
            CREATE TYPE artwork_write_outcome AS (reason text, artwork artwork);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE artwork_write_outcome AS (reason text);
		`},
	},
	{
		name:         "create table whose column uses a composite type created in the same plan",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE TABLE holder (id int, p pair);
		`},
	},
	{
		name:         "create table whose check constraint casts to a composite type its columns do not use",
		oldSchemaDDL: []string{},
		newSchemaDDL: []string{`
            CREATE TABLE z_u (id bigint);
            CREATE TYPE pair AS (u z_u);
            CREATE TABLE a_holder (
                x integer,
                CONSTRAINT pair_is_null CHECK (NULL::pair IS NULL)
            );
		`},
	},
	{
		name: "recreate composite type with a field of a new nested composite type while a consumer function exists",
		oldSchemaDDL: []string{`
            CREATE TYPE hero_input AS (
                extent_left double precision,
                silhouette_mirror_symmetry double precision,
                is_bottom_cut_flat boolean
            );
            CREATE FUNCTION use_hero(p hero_input) RETURNS double precision
                LANGUAGE sql AS 'SELECT 1.0';
            CREATE FUNCTION unrelated() RETURNS integer
                LANGUAGE sql AS 'SELECT 1';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE inner_input AS (value boolean);
            CREATE TYPE silhouette_input AS (nested inner_input, label text);
            CREATE TYPE hero_input AS (
                extent_left double precision,
                silhouette silhouette_input
            );
            CREATE FUNCTION use_hero(p hero_input) RETURNS boolean
                LANGUAGE sql AS 'SELECT true';
            CREATE FUNCTION use_silhouette(p silhouette_input) RETURNS boolean
                LANGUAGE sql AS 'SELECT true';
            CREATE FUNCTION unrelated() RETURNS integer
                LANGUAGE sql AS 'SELECT 1';
		`},
	},
	{
		name: "create a table that uses an existing composite type",
		oldSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
            CREATE TABLE shape (id integer, center point_input NOT NULL);
		`},
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"shape\" (\n\t\"id\" integer,\n\t\"center\" point_input NOT NULL\n)",
			"ALTER TABLE \"public\".\"shape\" OWNER TO \"postgres\"",
		},
	},
	{
		name: "add a column that uses an array of an existing composite type",
		oldSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
            CREATE TABLE shape (id integer);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
            CREATE TABLE shape (id integer, points point_input[]);
		`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"shape\" ADD COLUMN \"points\" point_input[]",
		},
	},
	{
		name: "drop a table that uses a composite type that stays",
		oldSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
            CREATE TABLE shape (id integer, center point_input);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
		`},
		keptOptions: []string{"drop"},
		expectedPlanDDL: []string{
			"DROP TABLE \"public\".\"shape\"",
		},
	},
	{
		name: "drop a column that uses an array of a composite type that stays",
		oldSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
            CREATE TABLE shape (id integer, points point_input[]);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
            CREATE TABLE shape (id integer);
		`},
		keptOptions: []string{"drop"},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"shape\" DROP COLUMN \"points\"",
		},
	},
	{
		name: "alter composite type attrs is unsupported when the only table that uses the type is dropped",
		oldSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y integer);
            CREATE TABLE shape (id integer, center point_input);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE point_input AS (x integer, y bigint);
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: "changing attributes of composite type",
	},
	{
		name: "add attributes at the end of a composite type that a table, an array, a view, a routine and another type use",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE TYPE outer_pair AS (p pair, label text);
            CREATE TABLE users (id int, attrs pair, more pair[], nested outer_pair, CHECK ((attrs).a > 0));
            CREATE INDEX users_a ON users (((attrs).a));
            CREATE VIEW user_attrs AS SELECT id, attrs FROM users;
            CREATE FUNCTION first_of(p pair) RETURNS int LANGUAGE sql AS 'SELECT (p).a';
            CREATE PROCEDURE use_pair(p pair) LANGUAGE plpgsql AS $$ BEGIN END $$;
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text, c boolean, "D" numeric(10,2), e text COLLATE "C");
            COMMENT ON COLUMN pair."D" IS 'the fourth';
            CREATE TYPE outer_pair AS (p pair, label text);
            CREATE TABLE users (id int, attrs pair, more pair[], nested outer_pair, CHECK ((attrs).a > 0));
            CREATE INDEX users_a ON users (((attrs).a));
            CREATE VIEW user_attrs AS SELECT id, attrs FROM users;
            CREATE FUNCTION first_of(p pair) RETURNS int LANGUAGE sql AS 'SELECT (p).a';
            CREATE PROCEDURE use_pair(p pair) LANGUAGE plpgsql AS $$ BEGIN END $$;
		`},
		expectedPlanDDL: []string{
			`ALTER TYPE "public"."pair" ADD ATTRIBUTE "c" boolean, ADD ATTRIBUTE "D" numeric(10,2), ADD ATTRIBUTE "e" text COLLATE "pg_catalog"."C"`,
			`COMMENT ON COLUMN "public"."pair"."D" IS 'the fourth'`,
		},
	},
	{
		name: "add an attribute that a view, a routine, a check and a new column read, and whose type is created with it",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int);
            CREATE TABLE users (id int, attrs pair);
            CREATE VIEW a_view AS SELECT id FROM users;
            CREATE MATERIALIZED VIEW a_stored_view AS SELECT id FROM users;
            CREATE FUNCTION last_of(p pair) RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT (p).a; END;
		`},
		newSchemaDDL: []string{`
            CREATE TYPE mood AS ENUM ('good', 'bad');
            CREATE TYPE inner_t AS (n int);
            CREATE DOMAIN positive AS int CHECK (VALUE > 0);
            CREATE TABLE a_new_table (id int);
            CREATE TYPE pair AS (a int, b inner_t, c positive, d a_new_table, e mood);
            CREATE TABLE users (id int, attrs pair, added pair, CONSTRAINT c_is_set CHECK ((attrs).c IS NOT NULL));
            CREATE VIEW a_view AS SELECT id, ((attrs).b).n AS n, (attrs).c AS c FROM users;
            COMMENT ON VIEW a_view IS 'reads the new attributes';
            COMMENT ON COLUMN a_view.n IS 'the first';
            COMMENT ON COLUMN a_view.c IS 'the second';
            CREATE MATERIALIZED VIEW a_stored_view AS SELECT id, (attrs).c AS c FROM users;
            CREATE FUNCTION last_of(p pair) RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT (p).c; END;
		`},
	},
	{
		name: "add an attribute at the end of a composite type and insert one into another that uses it",
		oldSchemaDDL: []string{`
            CREATE TYPE inner_t AS (n int);
            CREATE TYPE outer_t AS (i inner_t, label text);
            CREATE FUNCTION f_outer(p outer_t) RETURNS int LANGUAGE sql AS 'SELECT ((p).i).n';
		`},
		newSchemaDDL: []string{`
            CREATE TYPE inner_t AS (n int, m int);
            CREATE TYPE outer_t AS (i inner_t, inserted int, label text);
            CREATE FUNCTION f_outer(p outer_t) RETURNS int LANGUAGE sql AS 'SELECT ((p).i).m';
		`},
	},
	{
		name: "insert an attribute into a composite type used by a table is unsupported",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE TABLE users (id int, attrs pair);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, c boolean, b text);
            CREATE TABLE users (id int, attrs pair);
		`},
		expectedPlanErrorIs: diff.ErrNotImplemented,
	},
	{
		name: "remove the last attribute of a composite type used by a table is unsupported",
		oldSchemaDDL: []string{`
            CREATE TYPE pair AS (a int, b text);
            CREATE TABLE users (id int, attrs pair);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE pair AS (a int);
            CREATE TABLE users (id int, attrs pair);
		`},
		expectedPlanErrorIs: diff.ErrNotImplemented,
	},
}

// TestAppendedAttributeOnRows adds an attribute to the type of a column that holds values.
func TestAppendedAttributeOnRows(t *testing.T) {
	pool := migrateRows(t,
		[]string{`CREATE TYPE pair AS (a int, b text); CREATE TABLE users (id int, attrs pair);`, `INSERT INTO users VALUES (1, (7, 'seven'));`},
		[]string{`CREATE TYPE pair AS (a int, b text, c boolean); CREATE TABLE users (id int, attrs pair);`},
	)
	var value string
	require.NoError(t, pool.QueryRow("SELECT attrs::text FROM users").Scan(&value))
	assert.Equal(t, "(7,seven,)", value)
}

func TestCompositeTypeTestCases(t *testing.T) {
	runTestCases(t, compositeTypeAcceptanceTestCases)
}
