package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var checkConstraintCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT CHECK ( bar > id )
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT CHECK ( bar > id )
            );
			`,
		},
		expectEmptyPlan: true,
	},
	{
		name: "Add check constraint (validate constraint added online)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT CHECK ( bar > id )
            );
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"foobar_check\" CHECK((bar > id)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"foobar_check\"",
		},
	},
	{
		name: "Add a check constraint that calls a new function",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT CHECK ( add(bar, id) > 0 )
            );
			`,
		},
		expectedPlanDDL: []string{
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.add(a integer, b integer)\n RETURNS integer\n LANGUAGE sql\n IMMUTABLE STRICT\nRETURN (a + b)\n",
			"RESET check_function_bodies",
			"ALTER FUNCTION \"public\".\"add\"(a integer, b integer) OWNER TO \"postgres\"",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"foobar_check\" CHECK((add(bar, id) > 0)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"foobar_check\"",
		},
	},
	{
		name: "Add check constraint with system function dependency should not error",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT CHECK ( to_timestamp(id) <= CURRENT_TIMESTAMP )
            );
			`,
		},
	},
	{
		name: "Add multiple check constraints",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT,
                CHECK ( bar > id ), CHECK ( bar IS NOT NULL ), CHECK (bar > 0)
            );
			`,
		},
	},
	{
		name: "Add check constraints to new column",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT CHECK ( bar > id ), CHECK ( bar IS NOT NULL ), CHECK (bar > 0)
            );
			`,
		},
	},
	{
		name: "Add check constraint and change data type",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo INT CHECK ( foo > 0 )
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name: "Add check constraint with quoted identifiers",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                "ID" INT PRIMARY KEY,
                foo VARCHAR(255),
                "Bar" BIGINT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                "ID" INT PRIMARY KEY,
                foo VARCHAR(255),
                   "Bar" BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT "BAR_CHECK" CHECK ( "Bar" < "ID" );
			`,
		},
	},
	{
		name: "Add no inherit check constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id ) NO INHERIT;
			`,
		},
	},
	{
		name: "Add No-Inherit, Not-Valid check constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id ) NO INHERIT NOT VALID;
			`,
		},
	},
	{
		name: "Drop check constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT CHECK ( bar > id )
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
			`,
		},
	},
	{
		name: "Drop check constraint with quoted identifiers",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                "ID" INT PRIMARY KEY,
                foo VARCHAR(255),
                "Bar" BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT "BAR_CHECK" CHECK ( "Bar" < "ID" );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                "ID" INT PRIMARY KEY,
                foo VARCHAR(255),
                   "Bar" BIGINT
            );
			`,
		},
	},
	{
		name: "Drop check constraint and change data type",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                "ID" INT PRIMARY KEY,
                foo VARCHAR(255),
                "Bar" BIGINT CHECK ( "Bar" > 0 )
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                "ID" INT PRIMARY KEY,
                foo VARCHAR(255),
                   "Bar" TEXT
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name: "Drop column with check constraints",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT,
                CHECK ( bar > id ), CHECK ( bar IS NOT NULL ), CHECK (bar > 0)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
	},
	{
		name: "Drop a check constraint together with the function it calls",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT CHECK ( add(bar, id) > 0 )
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"foobar_check\"",
			"DROP FUNCTION \"public\".\"add\"(a integer, b integer)",
		},
	},
	{
		name: "Drop check constraint with system function dependency should not error",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT CHECK ( to_timestamp(id) <= CURRENT_TIMESTAMP )
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
			`,
		},
	},
	{
		name: "Alter an invalid check constraint to be valid (validate constraint isn't dropped and re-added)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id ) NOT VALID;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id );
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"bar_check\"",
		},
	},
	{
		name: "Alter a valid check constraint to be invalid",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id ) NOT VALID;
			`,
		},
	},
	{
		name: "Alter a no-Inherit check constraint to be Inheritable",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id ) NO INHERIT;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id );
			`,
		},
	},
	{
		name: "Alter an Inheritable check constraint to be no-inherit",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT
            );
            ALTER TABLE foobar ADD CONSTRAINT bar_check CHECK ( bar > id ) NO INHERIT;
			`,
		},
	},
	{
		name: "Alter a check constraint expression",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT CHECK (bar > id)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar BIGINT CHECK (bar < id)
            );
			`,
		},
	},
	{
		name: "Validate a check constraint that calls a function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
            ALTER TABLE foobar ADD CONSTRAINT some_constraint CHECK ( add(bar, id) > 0 ) NOT VALID;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION add(a integer, b integer) RETURNS integer
                LANGUAGE SQL
                IMMUTABLE
                RETURNS NULL ON NULL INPUT
                RETURN a + b;

            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
            ALTER TABLE foobar ADD CONSTRAINT some_constraint CHECK ( add(bar, id) > 0 );
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"some_constraint\"",
		},
	},
	{
		name: "Alter check constraint with system function dependency should not error",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
            ALTER TABLE foobar ADD CONSTRAINT some_constraint CHECK ( to_timestamp(id) <= CURRENT_TIMESTAMP ) NOT VALID;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT
            );
            ALTER TABLE foobar ADD CONSTRAINT some_constraint CHECK ( to_timestamp(id) <= CURRENT_TIMESTAMP );
			`,
		},
	},
	{
		name: "refuse to re-create a check constraint around a function the plan drops",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p INT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;

            CREATE TABLE foobar(id INT);
            ALTER TABLE foobar ADD CONSTRAINT foobar_id_positive CHECK (is_positive(id)) NOT VALID;
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;

            CREATE TABLE foobar(id INT);
            ALTER TABLE foobar ADD CONSTRAINT foobar_id_positive CHECK (is_positive(id)) NOT VALID;
		`},
		// Re-adding the constraint would validate every row, so the plan names the function and the
		// constraint instead.
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: "check constraint foobar_id_positive",
	},
	{
		// PostgreSQL stores an IN list whose items read columns, and a row IS DISTINCT FROM, as a chain
		// of binary ORs nested to the left (a NOT IN list as such a chain of ANDs), and
		// pg_get_constraintdef prints that chain with every parenthesis; the grammar flattens it back
		// into one OR, so a constraint added from the printed text would hold a different expression.
		name: "Add check constraints that compare values with lists of columns and compare rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                a INT, b INT, c INT, d INT, e INT, f INT,
                CONSTRAINT a_in_bcd CHECK (a IN (b, c, d)),
                CONSTRAINT a_not_in_def CHECK (a NOT IN (d, e, f)),
                CONSTRAINT abc_differs CHECK ((a, b, c) IS DISTINCT FROM (d, e, f))
            );
			`,
		},
	},
	{
		name: "Add a check constraint that calls an existing function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"foobar_id_positive\" CHECK(is_positive(id)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"foobar_id_positive\"",
		},
	},
	{
		name: "Add a table whose check constraint calls an existing function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE other();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE other();
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
	},
	{
		name: "Add a table together with the function its check constraint calls",
		oldSchemaDDL: []string{
			`
            CREATE TABLE other();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE other();
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		// The function needs the table's row type and the constraint needs the function, so the constraint
		// cannot be one of the table's own statements.
		name: "Add a table and a function that takes its row and is called by its check constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE other();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE other();
            CREATE TABLE foobar(id BIGINT);
            CREATE FUNCTION is_valid(f foobar) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN f.id > 0;
            ALTER TABLE foobar ADD CONSTRAINT foobar_valid CHECK (is_valid(foobar.*));
			`,
		},
	},
	{
		// PostgreSQL refuses to drop the table while the function takes its row, and the function while the
		// constraint calls it.
		name: "Drop a table and the function that takes its row and is called by its check constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE other();
            CREATE TABLE foobar(id BIGINT);
            CREATE FUNCTION is_valid(f foobar) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN f.id > 0;
            ALTER TABLE foobar ADD CONSTRAINT foobar_valid CHECK (is_valid(foobar.*));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE other();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
	},
	{
		name: "Drop a table together with the function its check constraint calls",
		oldSchemaDDL: []string{
			`
            CREATE TABLE other();
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE other();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData, diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Drop a table whose check constraint calls a function that stays",
		oldSchemaDDL: []string{
			`
            CREATE TABLE other();
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE other();
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
		expectedPlanDDL: []string{
			"DROP TABLE \"public\".\"foobar\"",
		},
	},
	{
		name: "Drop a check constraint and keep the function it calls",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT);
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"foobar_id_positive\"",
		},
	},
	{
		name: "Drop a column together with its check constraint and the function the constraint calls",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, bar BIGINT CONSTRAINT bar_positive CHECK (is_positive(bar)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id BIGINT);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData, diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Add a column with a check constraint that calls a new function",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id BIGINT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, bar BIGINT CONSTRAINT bar_positive CHECK (is_positive(bar)));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Change a check constraint from a dropped function to a new one",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION z_old_check(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p >= 1;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (z_old_check(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION a_new_check(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (a_new_check(id)));
			`,
		},
	},
	{
		// The old signature is dropped after one constraint and before the other.
		name: "Replace one check constraint by another when the function they call changes its signature",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT old_check CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT, minimum BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > minimum;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT new_check CHECK (is_positive(id, 0)));
			`,
		},
	},
	{
		// A constraint's name is unique only within its table.
		name: "Check constraints of the same name on two tables",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT);
            CREATE TABLE fizzbuzz(id BIGINT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT id_positive CHECK (is_positive(id)));
            CREATE TABLE fizzbuzz(id BIGINT, CONSTRAINT id_positive CHECK (is_positive(id)));
			`,
		},
	},
	{
		// The constraint stays, and the plan warns that the stored rows are not rechecked.
		name: "Change the body of a function a kept check constraint calls",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p >= 1;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeCorrectness},
		expectedPlanDDL: []string{
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.is_positive(p bigint)\n RETURNS boolean\n LANGUAGE sql\n IMMUTABLE\nRETURN (p >= 1)\n",
			"RESET check_function_bodies",
		},
	},
	{
		name: "Change the body of a function that a kept check constraint calls through another",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION inner_check(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN inner_check(p);
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION inner_check(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p >= 1;
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN inner_check(p);
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeCorrectness},
	},
	{
		// The rows are validated by the new body, so there is nothing to warn of.
		name: "Change the body of a function and add a check constraint that calls it",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p >= 1;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		expectedPlanDDL: []string{
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.is_positive(p bigint)\n RETURNS boolean\n LANGUAGE sql\n IMMUTABLE\nRETURN (p >= 1)\n",
			"RESET check_function_bodies",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"foobar_id_positive\" CHECK(is_positive(id)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"foobar_id_positive\"",
		},
	},
	{
		name: "Change the body of a function and validate the check constraint that calls it",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT);
            ALTER TABLE foobar ADD CONSTRAINT foobar_id_positive CHECK (is_positive(id)) NOT VALID;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p >= 1;
            CREATE TABLE foobar(id BIGINT);
            ALTER TABLE foobar ADD CONSTRAINT foobar_id_positive CHECK (is_positive(id));
			`,
		},
		expectedPlanDDL: []string{
			"SET check_function_bodies = off",
			"CREATE OR REPLACE FUNCTION public.is_positive(p bigint)\n RETURNS boolean\n LANGUAGE sql\n IMMUTABLE\nRETURN (p >= 1)\n",
			"RESET check_function_bodies",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"foobar_id_positive\"",
		},
	},
	{
		// The function is not replaced, so the plan does not warn.
		name: "Change the comment of a function and of the check constraint that calls it",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
            COMMENT ON FUNCTION is_positive(BIGINT) IS 'some comment';
            COMMENT ON CONSTRAINT foobar_id_positive ON foobar IS 'some comment';
			`,
		},
	},
	{
		name: "No diff for a check constraint that calls a function",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE plpgsql IMMUTABLE
                AS $$ BEGIN RETURN p > 0; END $$;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT foobar_id_positive CHECK (is_positive(id)));
			`,
		},
		expectEmptyPlan: true,
	},
	{
		// The function accepts NULL, so the constraint says nothing of the column and the plan builds its
		// own temporary constraint.
		name: "A check constraint that calls a function does not back a column's NOT NULL",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION one_if_null(p BIGINT) RETURNS BIGINT
                LANGUAGE sql IMMUTABLE
                RETURN coalesce(p, 1);
            CREATE TABLE foobar(id BIGINT, CONSTRAINT some_check CHECK (one_if_null(id) IS NOT NULL));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION one_if_null(p BIGINT) RETURNS BIGINT
                LANGUAGE sql IMMUTABLE
                RETURN coalesce(p, 1);
            CREATE TABLE foobar(id BIGINT NOT NULL, CONSTRAINT some_check CHECK (one_if_null(id) IS NOT NULL));
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\" CHECK(\"id\" IS NOT NULL) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\"",
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"id\" SET NOT NULL",
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\"",
		},
	},
	{
		// The table is without the constraint only between two neighbouring statements, not while the index is built.
		name: "Change a check constraint that calls a function and build an index",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, bar BIGINT, CONSTRAINT some_check CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, bar BIGINT, CONSTRAINT some_check CHECK (is_positive(id) AND id < 100));
            CREATE INDEX foobar_bar_idx ON foobar(bar);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeIndexBuild},
		expectedPlanDDL: []string{
			"CREATE INDEX CONCURRENTLY foobar_bar_idx ON public.foobar USING btree (bar)",
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"some_check\"",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"some_check\" CHECK((is_positive(id) AND (id < 100))) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"some_check\"",
		},
	},
	{
		name: "Change a check constraint to call a function and build an index",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, bar BIGINT, CONSTRAINT some_check CHECK (id > 0));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, bar BIGINT, CONSTRAINT some_check CHECK (is_positive(id)));
            CREATE INDEX foobar_bar_idx ON foobar(bar);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeIndexBuild},
		expectedPlanDDL: []string{
			"CREATE INDEX CONCURRENTLY foobar_bar_idx ON public.foobar USING btree (bar)",
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"some_check\"",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"some_check\" CHECK(is_positive(id)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"some_check\"",
		},
	},
	{
		name: "Change a check constraint to stop calling a function that stays and build an index",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, bar BIGINT, CONSTRAINT some_check CHECK (is_positive(id)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, bar BIGINT, CONSTRAINT some_check CHECK (id > 0));
            CREATE INDEX foobar_bar_idx ON foobar(bar);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeIndexBuild},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"some_check\"",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"some_check\" CHECK((id > 0)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"some_check\"",
			"CREATE INDEX CONCURRENTLY foobar_bar_idx ON public.foobar USING btree (bar)",
		},
	},
	{
		// Dropping the column first would take the constraint with it.
		name: "Change a check constraint that calls a function to stop reading a dropped column",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, bar BIGINT, CONSTRAINT some_check CHECK (is_positive(id) AND bar > 0));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_positive(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;
            CREATE TABLE foobar(id BIGINT, CONSTRAINT some_check CHECK (is_positive(id)));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"some_check\"",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"some_check\" CHECK(is_positive(id)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"some_check\"",
			"ALTER TABLE \"public\".\"foobar\" DROP COLUMN \"bar\"",
		},
	},
	{
		// The old expression may not hold for the column's new type, so the constraint is dropped before the change.
		name: "Change a check constraint that calls a function and the type of the column it reads",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION is_filled(p TEXT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p <> '';
            CREATE TABLE foobar(id INT, CONSTRAINT some_check CHECK (is_filled(id::TEXT)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION is_filled(p TEXT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p <> '';
            CREATE TABLE foobar(id TEXT, CONSTRAINT some_check CHECK (is_filled(id)));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock, diff.MigrationHazardTypeImpactsDatabasePerformance},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"some_check\"",
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"id\" SET DATA TYPE text COLLATE \"pg_catalog\".\"default\" using \"id\"::text",
			"ANALYZE \"public\".\"foobar\" (\"id\")",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"some_check\" CHECK(is_filled(id)) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"some_check\"",
		},
	},
	{
		// concat answers an empty string for NULL.
		name: "A check constraint that calls a built-in function does not back a column's NOT NULL",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar("Id" TEXT, CONSTRAINT some_check CHECK (concat("Id") IS NOT NULL));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar("Id" TEXT NOT NULL, CONSTRAINT some_check CHECK (concat("Id") IS NOT NULL));
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\" CHECK(\"Id\" IS NOT NULL) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\"",
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"Id\" SET NOT NULL",
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\"",
		},
	},
	{
		name: "A check constraint that calls a function of a NOT NULL test does not back a column's NOT NULL",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION "Flag"(p BOOLEAN) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN TRUE;
            CREATE TABLE foobar("Id" TEXT, CONSTRAINT some_check CHECK ("Flag"("Id" IS NOT NULL)));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION "Flag"(p BOOLEAN) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN TRUE;
            CREATE TABLE foobar("Id" TEXT NOT NULL, CONSTRAINT some_check CHECK ("Flag"("Id" IS NOT NULL)));
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\" CHECK(\"Id\" IS NOT NULL) NOT VALID",
			"ALTER TABLE \"public\".\"foobar\" VALIDATE CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\"",
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"Id\" SET NOT NULL",
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"pgmp_tmpnn_EBESExQVRheYGRobHB0eHw\"",
		},
	},
	{
		// PostgreSQL breaks the line right after the AND when a CASE follows it, and the NOT IN list
		// before it is a chain that has to stay nested.
		name: "Add a check constraint with a nested chain before a CASE",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, a INT, b INT, c INT, status TEXT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, a INT, b INT, c INT, status TEXT,
                CONSTRAINT some_check CHECK (a NOT IN (b, c) AND (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END)));
			`,
		},
	},
}

func TestCheckConstraintTestCases(t *testing.T) {
	runTestCases(t, checkConstraintCases)
}
