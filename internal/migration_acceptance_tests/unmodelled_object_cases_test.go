package migration_acceptance_tests

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/stretchr/testify/require"
)

// unmodelledObjectsBaseDDL is what the statements of unmodelledObjects apply to.
const unmodelledObjectsBaseDDL = `
    CREATE TABLE foobar(id INT PRIMARY KEY, bar TEXT, amount INT);
    CREATE TABLE child(id INT, foobar_id INT CONSTRAINT child_foobar_fkey REFERENCES foobar(id));
    CREATE VIEW foobar_view AS SELECT id, bar FROM foobar;
    CREATE MATERIALIZED VIEW foobar_materialized AS SELECT id, bar FROM foobar;
    CREATE INDEX bar_idx ON foobar (lower(bar));
    CREATE DOMAIN positive AS INT CONSTRAINT is_positive CHECK (VALUE > 0);
    CREATE FUNCTION on_ddl() RETURNS event_trigger LANGUAGE plpgsql AS 'BEGIN END';
    CREATE FUNCTION add_up(INT, INT) RETURNS INT LANGUAGE sql IMMUTABLE AS 'SELECT $1 + $2';
    CREATE FUNCTION on_row() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
    CREATE CONSTRAINT TRIGGER watch_rows AFTER INSERT ON foobar FOR EACH ROW EXECUTE FUNCTION on_row();
    CREATE SCHEMA other;
`

// unmodelledObjects are objects, and properties of objects, the schema model does not hold.
var unmodelledObjects = []struct {
	// name is how the plan names the object when it refuses to change it.
	name string
	// baseDDL is what ddl needs besides unmodelledObjectsBaseDDL.
	baseDDL          string
	ddl              string
	roles            []string
	minServerVersion int
	// isUsedByModelled is whether something the model holds needs the object. Validation rebuilds the
	// schema without the object and so cannot run.
	isUsedByModelled bool
}{
	{
		name:             `NOT ENFORCED constraint "amount_check" on table "public"."foobar"`,
		ddl:              `ALTER TABLE foobar ADD CONSTRAINT amount_check CHECK (amount > 0) NOT ENFORCED;`,
		minServerVersion: 180000,
	},
	{
		name: `storage of column "bar" of table "public"."foobar"`,
		ddl:  `ALTER TABLE foobar ALTER COLUMN bar SET STORAGE EXTERNAL;`,
	},
	{
		name: `storage of column "bar" of materialized view "public"."foobar_materialized"`,
		ddl:  `ALTER MATERIALIZED VIEW foobar_materialized ALTER COLUMN bar SET STORAGE EXTERNAL;`,
	},
	{
		name: `compression of column "bar" of table "public"."foobar"`,
		ddl:  `ALTER TABLE foobar ALTER COLUMN bar SET COMPRESSION pglz;`,
	},
	{
		name: `statistics target of column "bar" of table "public"."foobar"`,
		ddl:  `ALTER TABLE foobar ALTER COLUMN bar SET STATISTICS 500;`,
	},
	{
		name: `statistics target of column "lower" of index "public"."bar_idx"`,
		ddl:  `ALTER INDEX bar_idx ALTER COLUMN 1 SET STATISTICS 500;`,
	},
	{
		name: `options of column "amount" of table "public"."foobar"`,
		ddl:  `ALTER TABLE foobar ALTER COLUMN amount SET (n_distinct = 5);`,
	},
	{
		name: `rule "keep_rows" on table "public"."foobar"`,
		ddl:  `CREATE RULE keep_rows AS ON DELETE TO foobar DO INSTEAD NOTHING;`,
	},
	{
		name: `aggregate "public"."total"(integer)`,
		ddl:  `CREATE AGGREGATE total(INT) (SFUNC = add_up, STYPE = INT, INITCOND = '0');`,
	},
	{
		name: `default of column "bar" of view "public"."foobar_view"`,
		ddl:  `ALTER VIEW foobar_view ALTER COLUMN bar SET DEFAULT 'some default';`,
	},
	{
		name: `comment on constraint "is_positive" on domain "public"."positive"`,
		ddl:  `COMMENT ON CONSTRAINT is_positive ON DOMAIN positive IS 'some comment';`,
	},
	{
		name:             `NOT VALID NOT NULL of column "bar" of table "public"."foobar"`,
		ddl:              `ALTER TABLE foobar ADD CONSTRAINT bar_not_null NOT NULL bar NOT VALID;`,
		minServerVersion: 180000,
	},
	{
		name: `disabled triggers of constraint "child_foobar_fkey" on table "public"."child"`,
		ddl:  `ALTER TABLE child DISABLE TRIGGER ALL;`,
	},
	{
		name:  `privileges of column "bar" of view "public"."foobar_view"`,
		ddl:   `GRANT SELECT (bar) ON foobar_view TO reader;`,
		roles: []string{"reader"},
	},
	{
		name: `privileges revoked from the owner of table "public"."foobar"`,
		ddl:  `REVOKE TRUNCATE ON foobar FROM CURRENT_USER;`,
	},
	{
		name: `privileges revoked from the owner of function "public"."add_up"(integer, integer)`,
		ddl:  `REVOKE EXECUTE ON FUNCTION add_up FROM CURRENT_USER;`,
	},
	{
		name: `TOAST storage parameters of table "public"."foobar"`,
		ddl:  `ALTER TABLE foobar SET (toast.autovacuum_enabled = false);`,
	},
	{
		name: `CLUSTER mark of index "public"."foobar_pkey"`,
		ddl:  `ALTER TABLE foobar CLUSTER ON foobar_pkey;`,
	},
	{
		name: `publication "news"`,
		ddl:  `CREATE PUBLICATION news;`,
	},
	{
		name: `table "public"."foobar" in publication "news"`,
		ddl:  `CREATE PUBLICATION news FOR TABLE foobar;`,
	},
	{
		name:             `schema "other" in publication "news"`,
		ddl:              `CREATE PUBLICATION news FOR TABLES IN SCHEMA other;`,
		minServerVersion: 150000,
	},
	{
		name: `event trigger "watch_ddl"`,
		ddl:  `CREATE EVENT TRIGGER watch_ddl ON ddl_command_end EXECUTE FUNCTION on_ddl();`,
	},
	{
		name: `range type "public"."span"`,
		ddl:  `CREATE TYPE span AS RANGE (SUBTYPE = INT);`,
	},
	{
		name: `collation "public"."plain"`,
		ddl:  `CREATE COLLATION plain FROM "C";`,
	},
	{
		name: `operator "public".=== (integer, integer)`,
		ddl:  `CREATE OPERATOR === (LEFTARG = INT, RIGHTARG = INT, FUNCTION = int4eq);`,
	},
	{
		name: `operator class "public"."int_ops" using btree`,
		ddl: `CREATE OPERATOR CLASS int_ops FOR TYPE INT USING btree AS
			OPERATOR 1 <, OPERATOR 2 <=, OPERATOR 3 =, OPERATOR 4 >=, OPERATOR 5 >, FUNCTION 1 btint4cmp(INT, INT);`,
	},
	{
		name: `text search configuration "public"."words"`,
		ddl:  `CREATE TEXT SEARCH CONFIGURATION words (COPY = simple);`,
	},
	{
		name: `cast from positive to json`,
		ddl:  `CREATE CAST (positive AS JSON) WITH INOUT;`,
	},
	{
		name: `foreign table "public"."remote"`,
		ddl: `CREATE EXTENSION postgres_fdw;
            CREATE SERVER elsewhere FOREIGN DATA WRAPPER postgres_fdw;
			CREATE FOREIGN TABLE remote(id INT) SERVER elsewhere;`,
	},
	{
		name: `user mapping for postgres on foreign server "elsewhere"`,
		ddl: `CREATE EXTENSION postgres_fdw;
            CREATE SERVER elsewhere FOREIGN DATA WRAPPER postgres_fdw;
			CREATE USER MAPPING FOR postgres SERVER elsewhere OPTIONS (password 'secret');`,
	},
	{
		name: `foreign-data wrapper "remote_wrapper"`,
		ddl:  `CREATE FOREIGN DATA WRAPPER remote_wrapper;`,
	},
	{
		name: `foreign server "elsewhere"`,
		ddl:  `CREATE FOREIGN DATA WRAPPER remote_wrapper; CREATE SERVER elsewhere FOREIGN DATA WRAPPER remote_wrapper;`,
	},
	{
		name:             `NO INHERIT NOT NULL of column "bar" of table "public"."foobar"`,
		ddl:              `ALTER TABLE foobar ADD CONSTRAINT bar_not_null NOT NULL bar NO INHERIT;`,
		minServerVersion: 180000,
	},
	{
		name:             `comment on constraint "foobar_id_not_null" on table "public"."foobar"`,
		ddl:              `COMMENT ON CONSTRAINT foobar_id_not_null ON foobar IS 'some comment';`,
		minServerVersion: 180000,
	},
	{
		name: `comment on constraint "watch_rows" on table "public"."foobar"`,
		ddl:  `COMMENT ON CONSTRAINT watch_rows ON foobar IS 'some comment';`,
	},
	{
		name: `tablespace of table "public"."foobar"`,
		ddl:  `ALTER TABLE foobar SET TABLESPACE somewhere;`,
	},
	{
		name: `access method "other_heap"`,
		ddl:  `CREATE ACCESS METHOD other_heap TYPE TABLE HANDLER heap_tableam_handler;`,
	},
	{
		name:             `access method of table "public"."foobar"`,
		baseDDL:          `CREATE ACCESS METHOD other_heap TYPE TABLE HANDLER heap_tableam_handler;`,
		ddl:              `ALTER TABLE foobar SET ACCESS METHOD other_heap;`,
		minServerVersion: 150000,
	},
	{
		name:             `composite type of table "public"."typed"`,
		baseDDL:          `CREATE TYPE row_of_typed AS (id INT); CREATE TABLE typed(id INT);`,
		ddl:              `ALTER TABLE typed OF row_of_typed;`,
		isUsedByModelled: true,
	},
	{
		name: `window function "public"."place"()`,
		ddl:  `CREATE FUNCTION place() RETURNS BIGINT LANGUAGE internal WINDOW AS 'window_rank';`,
	},
	{
		name: `shell type "public"."later"`,
		ddl:  `CREATE TYPE later;`,
	},
	{
		name: `base type "public"."label"`,
		baseDDL: `CREATE TYPE label;
            CREATE FUNCTION label_in(CSTRING) RETURNS label LANGUAGE internal IMMUTABLE STRICT AS 'textin';
			CREATE FUNCTION label_out(label) RETURNS CSTRING LANGUAGE internal IMMUTABLE STRICT AS 'textout';`,
		ddl:              `CREATE TYPE label (INPUT = label_in, OUTPUT = label_out, LIKE = TEXT);`,
		isUsedByModelled: true,
	},
	{
		name: `operator family "public"."int_family" using btree`,
		ddl:  `CREATE OPERATOR FAMILY int_family USING btree;`,
	},
	{
		name: `conversion "public"."to_latin"`,
		ddl:  `CREATE CONVERSION to_latin FOR 'UTF8' TO 'LATIN1' FROM utf8_to_iso8859_1;`,
	},
	{
		name: `text search dictionary "public"."plain_words"`,
		ddl:  `CREATE TEXT SEARCH DICTIONARY plain_words (TEMPLATE = simple);`,
	},
	{
		name: `text search parser "public"."split"`,
		ddl: `CREATE TEXT SEARCH PARSER split
			(START = prsd_start, GETTOKEN = prsd_nexttoken, END = prsd_end, LEXTYPES = prsd_lextype);`,
	},
	{
		name: `text search template "public"."as_is"`,
		ddl:  `CREATE TEXT SEARCH TEMPLATE as_is (LEXIZE = dsimple_lexize);`,
	},
	{
		name: `language "other_language"`,
		ddl:  `CREATE LANGUAGE other_language HANDLER plpgsql_call_handler;`,
	},
	{
		name: `transform for integer language "sql"`,
		baseDDL: `CREATE FUNCTION int_from_sql(INTERNAL) RETURNS INTERNAL
			LANGUAGE internal IMMUTABLE STRICT AS 'varchar_support';`,
		ddl: `CREATE TRANSFORM FOR INT LANGUAGE sql (FROM SQL WITH FUNCTION int_from_sql(INTERNAL));`,
	},
	{
		name: `extension "fuzzystrmatch" in schema "pg_catalog"`,
		ddl:  `CREATE EXTENSION fuzzystrmatch SCHEMA pg_catalog;`,
	},
	{
		name: `dependency of function public.add_up(integer,integer) on extension "btree_gist"`,
		ddl:  `CREATE EXTENSION btree_gist; ALTER FUNCTION add_up DEPENDS ON EXTENSION btree_gist;`,
	},
	{
		// No provider ships with PostgreSQL, and SECURITY LABEL needs one.
		name: `security label of provider "labels" on table public.foobar`,
		ddl:  `INSERT INTO pg_catalog.pg_seclabel VALUES ('foobar'::REGCLASS, 'pg_class'::REGCLASS, 0, 'labels', 'secret');`,
	},
	{
		name: `privileges of function pg_catalog.pg_sleep(double precision)`,
		ddl:  `REVOKE EXECUTE ON FUNCTION pg_catalog.pg_sleep(DOUBLE PRECISION) FROM PUBLIC;`,
	},
	{
		name: `privileges of function pg_catalog.pg_read_file(pg_catalog.text)`,
		ddl:  `GRANT EXECUTE ON FUNCTION pg_catalog.pg_read_file(TEXT) TO PUBLIC;`,
	},
	{
		name: `privileges of view pg_catalog.pg_stat_activity`,
		ddl:  `REVOKE SELECT ON pg_catalog.pg_stat_activity FROM PUBLIC;`,
	},
	{
		name: `privileges of table column pg_catalog.pg_authid.rolname`,
		ddl:  `GRANT SELECT (rolname) ON pg_catalog.pg_authid TO PUBLIC;`,
	},
	{
		name: `privileges of language plpgsql of extension "plpgsql"`,
		ddl:  `REVOKE USAGE ON LANGUAGE plpgsql FROM PUBLIC;`,
	},
}

func TestUnmodelledObjects(t *testing.T) {
	version := serverVersion(t)
	rootDB, err := sql.Open("pgx", pgEngine.GetPostgresDatabaseDSN())
	require.NoError(t, err)
	defer rootDB.Close()
	_, err = rootDB.Exec(fmt.Sprintf("CREATE TABLESPACE somewhere LOCATION '%s'", t.TempDir()))
	require.NoError(t, err)

	var cases []acceptanceTestCase
	for _, object := range unmodelledObjects {
		if version < object.minServerVersion {
			continue
		}
		var aroundOpts []diff.PlanOpt
		if object.isUsedByModelled {
			aroundOpts = append(aroundOpts, diff.WithDoNotValidatePlan())
		}
		without := []string{unmodelledObjectsBaseDDL + object.baseDDL}
		with := []string{unmodelledObjectsBaseDDL + object.baseDDL, object.ddl}
		cases = append(cases,
			acceptanceTestCase{
				name:                      "Refuse to add " + object.name,
				roles:                     object.roles,
				oldSchemaDDL:              without,
				newSchemaDDL:              with,
				expectedPlanErrorIs:       diff.ErrNotImplemented,
				expectedPlanErrorContains: object.name + ": the target has it and ",
			},
			acceptanceTestCase{
				name:                      "Refuse to remove " + object.name,
				roles:                     object.roles,
				oldSchemaDDL:              with,
				newSchemaDDL:              without,
				expectedPlanErrorIs:       diff.ErrNotImplemented,
				expectedPlanErrorContains: object.name + ": the current schema has it and the target does not",
			},
			acceptanceTestCase{
				name:         "Plan around " + object.name,
				roles:        object.roles,
				planOpts:     aroundOpts,
				oldSchemaDDL: with,
				newSchemaDDL: append(with, `CREATE SEQUENCE added;`),
				expectedHazardTypes: []diff.MigrationHazardType{
					diff.MigrationHazardTypeHasUntrackableDependencies,
				},
			},
		)
	}
	runTestCases(t, cases)
}

// unmodelledObjectCases are the plans that reach an unmodelled object through a modelled one.
var unmodelledObjectCases = []acceptanceTestCase{
	{
		name:                      "Refuse a changed property",
		oldSchemaDDL:              []string{`CREATE TABLE foobar(id INT); ALTER TABLE foobar ALTER COLUMN id SET STATISTICS 5;`},
		newSchemaDDL:              []string{`CREATE TABLE foobar(id INT); ALTER TABLE foobar ALTER COLUMN id SET STATISTICS 6;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `statistics target of column "id" of table "public"."foobar": its definition is not the same in the current schema and in the target`,
	},
	{
		name: "Name what differs in a definition and none of its values",
		oldSchemaDDL: []string{`
            CREATE FOREIGN DATA WRAPPER remote_wrapper;
            CREATE SERVER elsewhere VERSION '1' FOREIGN DATA WRAPPER remote_wrapper OPTIONS (password 'old');
		`},
		newSchemaDDL: []string{`
            CREATE FOREIGN DATA WRAPPER remote_wrapper;
            CREATE SERVER elsewhere VERSION '2' FOREIGN DATA WRAPPER remote_wrapper OPTIONS (password 'new');
            COMMENT ON SERVER elsewhere IS 'some comment';
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `foreign server "elsewhere": its comment, options, version is not the same in the current schema`,
	},
	{
		name:                      "Say how to add a property to a column the plan adds",
		oldSchemaDDL:              []string{`CREATE TABLE foobar(id INT);`},
		newSchemaDDL:              []string{`CREATE TABLE foobar(id INT, bar TEXT); ALTER TABLE foobar ALTER COLUMN bar SET STORAGE PLAIN;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `the plan creates column "bar" of "public"."foobar" without it. Leave it out of the target, apply the plan`,
	},
	{
		name:         "Refuse a privilege revoked on an extension's function",
		oldSchemaDDL: []string{`CREATE EXTENSION btree_gist;`},
		newSchemaDDL: []string{`
            CREATE EXTENSION btree_gist;
            REVOKE EXECUTE ON FUNCTION gbt_int4_compress(INTERNAL) FROM PUBLIC;
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `privileges of function public.gbt_int4_compress(pg_catalog.internal) of extension "btree_gist"`,
	},
	{
		name:         "Drop an extension with the privileges changed on its function",
		keptOptions:  []string{"drop"},
		oldSchemaDDL: []string{`CREATE EXTENSION btree_gist; REVOKE EXECUTE ON FUNCTION gbt_int4_compress(INTERNAL) FROM PUBLIC;`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:         "A privilege revoked and granted again is what PostgreSQL ships",
		oldSchemaDDL: []string{`SELECT 1;`},
		newSchemaDDL: []string{`
            REVOKE EXECUTE ON FUNCTION pg_catalog.pg_sleep(DOUBLE PRECISION) FROM PUBLIC;
            GRANT EXECUTE ON FUNCTION pg_catalog.pg_sleep(DOUBLE PRECISION) TO PUBLIC;
		`},
		expectEmptyPlan: true,
	},
	{
		name:                      "Refuse a new table with a property the plan cannot give it",
		newSchemaDDL:              []string{`CREATE TABLE foobar(bar TEXT); ALTER TABLE foobar ALTER COLUMN bar SET STORAGE PLAIN;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `storage of column "bar" of table "public"."foobar": the target has it`,
	},
	{
		name:        "Drop a table with everything the model does not hold of it",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar TEXT);
            ALTER TABLE foobar ALTER COLUMN bar SET STORAGE EXTERNAL;
            CREATE RULE keep_rows AS ON DELETE TO foobar DO INSTEAD NOTHING;
            CREATE PUBLICATION news;
            ALTER PUBLICATION news ADD TABLE foobar;
		`},
		newSchemaDDL:    []string{`CREATE PUBLICATION news;`},
		expectedPlanDDL: []string{`DROP TABLE "public"."foobar"`},
	},
	{
		name:        "Drop a column with everything the model does not hold of it",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar TEXT);
            ALTER TABLE foobar ALTER COLUMN bar SET STORAGE EXTERNAL, ALTER COLUMN bar SET STATISTICS 5;
		`},
		newSchemaDDL:    []string{`CREATE TABLE foobar(id INT);`},
		expectedPlanDDL: []string{`ALTER TABLE "public"."foobar" DROP COLUMN "bar"`},
	},
	{
		name: "Refuse to re-create a view that would lose a column's default",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar TEXT);
            CREATE VIEW foobar_view AS SELECT id, bar FROM foobar;
            ALTER VIEW foobar_view ALTER COLUMN id SET DEFAULT 1;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar TEXT);
            CREATE VIEW foobar_view AS SELECT id FROM foobar;
            ALTER VIEW foobar_view ALTER COLUMN id SET DEFAULT 1;
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `default of column "id" of view "public"."foobar_view": the plan would lose it when it re-creates`,
	},
	{
		name: "Keep the default of a view that is replaced in place",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar TEXT);
            CREATE VIEW foobar_view AS SELECT id FROM foobar;
            ALTER VIEW foobar_view ALTER COLUMN id SET DEFAULT 1;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar TEXT);
            CREATE VIEW foobar_view AS SELECT id, bar FROM foobar;
            ALTER VIEW foobar_view ALTER COLUMN id SET DEFAULT 1;
		`},
	},
	{
		name: "Refuse a type change that would reset a column's storage",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(bar VARCHAR(5));
            ALTER TABLE foobar ALTER COLUMN bar SET STORAGE EXTERNAL;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(bar TEXT);
            ALTER TABLE foobar ALTER COLUMN bar SET STORAGE EXTERNAL;
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `storage of column "bar" of table "public"."foobar": the plan would lose it`,
	},
	{
		name: "Keep a column's statistics target and options through a type change",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(bar VARCHAR(5));
            ALTER TABLE foobar ALTER COLUMN bar SET STATISTICS 5, ALTER COLUMN bar SET (n_distinct = 5);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(bar TEXT);
            ALTER TABLE foobar ALTER COLUMN bar SET STATISTICS 5, ALTER COLUMN bar SET (n_distinct = 5);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name: "Refuse to re-create a domain's constraint that carries a comment",
		oldSchemaDDL: []string{`
            CREATE DOMAIN positive AS INT CONSTRAINT is_positive CHECK (VALUE > 0);
            COMMENT ON CONSTRAINT is_positive ON DOMAIN positive IS 'some comment';
		`},
		newSchemaDDL: []string{`
            CREATE DOMAIN positive AS INT CONSTRAINT is_positive CHECK (VALUE >= 0);
            COMMENT ON CONSTRAINT is_positive ON DOMAIN positive IS 'some comment';
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `comment on constraint "is_positive" on domain "public"."positive": the plan would lose it`,
	},
	{
		name: "Refuse to drop a function that an aggregate uses",
		oldSchemaDDL: []string{`
            CREATE FUNCTION add_up(a INT, b INT) RETURNS INT LANGUAGE sql AS 'SELECT $1 + $2';
            CREATE AGGREGATE total(INT) (SFUNC = add_up, STYPE = INT);
		`},
		newSchemaDDL: []string{`
            CREATE FUNCTION add_other(a INT, b INT) RETURNS INT LANGUAGE sql AS 'SELECT $1 + $2';
            CREATE AGGREGATE total(INT) (SFUNC = add_other, STYPE = INT);
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `aggregate "public"."total"(integer): it uses function "public"."add_up"(a integer, b integer), which the plan drops`,
	},
	{
		name: "Refuse to drop a column that a rule reads",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar INT);
            CREATE RULE keep_rows AS ON DELETE TO foobar WHERE old.bar > 0 DO INSTEAD NOTHING;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT);
            CREATE RULE keep_rows AS ON DELETE TO foobar DO INSTEAD NOTHING;
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `rule "keep_rows" on table "public"."foobar": it uses column "bar" of "public"."foobar", which the plan drops`,
	},
	{
		name: "Leave out what belongs to an excluded schema",
		oldSchemaDDL: []string{`
            CREATE SCHEMA other;
            CREATE TABLE other.foobar(bar TEXT);
            ALTER TABLE other.foobar ALTER COLUMN bar SET STORAGE EXTERNAL;
		`},
		newSchemaDDL:    []string{`CREATE SCHEMA other;`},
		planOpts:        []diff.PlanOpt{diff.WithExcludeSchemas("other")},
		expectEmptyPlan: true,
		expectedDBSchemaDDL: []string{`
            CREATE SCHEMA other;
            CREATE TABLE other.foobar(bar TEXT);
            ALTER TABLE other.foobar ALTER COLUMN bar SET STORAGE EXTERNAL;
		`},
	},
	{
		name:                "Leave out what belongs to no schema when the plan is limited to given schemas",
		oldSchemaDDL:        []string{`CREATE PUBLICATION news;`},
		planOpts:            []diff.PlanOpt{diff.WithIncludeSchemas("public")},
		expectEmptyPlan:     true,
		expectedDBSchemaDDL: []string{`CREATE PUBLICATION news;`},
	},
}

func TestUnmodelledObjectCases(t *testing.T) {
	runTestCases(t, unmodelledObjectCases)
}

func TestNotEnforcedConstraints(t *testing.T) {
	if serverVersion(t) < 180000 {
		// PostgreSQL 17 and earlier have no NOT ENFORCED.
		return
	}
	enforced := []string{`CREATE TABLE foobar(id INT, CONSTRAINT id_check CHECK (id > 0));`}
	notEnforced := []string{`CREATE TABLE foobar(id INT, CONSTRAINT id_check CHECK (id > 0) NOT ENFORCED);`}
	runTestCases(t, []acceptanceTestCase{
		{
			name:                      "Refuse a check constraint that becomes NOT ENFORCED",
			oldSchemaDDL:              enforced,
			newSchemaDDL:              notEnforced,
			expectedPlanErrorIs:       diff.ErrNotImplemented,
			expectedPlanErrorContains: `NOT ENFORCED constraint "id_check" on table "public"."foobar"`,
		},
		{
			name:                      "Refuse a check constraint that becomes enforced",
			oldSchemaDDL:              notEnforced,
			newSchemaDDL:              enforced,
			expectedPlanErrorIs:       diff.ErrNotImplemented,
			expectedPlanErrorContains: `NOT ENFORCED constraint "id_check" on table "public"."foobar"`,
		},
		{
			name:         "Add a foreign key that is NOT ENFORCED",
			oldSchemaDDL: []string{`CREATE TABLE foobar(id INT PRIMARY KEY, up INT);`},
			newSchemaDDL: []string{`CREATE TABLE foobar(id INT PRIMARY KEY, up INT CONSTRAINT up_fkey REFERENCES foobar(id) NOT ENFORCED);`},
			expectedPlanDDL: []string{
				`ALTER TABLE "public"."foobar" ADD CONSTRAINT "up_fkey" FOREIGN KEY (up) REFERENCES foobar(id) NOT ENFORCED`,
			},
		},
		{
			name:         "Stop enforcing a foreign key",
			oldSchemaDDL: []string{`CREATE TABLE foobar(id INT PRIMARY KEY, up INT CONSTRAINT up_fkey REFERENCES foobar(id));`},
			newSchemaDDL: []string{`CREATE TABLE foobar(id INT PRIMARY KEY, up INT CONSTRAINT up_fkey REFERENCES foobar(id) NOT ENFORCED);`},
		},
		{
			name:         "Start enforcing a foreign key",
			oldSchemaDDL: []string{`CREATE TABLE foobar(id INT PRIMARY KEY, up INT CONSTRAINT up_fkey REFERENCES foobar(id) NOT ENFORCED);`},
			newSchemaDDL: []string{`CREATE TABLE foobar(id INT PRIMARY KEY, up INT CONSTRAINT up_fkey REFERENCES foobar(id));`},
		},
	})
}
