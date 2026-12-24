package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var indexAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar TEXT UNIQUE ,
                fizz INT
            );
            CREATE INDEX some_idx ON foobar USING hash (foo);
            CREATE UNIQUE INDEX some_other_idx ON foobar (bar DESC, fizz);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255),
                bar TEXT UNIQUE ,
                fizz INT
            );
            CREATE INDEX some_idx ON foobar USING hash (foo);
            CREATE UNIQUE INDEX some_other_idx ON foobar (bar DESC, fizz);
			`,
		},

		expectEmptyPlan: true,
	},
	{
		name: "Add a normal index",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
            CREATE INDEX some_idx ON schema_1.foobar(id DESC, foo);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a hash index",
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
            CREATE INDEX some_idx ON foobar USING hash (id);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a normal index with quoted names",
		oldSchemaDDL: []string{
			`
            CREATE TABLE "Foobar"(
                id INT PRIMARY KEY,
                "Foo" VARCHAR(255)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE "Foobar"(
                id INT PRIMARY KEY,
                "Foo" VARCHAR(255)
            );
            CREATE INDEX "Some_idx" ON "Foobar"(id, "Foo");
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a functional index",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
            CREATE INDEX some_idx ON schema_1.foobar(lower(foo));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a unique index",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
            CREATE UNIQUE INDEX some_unique_idx ON foobar(foo);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a primary key",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a unique constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT UNIQUE
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a primary key on NOT NULL column",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT NOT NULL
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT NOT NULL PRIMARY KEY
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a primary key when the index already exists",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_primary_key ON foobar(id);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_primary_key ON foobar(id);
            ALTER TABLE foobar ADD CONSTRAINT foobar_primary_key PRIMARY KEY USING INDEX foobar_primary_key;
			`,
		},
	},
	{
		name: "Add a unique constraint when the index already exists",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_unique_idx ON foobar(id);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_unique_idx ON foobar(id);
            ALTER TABLE foobar ADD CONSTRAINT foobar_unique_idx UNIQUE USING INDEX foobar_unique_idx;
			`,
		},
	},
	{
		name: "Add a primary key when the index already exists but has a name different to the constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_idx ON foobar(id);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_idx ON foobar(id);
            -- This renames the index
            ALTER TABLE foobar ADD CONSTRAINT foobar_primary_key PRIMARY KEY USING INDEX foobar_idx;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a unique constraint when the index already exists but has a name different to the constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_idx ON foobar(id);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_idx ON foobar(id);
            -- This renames the index
            ALTER TABLE foobar ADD CONSTRAINT foobar_unique_constraint UNIQUE USING INDEX foobar_idx;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a primary key when the index already exists but is not unique",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE INDEX foobar_idx ON foobar(id);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_primary_key ON foobar(id);
            ALTER TABLE foobar ADD CONSTRAINT foobar_primary_key PRIMARY KEY USING INDEX foobar_primary_key;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Add a unique constraint when the index already exists but is not unique",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE INDEX foobar_idx ON foobar(id);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
            CREATE UNIQUE INDEX foobar_idx ON foobar(id);
            ALTER TABLE foobar ADD CONSTRAINT foobar_unique_idx UNIQUE USING INDEX foobar_idx;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Delete a normal index",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
            CREATE INDEX some_inx ON schema_1.foobar(id, foo);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255)
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:        "Delete a normal index and columns (index dropped concurrently first)",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
            CREATE INDEX some_idx ON foobar(foo);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
		},
		expectedPlanDDL: []string{
			"DROP INDEX CONCURRENTLY \"public\".\"some_idx\"",
			"ALTER TABLE \"public\".\"foobar\" DROP COLUMN \"foo\"",
		},
	},
	{
		name: "Delete a normal index with quoted names",
		oldSchemaDDL: []string{
			`
            CREATE TABLE "Foobar"(
                id INT PRIMARY KEY,
                "Foo" VARCHAR(255)
            );
            CREATE INDEX "Some_idx" ON "Foobar"(id, "Foo");
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE "Foobar"(
                id INT PRIMARY KEY,
                "Foo" VARCHAR(255) NOT NULL
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Delete a unique index",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
            CREATE UNIQUE INDEX some_unique_idx ON foobar(foo);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Delete a primary key",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Delete a unique constraint",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT UNIQUE
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Add and delete a normal index (conflicting schemas)",
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
            CREATE INDEX some_idx ON schema_1.foobar(id, foo);

            CREATE SCHEMA schema_2;
            CREATE TABLE schema_2.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );

            CREATE SCHEMA schema_2;
            CREATE TABLE schema_2.foobar(
                id INT PRIMARY KEY,
                foo VARCHAR(255) NOT NULL
            );
            CREATE INDEX some_idx ON schema_2.foobar(id, foo);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Change an index (with a really long name) columns",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE UNIQUE INDEX some_idx_with_a_really_long_name_that_is_nearly_61_chars ON foobar(foo, bar)
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE UNIQUE INDEX some_idx_with_a_really_long_name_that_is_nearly_61_chars ON foobar(foo)
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Change indexes (conflicting schemas)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE UNIQUE INDEX some_idx ON foobar(foo, bar);

            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo BIGINT NOT NULL,
                bar TEXt NOT NULL
            );
            CREATE UNIQUE INDEX some_idx ON schema_1.foobar(foo, bar)
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE UNIQUE INDEX some_idx ON foobar(foo);

            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                id INT PRIMARY KEY,
                foo BIGINT NOT NULL,
                bar TEXt NOT NULL
            );
            CREATE UNIQUE INDEX some_idx ON schema_1.foobar(foo);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Change an index type",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE INDEX some_idx ON foobar (foo)
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE INDEX some_idx ON foobar USING hash (foo)
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Change an index column ordering",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE INDEX some_idx ON foobar (foo, bar)
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE INDEX some_idx ON foobar (foo DESC, bar)
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name:        "Delete columns and associated index",
		keptOptions: []string{"drop", "drop"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY,
                foo TEXT NOT NULL,
                bar BIGINT NOT NULL
            );
            CREATE UNIQUE INDEX some_idx ON foobar(foo, bar);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:        "Switch primary key and make old key nullable",
		keptOptions: []string{"change-type: foo::int"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT NOT NULL PRIMARY KEY,
                foo TEXT NOT NULL
            );
            CREATE UNIQUE INDEX some_idx ON foobar(foo);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo INT NOT NULL PRIMARY KEY
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeCorrectness,
		},
	},
	{
		name:        "Switch primary key with quoted name",
		keptOptions: []string{"change-type: foo::int"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE "Foobar"(
                "Id" INT NOT NULL PRIMARY KEY,
                foo TEXT NOT NULL
            );
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE "Foobar"(
                "Id" INT,
                foo INT NOT NULL PRIMARY KEY
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name:        "Switch primary key when the original primary key constraint has a non-default name",
		keptOptions: []string{"change-type: foo::int"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT NOT NULL,
                foo TEXT NOT NULL
            );
            CREATE UNIQUE INDEX unique_idx ON foobar(id);
            ALTER TABLE foobar ADD CONSTRAINT non_default_primary_key PRIMARY KEY USING INDEX unique_idx;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo INT NOT NULL PRIMARY KEY
            );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name:        "Alter primary key columns (name stays same)",
		keptOptions: []string{"change-type: foo::int"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT NOT NULL,
                foo TEXT NOT NULL
            );
            CREATE UNIQUE INDEX unique_idx ON foobar(id);
            ALTER TABLE foobar ADD CONSTRAINT non_default_primary_key PRIMARY KEY USING INDEX unique_idx;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo INT NOT NULL
            );
            CREATE UNIQUE INDEX unique_idx ON foobar(id, foo);
            ALTER TABLE foobar ADD CONSTRAINT non_default_primary_key PRIMARY KEY USING INDEX unique_idx;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeCorrectness,
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Alter index columns (index replacement and prioritized builds)",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(
                foo TEXT,
                bar INT
            );
            CREATE INDEX some_idx_with_a_very_long_name ON foobar(foo);
            CREATE INDEX old_idx ON foobar(bar);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(
                foo TEXT,
                bar INT
            );
            CREATE INDEX some_idx_with_a_very_long_name ON foobar(foo, bar);
            CREATE INDEX new_idx ON foobar(bar);
		`},
		expectedPlanDDL: []string{
			"ALTER INDEX \"public\".\"some_idx_with_a_very_long_name\" RENAME TO \"pgmp_tmpidx_some_idx_with_a_very_long_na_EBESExQVRheYGRobHB0eHw\"",
			"CREATE INDEX CONCURRENTLY new_idx ON public.foobar USING btree (bar)",
			"CREATE INDEX CONCURRENTLY some_idx_with_a_very_long_name ON public.foobar USING btree (foo, bar)",
			"DROP INDEX CONCURRENTLY \"public\".\"old_idx\"",
			"DROP INDEX CONCURRENTLY \"public\".\"pgmp_tmpidx_some_idx_with_a_very_long_na_EBESExQVRheYGRobHB0eHw\"",
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "refuse to re-create an expression index around a function the plan drops",
		oldSchemaDDL: []string{
			`
            CREATE FUNCTION bucket(p INT) RETURNS INT
                LANGUAGE sql IMMUTABLE
                RETURN p / 10;

            CREATE TABLE foobar(id INT);
            CREATE INDEX foobar_bucket_idx ON foobar (bucket(id));
		`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION bucket(p INT) RETURNS BIGINT
                LANGUAGE sql IMMUTABLE
                RETURN p / 10;

            CREATE TABLE foobar(id INT);
            CREATE INDEX foobar_bucket_idx ON foobar (bucket(id));
		`},
		// Rebuilding the index takes as long as the table is large, so the plan names the function
		// and the index instead.
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: "index \"foobar_bucket_idx\"",
	},
	{
		// PostgreSQL stores an IN list whose items read columns, and a row IS DISTINCT FROM, as a chain
		// of binary ORs nested to the left, and pg_get_indexdef prints that chain with every
		// parenthesis; the grammar flattens it back into one OR, so an index created from the printed
		// text would hold a different expression or predicate.
		name: "Add indexes whose expressions and predicates compare values with lists of columns and compare rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT, e INT, f INT);
            CREATE INDEX a_in_bcd ON foobar ((a IN (b, c, d))) WHERE (a, b, c) IS DISTINCT FROM (d, e, f);
            CREATE INDEX abc_differs ON foobar (((a, b, c) IS DISTINCT FROM (d, e, f))) WHERE a IN (b, c, d);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		// PostgreSQL prints a CASE over several lines, so the definition of such an index is not one line.
		name: "Add indexes whose definitions span several lines",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE NOT (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END);
            CREATE UNIQUE INDEX foobar_closed_key ON foobar (id, (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END));
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name:         "Add an index whose definition spans several lines together with its table",
		oldSchemaDDL: nil,
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE NOT (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END);
			`,
		},
	},
	{
		name: "Change the predicate of an index whose definition spans several lines",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE NOT (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE NOT (CASE status
                WHEN 'open' THEN false
                WHEN 'paused' THEN false
                WHEN 'closed' THEN true
                END);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		name: "Drop an index whose definition spans several lines",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE NOT (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Keep indexes whose definitions span several lines",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE NOT (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END);
            CREATE UNIQUE INDEX foobar_closed_key ON foobar (id, (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END));
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE NOT (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END);
            CREATE UNIQUE INDEX foobar_closed_key ON foobar (id, (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END));
			`,
		},
		expectEmptyPlan: true,
	},
	{
		// PostgreSQL breaks the line right after the OR when a CASE follows it, and the IN list before it
		// is a chain that has to stay nested.
		name: "Add an index whose predicate has a nested chain before a CASE",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, a INT, b INT, c INT, status TEXT);
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, a INT, b INT, c INT, status TEXT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE a IN (b, c) OR (CASE status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END);
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexBuild,
		},
	},
	{
		// The table is never without a unique index: this one does not read the column that changes.
		name: "Replace a unique index beside a column whose type changes",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, kind INT, amount INT);
            CREATE UNIQUE INDEX foobar_key ON foobar (id) WHERE kind > 0;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, kind INT, amount BIGINT);
            CREATE UNIQUE INDEX foobar_key ON foobar (id, kind) WHERE kind > 0;
		`},
		expectedPlanDDL: []string{
			"ALTER INDEX \"public\".\"foobar_key\" RENAME TO \"pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw\"",
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"amount\" SET DATA TYPE bigint using \"amount\"::bigint",
			"ANALYZE \"public\".\"foobar\" (\"amount\")",
			"CREATE UNIQUE INDEX CONCURRENTLY foobar_key ON public.foobar USING btree (id, kind) WHERE (kind > 0)",
			"DROP INDEX CONCURRENTLY \"public\".\"pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw\"",
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Replace a unique index of a varchar column that gets longer",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, code VARCHAR(10));
            CREATE UNIQUE INDEX foobar_key ON foobar (code);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, code VARCHAR(20));
            CREATE UNIQUE INDEX foobar_key ON foobar (code) INCLUDE (id);
		`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."foobar_key" RENAME TO "pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."foobar" ALTER COLUMN "code" SET DATA TYPE character varying(20) COLLATE "pg_catalog"."default" using "code"::character varying(20)`,
			`ANALYZE "public"."foobar" ("code")`,
			`CREATE UNIQUE INDEX CONCURRENTLY foobar_key ON public.foobar USING btree (code) INCLUDE (id)`,
			`DROP INDEX CONCURRENTLY "public"."pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Replace a unique index of an integer column that gets wider",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount INT);
            CREATE UNIQUE INDEX foobar_key ON foobar (amount);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount BIGINT);
            CREATE UNIQUE INDEX foobar_key ON foobar (amount) INCLUDE (id);
		`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."foobar_key" RENAME TO "pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."foobar" ALTER COLUMN "amount" SET DATA TYPE bigint using "amount"::bigint`,
			`ANALYZE "public"."foobar" ("amount")`,
			`CREATE UNIQUE INDEX CONCURRENTLY foobar_key ON public.foobar USING btree (amount) INCLUDE (id)`,
			`DROP INDEX CONCURRENTLY "public"."pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:        "Replace a unique index that only includes a column whose values change",
		keptOptions: []string{`change-type: "amount"::integer`},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount NUMERIC);
            CREATE UNIQUE INDEX foobar_key ON foobar (id) INCLUDE (amount);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount INT);
            CREATE UNIQUE INDEX foobar_key ON foobar (id);
		`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."foobar_key" RENAME TO "pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."foobar" ALTER COLUMN "amount" SET DATA TYPE integer using "amount"::integer`,
			`ANALYZE "public"."foobar" ("amount")`,
			`CREATE UNIQUE INDEX CONCURRENTLY foobar_key ON public.foobar USING btree (id)`,
			`DROP INDEX CONCURRENTLY "public"."pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:        "Name the time without uniqueness when a replaced unique index goes first",
		keptOptions: []string{`change-type: "amount"::integer`},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount NUMERIC);
            CREATE UNIQUE INDEX foobar_key ON foobar (amount);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount INT);
            CREATE UNIQUE INDEX foobar_key ON foobar (amount) INCLUDE (id);
		`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."foobar_key" RENAME TO "pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
			`DROP INDEX CONCURRENTLY "public"."pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."foobar" ALTER COLUMN "amount" SET DATA TYPE integer using "amount"::integer`,
			`ANALYZE "public"."foobar" ("amount")`,
			`CREATE UNIQUE INDEX CONCURRENTLY foobar_key ON public.foobar USING btree (amount) INCLUDE (id)`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeCorrectness,
		},
	},
	{
		name:        "Name the time without uniqueness when a primary key whose values change is replaced",
		keptOptions: []string{`change-type: "amount"::integer`},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, amount NUMERIC, CONSTRAINT foobar_key PRIMARY KEY (amount));
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT NOT NULL, amount INT NOT NULL, CONSTRAINT foobar_key PRIMARY KEY (amount, id));
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeCorrectness,
		},
	},
	{
		name:        "Drop a unique index of a column whose values change",
		keptOptions: []string{`change-type: "amount"::integer`},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount NUMERIC);
            CREATE UNIQUE INDEX foobar_key ON foobar (amount);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, amount INT);
		`},
		expectedPlanDDL: []string{
			`DROP INDEX CONCURRENTLY "public"."foobar_key"`,
			`ALTER TABLE "public"."foobar" ALTER COLUMN "amount" SET DATA TYPE integer using "amount"::integer`,
			`ANALYZE "public"."foobar" ("amount")`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:        "Keep a unique index and name the risk when the plan cannot tell what a cast does",
		keptOptions: []string{`change-type: "code"::text`},
		oldSchemaDDL: []string{`
            CREATE TYPE mood AS ENUM ('sad', 'happy');
            CREATE TABLE foobar(id INT, code mood);
            CREATE UNIQUE INDEX foobar_key ON foobar (code);
		`},
		newSchemaDDL: []string{`
            CREATE TYPE mood AS ENUM ('sad', 'happy');
            CREATE TABLE foobar(id INT, code TEXT);
            CREATE UNIQUE INDEX foobar_key ON foobar (code) INCLUDE (id);
		`},
		expectedPlanDDL: []string{
			`ALTER INDEX "public"."foobar_key" RENAME TO "pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
			`ALTER TABLE "public"."foobar" ALTER COLUMN "code" SET DATA TYPE text COLLATE "pg_catalog"."default" using "code"::text`,
			`ANALYZE "public"."foobar" ("code")`,
			`CREATE UNIQUE INDEX CONCURRENTLY foobar_key ON public.foobar USING btree (code) INCLUDE (id)`,
			`DROP INDEX CONCURRENTLY "public"."pgmp_tmpidx_foobar_key_EBESExQVRheYGRobHB0eHw"`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeCorrectness,
		},
	},
	{
		// PostgreSQL drops an index together with a column that only its predicate or an expression reads.
		name:        "Drop columns that only the predicate and the expression of dropped indexes read",
		keptOptions: []string{"drop", "drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, is_open BOOLEAN, amount INT);
            CREATE INDEX foobar_open_idx ON foobar (id) WHERE is_open;
            CREATE INDEX foobar_amount_idx ON foobar ((amount * 10));
		`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT);`},
		expectedPlanDDL: []string{
			"DROP INDEX CONCURRENTLY \"public\".\"foobar_amount_idx\"",
			"DROP INDEX CONCURRENTLY \"public\".\"foobar_open_idx\"",
			"ALTER TABLE \"public\".\"foobar\" DROP COLUMN \"amount\"",
			"ALTER TABLE \"public\".\"foobar\" DROP COLUMN \"is_open\"",
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name: "Add a column to a table with an index whose expression reads the whole row",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT);
            CREATE FUNCTION id_of(f foobar) RETURNS INT LANGUAGE plpgsql IMMUTABLE AS $$ BEGIN RETURN f.id; END $$;
            CREATE UNIQUE INDEX foobar_key ON foobar (id_of(foobar));
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, kind INT);
            CREATE FUNCTION id_of(f foobar) RETURNS INT LANGUAGE plpgsql IMMUTABLE AS $$ BEGIN RETURN f.id; END $$;
            CREATE UNIQUE INDEX foobar_key ON foobar (id_of(foobar));
		`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD COLUMN \"kind\" integer",
		},
	},
}

func TestIndexTestCases(t *testing.T) {
	runTestCases(t, indexAcceptanceTestCases)
}
