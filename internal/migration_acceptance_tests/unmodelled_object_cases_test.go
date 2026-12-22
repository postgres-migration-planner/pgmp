package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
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
    CREATE SEQUENCE counter;
    CREATE SCHEMA other;
`

// unmodelledObjects are objects, and properties of objects, the schema model does not hold.
var unmodelledObjects = []struct {
	// name is how the plan names the object when it refuses to change it.
	name             string
	ddl              string
	roles            []string
	minServerVersion int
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
		name:             `UNLOGGED persistence of sequence "public"."counter"`,
		ddl:              `ALTER SEQUENCE counter SET UNLOGGED;`,
		minServerVersion: 150000,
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
		name:             `publication of schema other in publication news`,
		ddl:              `CREATE PUBLICATION news FOR TABLES IN SCHEMA other;`,
		minServerVersion: 150000,
	},
	{
		name: `event trigger "watch_ddl"`,
		ddl:  `CREATE EVENT TRIGGER watch_ddl ON ddl_command_end EXECUTE FUNCTION on_ddl();`,
	},
	{
		name: `database-wide default privileges of role "postgres" on routines`,
		ddl:  `ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`,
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
}

func TestUnmodelledObjects(t *testing.T) {
	version := serverVersion(t)
	var cases []acceptanceTestCase
	for _, object := range unmodelledObjects {
		if version < object.minServerVersion {
			continue
		}
		without := []string{unmodelledObjectsBaseDDL}
		with := []string{unmodelledObjectsBaseDDL, object.ddl}
		cases = append(cases,
			acceptanceTestCase{
				name:                      "Refuse to add " + object.name,
				roles:                     object.roles,
				oldSchemaDDL:              without,
				newSchemaDDL:              with,
				expectedPlanErrorIs:       diff.ErrNotImplemented,
				expectedPlanErrorContains: object.name + ": the target has it and the current schema does not",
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
		name:                      "Refuse a changed definition and name both",
		oldSchemaDDL:              []string{`CREATE TABLE foobar(id INT); ALTER TABLE foobar ALTER COLUMN id SET STATISTICS 5;`},
		newSchemaDDL:              []string{`CREATE TABLE foobar(id INT); ALTER TABLE foobar ALTER COLUMN id SET STATISTICS 6;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `statistics target of column "id" of table "public"."foobar": it is {"definition": "5"} in the current schema and {"definition": "6"} in the target`,
	},
	{
		name:                      "Refuse a new table with a property the plan cannot give it",
		newSchemaDDL:              []string{`CREATE TABLE foobar(bar TEXT); ALTER TABLE foobar ALTER COLUMN bar SET STORAGE PLAIN;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `storage of column "bar" of table "public"."foobar": the target has it`,
	},
	{
		name: "Drop a table with everything the model does not hold of it",
		oldSchemaDDL: []string{`
			CREATE TABLE foobar(id INT, bar TEXT);
			ALTER TABLE foobar ALTER COLUMN bar SET STORAGE EXTERNAL;
			CREATE RULE keep_rows AS ON DELETE TO foobar DO INSTEAD NOTHING;
			CREATE PUBLICATION news;
			ALTER PUBLICATION news ADD TABLE foobar;
		`},
		newSchemaDDL:        []string{`CREATE PUBLICATION news;`},
		expectedPlanDDL:     []string{`DROP TABLE "public"."foobar"`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
	},
	{
		name: "Drop a column with everything the model does not hold of it",
		oldSchemaDDL: []string{`
			CREATE TABLE foobar(id INT, bar TEXT);
			ALTER TABLE foobar ALTER COLUMN bar SET STORAGE EXTERNAL, ALTER COLUMN bar SET STATISTICS 5;
		`},
		newSchemaDDL:        []string{`CREATE TABLE foobar(id INT);`},
		expectedPlanDDL:     []string{`ALTER TABLE "public"."foobar" DROP COLUMN "bar"`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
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
		// The current schema cannot be rebuilt: a replica identity that is an index is not planned.
		planOpts:            []diff.PlanOpt{diff.WithDoNotValidatePlan()},
		expectedPlanDDL:     []string{`ALTER TABLE "public"."foobar" REPLICA IDENTITY DEFAULT`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeCorrectness},
	},
	{
		name:                "Make a table with a serial column unlogged",
		oldSchemaDDL:        []string{`CREATE TABLE foobar(id SERIAL);`},
		newSchemaDDL:        []string{`CREATE UNLOGGED TABLE foobar(id SERIAL);`},
		expectedPlanDDL:     []string{`ALTER TABLE "public"."foobar" SET UNLOGGED`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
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
