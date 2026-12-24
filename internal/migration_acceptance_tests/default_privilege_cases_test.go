package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var defaultPrivilegeAcceptanceTestCases = []acceptanceTestCase{
	{
		name:  "no-op",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1 GRANT SELECT ON TABLES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1 GRANT SELECT ON TABLES TO app_user;
			`,
		},
		expectEmptyPlan: true,
	},
	{
		name:  "grant default privileges on a new schema",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT, INSERT ON TABLES TO app_user;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT USAGE ON SEQUENCES TO app_user;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT EXECUTE ON FUNCTIONS TO app_user;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT USAGE ON TYPES TO app_user;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name:  "grant default privileges on an existing schema",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                CREATE TABLE schema_1.foo(id INT);
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                CREATE TABLE schema_1.foo(id INT);
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1 GRANT SELECT ON TABLES TO app_user;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name:  "revoke default privileges",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT, INSERT ON TABLES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name:  "change the granted default privileges",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT, INSERT ON TABLES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT, UPDATE ON TABLES TO app_user;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name:  "add and remove the grant option",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT INSERT ON TABLES TO app_user WITH GRANT OPTION;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user WITH GRANT OPTION;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT INSERT ON TABLES TO app_user;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name:  "grant default privileges to PUBLIC",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1 GRANT SELECT ON TABLES TO PUBLIC;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name:  "drop the schema holding the default privileges",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1 GRANT SELECT ON TABLES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			``,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		// A function created in a schema whose default privileges grant EXECUTE to a role comes
		// out of CREATE with that grant. The target revokes it, so the plan has to revoke it after
		// the create; without that, the migrated database keeps a grant the target does not hold.
		name:  "revoke from a new function the execute the schema's default privileges grant",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT EXECUTE ON FUNCTIONS TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT EXECUTE ON FUNCTIONS TO app_user;
                CREATE FUNCTION schema_1.private_value() RETURNS INT
                    LANGUAGE sql IMMUTABLE
                    RETURN 1;
                REVOKE EXECUTE ON FUNCTION schema_1.private_value() FROM app_user;
			`,
		},
		expectedPlanDDL: []string{
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION schema_1.private_value()\n RETURNS integer\n LANGUAGE sql\n IMMUTABLE\nRETURN 1\n",
			"RESET check_function_bodies",
			"ALTER FUNCTION \"schema_1\".\"private_value\"() OWNER TO \"postgres\"",
			"REVOKE EXECUTE ON FUNCTION \"schema_1\".\"private_value\"() FROM \"app_user\"",
		},
	},
	{
		// CREATE OR REPLACE keeps the function's ACL, so a replaced function does not pick up the
		// default privilege the target added; the plan has to grant it explicitly.
		name:  "grant a default privilege to a function that is replaced",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                CREATE FUNCTION schema_1.value() RETURNS INT
                    LANGUAGE sql IMMUTABLE
                    RETURN 1;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT EXECUTE ON FUNCTIONS TO app_user;
                CREATE FUNCTION schema_1.value() RETURNS INT
                    LANGUAGE sql IMMUTABLE
                    RETURN 2;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAuthzUpdate,
		},
	},
	{
		name:  "revoke from a new procedure the execute the schema's default privileges grant",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT EXECUTE ON FUNCTIONS TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT EXECUTE ON FUNCTIONS TO app_user;
                CREATE PROCEDURE schema_1.do_nothing()
                    LANGUAGE sql
                    AS $$ SELECT 1 $$;
                REVOKE EXECUTE ON PROCEDURE schema_1.do_nothing() FROM app_user;
			`,
		},
		// A procedure's dependencies are not tracked by Postgres, so its create always carries
		// this hazard.
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
	{
		name:  "revoke from new relations the select the schema's default privileges grant",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user;
                CREATE TABLE schema_1.foo(id INT);
                REVOKE SELECT ON schema_1.foo FROM app_user;
                CREATE VIEW schema_1.foo_view AS SELECT id FROM schema_1.foo;
                REVOKE SELECT ON schema_1.foo_view FROM app_user;
                CREATE MATERIALIZED VIEW schema_1.foo_mv AS SELECT id FROM schema_1.foo;
                REVOKE SELECT ON schema_1.foo_mv FROM app_user;
			`,
		},
	},
	{
		name:  "revoke from new types the usage the schema's default privileges grant",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT USAGE ON TYPES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT USAGE ON TYPES TO app_user;
                CREATE TYPE schema_1.mood AS ENUM ('sad', 'ok');
                REVOKE USAGE ON TYPE schema_1.mood FROM app_user;
                CREATE DOMAIN schema_1.positive AS INT CHECK (VALUE > 0);
                REVOKE USAGE ON DOMAIN schema_1.positive FROM app_user;
                CREATE TYPE schema_1.pair AS (a INT, b INT);
                REVOKE USAGE ON TYPE schema_1.pair FROM app_user;
			`,
		},
	},
	{
		// A default grant carrying the grant option and a target grant without it cannot be
		// resolved by GRANT alone: the option survives a plain GRANT, so the plan revokes the
		// default grant and grants the target one again.
		name:  "a new table's default grant option is revoked before the target grant",
		roles: []string{"app_user"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user WITH GRANT OPTION;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user WITH GRANT OPTION;
                CREATE TABLE schema_1.foo(id INT);
                REVOKE GRANT OPTION FOR SELECT ON schema_1.foo FROM app_user;
			`,
		},
	},
	{
		name:         `Add database-wide default privileges`,
		roles:        []string{"app_user"},
		oldSchemaDDL: []string{``},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO app_user; ALTER DEFAULT PRIVILEGES GRANT USAGE ON SEQUENCES TO app_user WITH GRANT OPTION; ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO app_user;`},
		expectedPlanDDL: []string{
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" GRANT USAGE ON SCHEMAS TO "app_user"`,
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" GRANT USAGE ON SEQUENCES TO "app_user" WITH GRANT OPTION`,
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" GRANT SELECT ON TABLES TO "app_user"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:         `Remove a database-wide default privilege and change the grant option of another`,
		roles:        []string{"app_user"},
		oldSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT, INSERT ON TABLES TO app_user;`},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO app_user WITH GRANT OPTION;`},
		expectedPlanDDL: []string{
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" REVOKE INSERT ON TABLES FROM "app_user"`,
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" REVOKE SELECT ON TABLES FROM "app_user"`,
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" GRANT SELECT ON TABLES TO "app_user" WITH GRANT OPTION`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:         `Take away what PostgreSQL gives PUBLIC by default`,
		oldSchemaDDL: []string{``},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; ALTER DEFAULT PRIVILEGES REVOKE USAGE ON TYPES FROM PUBLIC;`},
		expectedPlanDDL: []string{
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC`,
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" REVOKE USAGE ON TYPES FROM PUBLIC`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:         `Give back what PostgreSQL gives PUBLIC by default`,
		oldSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`},
		newSchemaDDL: []string{``},
		expectedPlanDDL: []string{
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" GRANT EXECUTE ON FUNCTIONS TO PUBLIC`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:         `A new table does not keep what a database-wide default grants and the target revokes`,
		oldSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC;`},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC; CREATE TABLE secret(id INT); REVOKE ALL ON secret FROM PUBLIC;`},
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"secret\" (\n\t\"id\" integer\n)",
			`ALTER TABLE "public"."secret" OWNER TO "postgres"`,
			`REVOKE SELECT ON "public"."secret" FROM PUBLIC`,
		},
	},
	{
		name:         `A new function gets the grant a database-wide default does not give`,
		oldSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE FUNCTION one() RETURNS INT LANGUAGE sql RETURN 1; GRANT EXECUTE ON FUNCTION one() TO PUBLIC;`},
	},
	{
		name:         `New objects of every class start from the database-wide defaults the plan adds`,
		roles:        []string{"app_user"},
		oldSchemaDDL: []string{``},
		newSchemaDDL: []string{`
            ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO app_user;
            ALTER DEFAULT PRIVILEGES GRANT USAGE ON SEQUENCES TO app_user;
            ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO app_user;
            ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;
            ALTER DEFAULT PRIVILEGES REVOKE USAGE ON TYPES FROM PUBLIC;
            CREATE SCHEMA kept;
            CREATE SCHEMA closed;
            REVOKE USAGE ON SCHEMA closed FROM app_user;
            CREATE TABLE kept.a(id SERIAL);
            CREATE TABLE closed.a(id SERIAL);
            REVOKE ALL ON closed.a, closed.a_id_seq FROM app_user;
            CREATE VIEW closed.v AS SELECT id FROM closed.a;
            REVOKE ALL ON closed.v FROM app_user;
            CREATE MATERIALIZED VIEW closed.m AS SELECT id FROM closed.a;
            REVOKE ALL ON closed.m FROM app_user;
            CREATE TYPE kept.mood AS ENUM ('ok');
            CREATE TYPE closed.mood AS ENUM ('ok');
            GRANT USAGE ON TYPE closed.mood TO PUBLIC;
            CREATE DOMAIN closed.positive AS INT;
            GRANT USAGE ON DOMAIN closed.positive TO PUBLIC;
            CREATE TYPE closed.pair AS (a INT);
            GRANT USAGE ON TYPE closed.pair TO PUBLIC;
            CREATE FUNCTION kept.f() RETURNS INT LANGUAGE sql RETURN 1;
            CREATE PROCEDURE closed.p() LANGUAGE sql BEGIN ATOMIC SELECT 1; END;
            GRANT EXECUTE ON PROCEDURE closed.p() TO PUBLIC;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate, diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		// PostgreSQL adds the schema's rule to the database-wide one, so opened.f is born open to PUBLIC and
		// public.f is not. The plan has nothing to correct on either.
		name:         `A database-wide and a schema rule add up for a new function`,
		roles:        []string{"app_user"},
		oldSchemaDDL: []string{`CREATE SCHEMA opened; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; ALTER DEFAULT PRIVILEGES IN SCHEMA opened GRANT EXECUTE ON ROUTINES TO PUBLIC; ALTER DEFAULT PRIVILEGES GRANT EXECUTE ON ROUTINES TO app_user;`},
		newSchemaDDL: []string{`
            CREATE SCHEMA opened;
            ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;
            ALTER DEFAULT PRIVILEGES IN SCHEMA opened GRANT EXECUTE ON ROUTINES TO PUBLIC;
            ALTER DEFAULT PRIVILEGES GRANT EXECUTE ON ROUTINES TO app_user;
            CREATE FUNCTION opened.f() RETURNS INT LANGUAGE sql RETURN 1;
            CREATE FUNCTION public.f() RETURNS INT LANGUAGE sql RETURN 1;
		`},
		expectedPlanDDL: []string{
			`SET check_function_bodies = off`,
			`CREATE OR REPLACE FUNCTION opened.f()
 RETURNS integer
 LANGUAGE sql
RETURN 1
`,
			`ALTER FUNCTION "opened"."f"() OWNER TO "postgres"`,
			`CREATE OR REPLACE FUNCTION public.f()
 RETURNS integer
 LANGUAGE sql
RETURN 1
`,
			`RESET check_function_bodies`,
			`ALTER FUNCTION "public"."f"() OWNER TO "postgres"`,
		},
	},
	{
		// The function is created by the role that applies the plan, also when it is handed to other_role.
		name:         `A database-wide rule of another role does not apply to a new function`,
		roles:        []string{"other_role"},
		oldSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES FOR ROLE other_role REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES FOR ROLE other_role REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE FUNCTION one() RETURNS INT LANGUAGE sql RETURN 1; REVOKE EXECUTE ON FUNCTION one() FROM PUBLIC; ALTER FUNCTION one() OWNER TO other_role;`},
		expectedPlanDDL: []string{
			`SET check_function_bodies = off`,
			`CREATE OR REPLACE FUNCTION public.one()
 RETURNS integer
 LANGUAGE sql
RETURN 1
`,
			`RESET check_function_bodies`,
			`ALTER FUNCTION "public"."one"() OWNER TO "other_role"`,
			`REVOKE EXECUTE ON FUNCTION "public"."one"() FROM PUBLIC`,
		},
	},
	{
		name:  `A new schema starts from the rule of its owner`,
		roles: []string{"app_user", "other_role"},
		oldSchemaDDL: []string{`
            ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO app_user;
            ALTER DEFAULT PRIVILEGES FOR ROLE other_role GRANT USAGE ON SCHEMAS TO PUBLIC;
		`},
		newSchemaDDL: []string{`
            ALTER DEFAULT PRIVILEGES GRANT USAGE ON SCHEMAS TO app_user;
            ALTER DEFAULT PRIVILEGES FOR ROLE other_role GRANT USAGE ON SCHEMAS TO PUBLIC;
            CREATE SCHEMA theirs AUTHORIZATION other_role;
            REVOKE USAGE ON SCHEMA theirs FROM PUBLIC;
            GRANT USAGE ON SCHEMA theirs TO app_user;
		`},
		expectedPlanDDL: []string{
			`CREATE SCHEMA "theirs" AUTHORIZATION "other_role"`,
			`REVOKE USAGE ON SCHEMA "theirs" FROM PUBLIC`,
			`GRANT USAGE ON SCHEMA "theirs" TO "app_user"`,
		},
	},
	{
		name:         `A default privilege for the role a new table is handed to is not taken from its owner`,
		roles:        []string{"other_role"},
		oldSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO other_role;`},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO other_role; CREATE TABLE theirs(id INT); ALTER TABLE theirs OWNER TO other_role;`},
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"theirs\" (\n\t\"id\" integer\n)",
			`ALTER TABLE "public"."theirs" OWNER TO "other_role"`,
		},
	},
	{
		name:                      `Refuse default privileges that take a privilege from their own role`,
		oldSchemaDDL:              []string{``},
		newSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES REVOKE TRUNCATE ON TABLES FROM postgres;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `default privileges of role "postgres" on TABLES take TRUNCATE from the role itself`,
	},
	{
		name:                      `Refuse a new table under default privileges that take a privilege from their own role`,
		oldSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES REVOKE TRUNCATE ON TABLES FROM postgres;`},
		newSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES REVOKE TRUNCATE ON TABLES FROM postgres; CREATE TABLE full_access(id INT); GRANT ALL ON full_access TO postgres;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `default privileges of role "postgres" on TABLES take TRUNCATE from the role itself`,
	},
	{
		name:            `Default privileges that take a privilege from their own role on both sides give an empty plan`,
		oldSchemaDDL:    []string{`ALTER DEFAULT PRIVILEGES REVOKE TRUNCATE ON TABLES FROM postgres;`},
		newSchemaDDL:    []string{`ALTER DEFAULT PRIVILEGES REVOKE TRUNCATE ON TABLES FROM postgres;`},
		expectEmptyPlan: true,
	},
	{
		// The functions of the extension are born without what the rule takes away, on both sides.
		name:                `A new extension is created under the database-wide default privileges`,
		oldSchemaDDL:        []string{``},
		newSchemaDDL:        []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION btree_gist;`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		// PostgreSQL never gives an ACL to array types and row types, whatever the rules are.
		name:                `A new extension with types is created under the default privileges declared before it`,
		oldSchemaDDL:        []string{``},
		newSchemaDDL:        []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; ALTER DEFAULT PRIVILEGES REVOKE USAGE ON TYPES FROM PUBLIC; CREATE EXTENSION hstore;`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:         `A new extension with types and views is created under a rule the database has`,
		oldSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES REVOKE USAGE ON TYPES FROM PUBLIC;`},
		newSchemaDDL: []string{`ALTER DEFAULT PRIVILEGES REVOKE USAGE ON TYPES FROM PUBLIC; CREATE EXTENSION hstore; CREATE EXTENSION pg_stat_statements;`},
	},
	{
		// The script of the extension revokes EXECUTE on one of its functions and grants SELECT on its views.
		name:                `A new extension whose script sets privileges is created under a rule that does not touch what it grants`,
		oldSchemaDDL:        []string{``},
		newSchemaDDL:        []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION pg_stat_statements;`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:                      `Refuse a new extension declared before the default privileges`,
		oldSchemaDDL:              []string{``},
		newSchemaDDL:              []string{`CREATE EXTENSION btree_gist; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `extension "btree_gist": the target creates it before default privileges that would change the privileges of its objects`,
	},
	{
		name:                      `Refuse a new extension declared between two rules`,
		oldSchemaDDL:              []string{``},
		newSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION hstore; ALTER DEFAULT PRIVILEGES REVOKE USAGE ON TYPES FROM PUBLIC;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `extension "hstore": the target creates it before default privileges`,
	},
	{
		name:                      `Refuse a new extension whose script sets privileges when the target declares it before the default privileges`,
		roles:                     []string{"app_user"},
		oldSchemaDDL:              []string{``},
		newSchemaDDL:              []string{`CREATE EXTENSION pg_stat_statements; ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO app_user;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `privileges of view public.pg_stat_statements of extension "pg_stat_statements"`,
	},
	{
		name:                      `Refuse a new extension with a privilege that the default privileges give and the target revokes`,
		oldSchemaDDL:              []string{``},
		newSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC; CREATE EXTENSION pg_stat_statements; REVOKE SELECT ON pg_stat_statements FROM PUBLIC;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `extension "pg_stat_statements": the target creates it before default privileges`,
	},
	{
		name:                      `Refuse default privileges that an existing extension whose script sets privileges does not follow`,
		roles:                     []string{"app_user"},
		oldSchemaDDL:              []string{`CREATE EXTENSION pg_stat_statements;`},
		newSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO app_user; CREATE EXTENSION pg_stat_statements;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `privileges of view public.pg_stat_statements of extension "pg_stat_statements"`,
	},
	{
		name:                      `Refuse a grant back to PUBLIC on a function of a new extension`,
		oldSchemaDDL:              []string{``},
		newSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION btree_gist; GRANT EXECUTE ON FUNCTION gbtreekey4_in(cstring) TO PUBLIC;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `extension "btree_gist": the target creates it before default privileges`,
	},
	{
		name:         `Add default privileges beside extensions that the target declares before them`,
		roles:        []string{"app_user"},
		oldSchemaDDL: []string{`CREATE EXTENSION btree_gist; CREATE EXTENSION pg_stat_statements;`},
		newSchemaDDL: []string{`CREATE EXTENSION btree_gist; CREATE EXTENSION pg_stat_statements; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO app_user;`},
		expectedPlanDDL: []string{
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" REVOKE EXECUTE ON FUNCTIONS FROM PUBLIC`,
			`ALTER DEFAULT PRIVILEGES FOR ROLE "postgres" GRANT SELECT ON TABLES TO "app_user"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name:            `An extension older than the default privileges on both sides gives an empty plan`,
		oldSchemaDDL:    []string{`CREATE EXTENSION hstore; CREATE EXTENSION pg_stat_statements; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC;`},
		newSchemaDDL:    []string{`CREATE EXTENSION hstore; CREATE EXTENSION pg_stat_statements; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC;`},
		expectEmptyPlan: true,
	},
	{
		name:                `Update an extension whose new version sets privileges on new objects`,
		keptOptions:         []string{"update"},
		oldSchemaDDL:        []string{`CREATE EXTENSION pg_stat_statements VERSION '1.8';`},
		newSchemaDDL:        []string{`CREATE EXTENSION pg_stat_statements VERSION '1.9';`},
		expectedPlanDDL:     []string{`ALTER EXTENSION "pg_stat_statements" UPDATE TO "1.9"`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeExtensionVersionUpgrade},
	},
	{
		// The rule is not applied to functions that exist: in the target they are closed to PUBLIC, and here open.
		name:                      `Refuse database-wide default privileges that an existing extension does not follow`,
		oldSchemaDDL:              []string{`CREATE EXTENSION btree_gist;`},
		newSchemaDDL:              []string{`ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION btree_gist;`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `of extension "btree_gist"`,
	},
	{
		name:                `A plan limited to a schema keeps the database-wide default privileges and starts new objects from them`,
		oldSchemaDDL:        []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC;`},
		newSchemaDDL:        []string{`CREATE SCHEMA app; CREATE TABLE app.secret(id INT);`},
		planOpts:            []diff.PlanOpt{diff.WithIncludeSchemas("app")},
		expectedDBSchemaDDL: []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC; CREATE TABLE app.secret(id INT); REVOKE ALL ON app.secret FROM PUBLIC;`},
		expectedPlanDDL: []string{
			"CREATE TABLE \"app\".\"secret\" (\n\t\"id\" integer\n)",
			`ALTER TABLE "app"."secret" OWNER TO "postgres"`,
			`REVOKE SELECT ON "app"."secret" FROM PUBLIC`,
		},
	},
	{
		// The plan leaves the rule as it is, and the extension would get what the target's does not have.
		name:                      `Refuse a new extension in a plan limited to its schema, under a database-wide rule that the target lacks`,
		oldSchemaDDL:              []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`},
		newSchemaDDL:              []string{`CREATE SCHEMA app; CREATE EXTENSION btree_gist SCHEMA app;`},
		planOpts:                  []diff.PlanOpt{diff.WithIncludeSchemas("app")},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `extension "btree_gist"`,
	},
	{
		name:                      `Refuse a new extension in a plan limited to its schema, when only the target has a database-wide rule`,
		oldSchemaDDL:              []string{`CREATE SCHEMA app;`},
		newSchemaDDL:              []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION btree_gist SCHEMA app;`},
		planOpts:                  []diff.PlanOpt{diff.WithIncludeSchemas("app")},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `extension "btree_gist"`,
	},
	{
		name:         `Create an extension in a plan limited to its schema, under the same database-wide rule on both sides`,
		oldSchemaDDL: []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`},
		newSchemaDDL: []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION btree_gist SCHEMA app;`},
		planOpts:     []diff.PlanOpt{diff.WithIncludeSchemas("app")},
	},
	{
		name:                `Create an extension in a plan limited to its schema, beside a rule of another role`,
		roles:               []string{"other_role"},
		oldSchemaDDL:        []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES FOR ROLE other_role REVOKE EXECUTE ON ROUTINES FROM PUBLIC;`},
		newSchemaDDL:        []string{`CREATE SCHEMA app; CREATE EXTENSION btree_gist SCHEMA app;`},
		planOpts:            []diff.PlanOpt{diff.WithIncludeSchemas("app")},
		expectedDBSchemaDDL: []string{`CREATE SCHEMA app; ALTER DEFAULT PRIVILEGES FOR ROLE other_role REVOKE EXECUTE ON ROUTINES FROM PUBLIC; CREATE EXTENSION btree_gist SCHEMA app;`},
	},
	{
		// ALTER DEFAULT PRIVILEGES FOR ROLE other_role only changes what other_role's CREATE
		// leaves behind. The plan runs as postgres, so the new table does not receive the default
		// grant and the target's explicit grant has to be planned.
		name:  "a default privilege for another target role does not apply to a new table",
		roles: []string{"app_user", "other_role"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES FOR ROLE other_role IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES FOR ROLE other_role IN SCHEMA schema_1
                    GRANT SELECT ON TABLES TO app_user;
                CREATE TABLE schema_1.foo(id INT);
                GRANT SELECT ON schema_1.foo TO app_user;
			`,
		},
		expectedPlanDDL: []string{
			"CREATE TABLE \"schema_1\".\"foo\" (\n\t\"id\" integer\n)",
			"ALTER TABLE \"schema_1\".\"foo\" OWNER TO \"postgres\"",
			"GRANT SELECT ON \"schema_1\".\"foo\" TO \"app_user\"",
		},
	},
	{
		// The sequence path follows the same rule: the other_role's SEQUENCES rule does not reach
		// the sequence postgres creates, so the target's explicit grant is planned.
		name:  "a default privilege for another target role does not apply to a new sequence",
		roles: []string{"app_user", "other_role"},
		oldSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES FOR ROLE other_role IN SCHEMA schema_1
                    GRANT SELECT ON SEQUENCES TO app_user;
			`,
		},
		newSchemaDDL: []string{
			`
                CREATE SCHEMA schema_1;
                ALTER DEFAULT PRIVILEGES FOR ROLE other_role IN SCHEMA schema_1
                    GRANT SELECT ON SEQUENCES TO app_user;
                CREATE SEQUENCE schema_1.foo
                    AS BIGINT
                    INCREMENT BY 1
                    MINVALUE 1 MAXVALUE 100
                    START WITH 1 CACHE 1 NO CYCLE
                    OWNED BY NONE;
                GRANT SELECT ON SEQUENCE schema_1.foo TO app_user;
			`,
		},
		expectedPlanDDL: []string{
			"CREATE SEQUENCE \"schema_1\".\"foo\"\n\tAS bigint\n\tINCREMENT BY 1\n\tMINVALUE 1 MAXVALUE 100\n\tSTART WITH 1 CACHE 1 NO CYCLE\n",
			"ALTER SEQUENCE \"schema_1\".\"foo\" OWNER TO \"postgres\"",
			"GRANT SELECT ON \"schema_1\".\"foo\" TO \"app_user\"",
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeHasUntrackableDependencies,
		},
	},
}

func TestDefaultPrivilegeTestCases(t *testing.T) {
	runTestCases(t, defaultPrivilegeAcceptanceTestCases)
}
