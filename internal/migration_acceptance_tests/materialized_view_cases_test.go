package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var materializedViewAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar VARCHAR(255) UNIQUE,
                buzz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE buzz = true;

            CREATE MATERIALIZED VIEW foobar_count AS
                SELECT COUNT(*) as total_count 
                FROM foobar;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar VARCHAR(255) UNIQUE,
                buzz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE buzz = true;

            CREATE MATERIALIZED VIEW foobar_count AS
                SELECT COUNT(*) as total_count 
                FROM foobar;
			`,
		},
		expectEmptyPlan: true,
	},
	{
		name: "Add materialized view",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar DECIMAL(10,2),
                buzz INT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar DECIMAL(10,2),
                buzz INT
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE bar > 100.00;
			`,
		},
	},
	{
		name: "Add recursive materialized view",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                parent_id INT REFERENCES foobar(id)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                parent_id INT REFERENCES foobar(id)
            );

            CREATE MATERIALIZED VIEW foobar_hierarchy AS
                WITH RECURSIVE hierarchy AS (
                    SELECT id, foo, parent_id, 0 as level
                    FROM foobar 
                    WHERE parent_id IS NULL
                    UNION ALL
                    SELECT f.id, f.foo, f.parent_id, h.level + 1
                    FROM foobar f
                    JOIN hierarchy h ON f.parent_id = h.id
                )
                SELECT * FROM hierarchy;
			`,
		},
	},
	{
		name:         "Add materialized view with dependent table",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo INT NOT NULL,
                bar DECIMAL(10,2),
                buzz VARCHAR(50) DEFAULT 'pending'
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE buzz = 'pending';
			`,
		},
	},
	{
		name: "Add materialized view with dependent column",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar VARCHAR(100)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar VARCHAR(100),
                buzz DECIMAL(10,2)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar, buzz 
                FROM foobar;
			`,
		},
	},
	{
		name: "Drop materialized view",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT,
                buzz VARCHAR(100)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE bar < 10;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT,
                buzz VARCHAR(100)
            );
			`,
		},
	},
	{
		name: "Drop materialized view and underlying table",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar TIMESTAMP DEFAULT CURRENT_TIMESTAMP
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE bar > CURRENT_DATE - INTERVAL '7 days';
			`,
		},
		newSchemaDDL: nil,
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name: "Drop materialized view and underlying column",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT,
                buzz VARCHAR(255),
                fizz TIMESTAMP DEFAULT CURRENT_TIMESTAMP
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar, buzz 
                FROM foobar;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT,
                fizz TIMESTAMP DEFAULT CURRENT_TIMESTAMP
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name: "Recreate materialized view due to table recreation (unpartitioned to partitioned)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo INT,
                bar DECIMAL(10,2),
                buzz DATE
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT DATE_TRUNC('month', buzz) as month, SUM(bar) as total
                FROM foobar 
                GROUP BY DATE_TRUNC('month', buzz);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo INT,
                bar DECIMAL(10,2),
                buzz DATE,
                PRIMARY KEY (id, buzz)
            ) PARTITION BY RANGE (buzz);

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT DATE_TRUNC('month', buzz) as month, SUM(bar) as total
                FROM foobar 
                GROUP BY DATE_TRUNC('month', buzz);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name: "Recreate materialized view due dependent table changing",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar DECIMAL(10,2)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT foo, AVG(bar) as avg_bar
                FROM foobar 
                GROUP BY foo;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE bar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar DECIMAL(10,2)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT foo, AVG(bar) as avg_bar
                FROM bar 
                GROUP BY foo;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name: "Recreate materialized view due to dependent column changing",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                bar TIMESTAMP,
                foo VARCHAR(255),
                old_buzz VARCHAR(50)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, old_buzz as buzz
                FROM foobar 
                WHERE old_buzz = 'active';
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                bar TIMESTAMP,
                foo VARCHAR(255),
                new_buzz VARCHAR(50)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, new_buzz as buzz
                FROM foobar 
                WHERE new_buzz = 'active';
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name: "alter - add column and change condition",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                bar TIMESTAMP,
                foo VARCHAR(255)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo
                FROM foobar 
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                bar TIMESTAMP,
                foo VARCHAR(255)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar
                FROM foobar 
                WHERE bar < CURRENT_TIMESTAMP
			`,
		},
	},
	{
		name: "alter - removing select column",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar VARCHAR(255),
                buzz VARCHAR(255),
                fizz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE fizz = true;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar VARCHAR(255),
                buzz VARCHAR(255),
                fizz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT foo, bar
                FROM foobar 
                WHERE fizz = true;
			`,
		},
	},
	{
		name: "alter - add fill factor option",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT,
                buzz TIMESTAMP DEFAULT CURRENT_TIMESTAMP
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT foo, bar, buzz 
                FROM foobar 
                WHERE buzz > CURRENT_DATE - INTERVAL '1 day';
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT,
                buzz TIMESTAMP DEFAULT CURRENT_TIMESTAMP
            );

            CREATE MATERIALIZED VIEW foobar_view WITH (fillfactor = 70) AS
                SELECT foo, bar, buzz 
                FROM foobar 
                WHERE buzz > CURRENT_DATE - INTERVAL '1 day';
			`,
		},
	},
	{
		name: "alter - change autovacuum option",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo INT NOT NULL,
                bar VARCHAR(50) DEFAULT 'pending',
                buzz DECIMAL(10,2) CHECK (buzz > 0)
            );

            CREATE MATERIALIZED VIEW foobar_view WITH (autovacuum_enabled = true) AS
                SELECT id, foo, buzz 
                FROM foobar 
                WHERE bar = 'pending';
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo INT NOT NULL,
                bar VARCHAR(50) DEFAULT 'pending',
                buzz DECIMAL(10,2) CHECK (buzz > 0)
            );

            CREATE MATERIALIZED VIEW foobar_view WITH (autovacuum_enabled = false) AS
                SELECT id, foo, buzz 
                FROM foobar 
                WHERE bar = 'pending';
			`,
		},
	},
	{
		name: "alter - add log_autovacuum_min_duration option",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar DECIMAL(10,2) CHECK (bar > 0),
                buzz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE buzz = true;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL,
                bar DECIMAL(10,2) CHECK (bar > 0),
                buzz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view WITH (log_autovacuum_min_duration = 1000) AS
                SELECT id, foo, bar 
                FROM foobar 
                WHERE buzz = true;
			`,
		},
	},
	{
		name: "alter - remove toast_tuple_target option",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT CHECK (bar >= 0),
                buzz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view WITH (toast_tuple_target = 2048) AS
                SELECT id, foo, bar
                FROM foobar
                WHERE buzz = true;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar INT CHECK (bar >= 0),
                buzz BOOLEAN DEFAULT true
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo, bar
                FROM foobar
                WHERE buzz = true;
			`,
		},
	},
	{
		name: "Add materialized view with index",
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
                foo VARCHAR(255)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo FROM foobar;

            CREATE INDEX foobar_view_foo_idx ON foobar_view(foo);
			`,
		},
		// No hazards - index build hazard stripped when materialized view is new
	},
	{
		name: "Drop materialized view with index",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo FROM foobar;

            CREATE INDEX foobar_view_foo_idx ON foobar_view(foo);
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
		// No IndexDropped hazard - handled by DROP MATERIALIZED VIEW cascade
	},
	{
		name: "Drop materialized view with index and underlying table",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT id, foo FROM foobar;

            CREATE INDEX foobar_view_foo_idx ON foobar_view(foo);
			`,
		},
		newSchemaDDL: nil,
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name: "create a materialized view that reads a view created in the same plan",
		oldSchemaDDL: []string{
			``,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo VARCHAR(255));
            CREATE VIEW foobar_view AS SELECT id, foo FROM foobar;
            CREATE MATERIALIZED VIEW foobar_mv AS SELECT id FROM foobar_view;
			`,
		},
		// The materialized view's defining query is resolved at CREATE time, and it reads a view:
		// the dependency kind, not just the name, decides which vertex the dependency is emitted by.
		expectedPlanDDL: []string{
			"CREATE TABLE \"public\".\"foobar\" (\n\t\"id\" integer,\n\t\"foo\" character varying(255) COLLATE \"pg_catalog\".\"default\"\n)",
			"ALTER TABLE \"public\".\"foobar\" OWNER TO \"postgres\"",
			"CREATE VIEW \"public\".\"foobar_view\" AS\n SELECT id,\n    foo\n   FROM foobar;",
			"ALTER VIEW \"public\".\"foobar_view\" OWNER TO \"postgres\"",
			"CREATE MATERIALIZED VIEW \"public\".\"foobar_mv\" AS\n SELECT id\n   FROM foobar_view\nWITH NO DATA",
			"REFRESH MATERIALIZED VIEW \"public\".\"foobar_mv\"",
			"ALTER MATERIALIZED VIEW \"public\".\"foobar_mv\" OWNER TO \"postgres\"",
		},
	},
	{
		name: "no-op - materialized view definition with an unnamed union column",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT x.id, x.kind
                FROM (
                    SELECT id, 'credit'::text AS kind FROM foobar
                    UNION ALL
                    SELECT id, 'incentive' FROM foobar
                ) x;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY
            );

            CREATE MATERIALIZED VIEW foobar_view AS
                SELECT x.id, x.kind
                FROM (
                    SELECT id, 'credit'::text AS kind FROM foobar
                    UNION ALL
                    SELECT id, 'incentive' FROM foobar
                ) x;
			`,
		},
		// A materialized view cannot be created in pg_temp, so its canonical
		// definition is taken through a temporary view over the same query.
		expectEmptyPlan: true,
	},
	{
		name:  "re-create a materialized view whose column type changes with its grants, comment and owner, and the view that reads it with its own",
		roles: []string{"reader", "view_owner"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id, foo
                FROM foobar;
            ALTER MATERIALIZED VIEW foobar_mv OWNER TO view_owner;
            GRANT SELECT ON foobar_mv TO reader;
            COMMENT ON MATERIALIZED VIEW foobar_mv IS 'materialized';
            COMMENT ON COLUMN foobar_mv.id IS 'the id';

            CREATE VIEW foobar_mv_reader WITH (security_barrier = true) AS
                SELECT id
                FROM foobar_mv;
            ALTER VIEW foobar_mv_reader OWNER TO view_owner;
            GRANT SELECT ON foobar_mv_reader TO reader;
            COMMENT ON VIEW foobar_mv_reader IS 'reader';
            COMMENT ON COLUMN foobar_mv_reader.id IS 'the reader id';
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id::BIGINT AS id, foo
                FROM foobar;
            ALTER MATERIALIZED VIEW foobar_mv OWNER TO view_owner;
            GRANT SELECT ON foobar_mv TO reader;
            COMMENT ON MATERIALIZED VIEW foobar_mv IS 'materialized';
            COMMENT ON COLUMN foobar_mv.id IS 'the id';

            CREATE VIEW foobar_mv_reader WITH (security_barrier = true) AS
                SELECT id
                FROM foobar_mv;
            ALTER VIEW foobar_mv_reader OWNER TO view_owner;
            GRANT SELECT ON foobar_mv_reader TO reader;
            COMMENT ON VIEW foobar_mv_reader IS 'reader';
            COMMENT ON COLUMN foobar_mv_reader.id IS 'the reader id';
		`},
		// Both relations are dropped and created again, and each comes back with everything it
		// carried: the database after the plan matches the target's dump.
	},
	{
		name: "re-create a materialized view a SQL-standard function body reads",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT PRIMARY KEY, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id, foo
                FROM foobar
                WHERE id > 0;

            CREATE FUNCTION foobar_mv_count() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COUNT(*) FROM foobar_mv WHERE id > 0;
                END;
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT PRIMARY KEY, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id, foo
                FROM foobar
                WHERE id >= 0;

            CREATE FUNCTION foobar_mv_count() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COUNT(*) FROM foobar_mv WHERE id > 0;
                END;
		`},
		// The materialized view is re-created, and the function body that reads it is unchanged. The
		// body's dependency blocks the DROP, so the plan drops the function first and creates it
		// again after the materialized view comes back.
	},
	{
		name: "re-create a materialized view a SQL-standard function body reads, and a policy calls the function",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT PRIMARY KEY, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id, foo
                FROM foobar
                WHERE id > 0;

            CREATE FUNCTION foobar_mv_count() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COUNT(*) FROM foobar_mv WHERE id > 0;
                END;

            CREATE POLICY p ON foobar USING (foobar_mv_count() > 0);
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT PRIMARY KEY, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id, foo
                FROM foobar
                WHERE id >= 0;

            CREATE FUNCTION foobar_mv_count() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COUNT(*) FROM foobar_mv WHERE id > 0;
                END;

            CREATE POLICY p ON foobar USING (foobar_mv_count() > 0);
		`},
		// The re-created materialized view blocks the drop of the function whose body reads it, so
		// the plan drops and creates the function too. The policy calls that function, so it is
		// released before the drop and restored after the create.
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
	},
	{
		name: "a function body that starts reading a re-created materialized view is replaced in place, not dropped",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT PRIMARY KEY, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id, foo
                FROM foobar
                WHERE id > 0;

            CREATE FUNCTION foobar_mv_count() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COUNT(*) FROM foobar WHERE id > 0;
                END;

            CREATE POLICY p ON foobar USING (foobar_mv_count() > 0);
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT PRIMARY KEY, foo INT);

            CREATE MATERIALIZED VIEW foobar_mv AS
                SELECT id, foo
                FROM foobar
                WHERE id >= 0;

            CREATE FUNCTION foobar_mv_count() RETURNS bigint
                LANGUAGE sql
                BEGIN ATOMIC
                    SELECT COUNT(*) FROM foobar_mv WHERE id > 0;
                END;

            CREATE POLICY p ON foobar USING (foobar_mv_count() > 0);
		`},
		// Only the new body reads the re-created materialized view, so the old body does not block
		// its drop. The function is replaced in place after the view comes back instead of being
		// dropped and created again.
	},
	{
		name:  "grant SELECT on a materialized view",
		roles: []string{"reader"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);
            CREATE MATERIALIZED VIEW foobar_mv AS SELECT id FROM foobar;
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);
            CREATE MATERIALIZED VIEW foobar_mv AS SELECT id FROM foobar;
            GRANT SELECT ON foobar_mv TO reader;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAuthzUpdate},
		expectedPlanDDL:     []string{"GRANT SELECT ON \"public\".\"foobar_mv\" TO \"reader\""},
	},
	{
		// PostgreSQL stores an IN list whose items read columns, and a row IS DISTINCT FROM, as a chain
		// of binary ORs nested to the left (a NOT IN list as such a chain of ANDs); the grammar flattens
		// it when the definition is parsed, so a materialized view created from printed text that does
		// not keep the nesting would hold a different query.
		name: "Create a materialized view that compares values with lists of columns and compares rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);
            CREATE MATERIALIZED VIEW comparisons AS
                SELECT a IN (b, c, d) AS a_in_bcd,
                       a NOT IN (d, e, f) AS a_not_in_def,
                       (a, b, c) IS DISTINCT FROM (d, e, f) AS abc_differs
                FROM foobar
                WHERE a IS NULL OR (a, b, c) IS DISTINCT FROM (d, e, f);
			`,
		},
	},
}

func TestMaterializedViewTestCases(t *testing.T) {
	runTestCases(t, materializedViewAcceptanceTestCases)
}
