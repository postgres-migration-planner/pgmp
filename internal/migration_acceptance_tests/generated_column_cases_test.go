package migration_acceptance_tests

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	// setExpressionMinServerVersion is the first server with ALTER COLUMN ... SET EXPRESSION.
	setExpressionMinServerVersion = 170000
	// virtualColumnMinServerVersion is the first server with virtual generated columns.
	virtualColumnMinServerVersion = 180000
	// dropExpressionMinServerVersion is the first server on which a stored generated column can become a plain one.
	dropExpressionMinServerVersion = 150000
)

// rewriteHazards are the hazards of rewriting a stored column and collecting its statistics again.
var rewriteHazards = []diff.MigrationHazardType{
	diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
	diff.MigrationHazardTypeImpactsDatabasePerformance,
}

// changedStoredExpressionCases change the expression of a stored generated column in place. A server
// without SET EXPRESSION refuses each of them by the column's name.
var changedStoredExpressionCases = []acceptanceTestCase{
	{
		name:         "Change the expression of a stored column",
		keptOptions:  []string{"set-expression"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) STORED);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id + id) STORED);`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"doubled\" SET EXPRESSION AS ((id + id))",
			"ANALYZE \"public\".\"foobar\" (\"doubled\")",
		},
		expectedHazardTypes: rewriteHazards,
	},
	{
		name:         "Change the expression of a stored column on a table with a check constraint",
		keptOptions:  []string{"set-expression"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT CHECK (id > 0), doubled INT GENERATED ALWAYS AS (id * 2) STORED);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT CHECK (id > 0), doubled INT GENERATED ALWAYS AS (id + id) STORED);`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"doubled\" SET EXPRESSION AS ((id + id))",
			"ANALYZE \"public\".\"foobar\" (\"doubled\")",
		},
		expectedHazardTypes: rewriteHazards,
	},
	{
		name:        "Change the expression of a stored column with everything that can depend on it",
		keptOptions: []string{"set-expression"},
		roles:       []string{"reader"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                "Doubled" INT GENERATED ALWAYS AS (id * 2) STORED NOT NULL,
                CONSTRAINT doubled_is_positive CHECK ("Doubled" > 0)
            );
            COMMENT ON COLUMN foobar."Doubled" IS 'twice the id';
            CREATE INDEX doubled_idx ON foobar ("Doubled") WHERE "Doubled" > 10;
            CREATE UNIQUE INDEX doubled_key ON foobar ("Doubled");
            GRANT SELECT ("Doubled") ON foobar TO reader;
            CREATE POLICY doubled_policy ON foobar USING ("Doubled" > 1);
            CREATE VIEW doubles AS SELECT "Doubled" FROM foobar;
            CREATE FUNCTION doubled_sum() RETURNS BIGINT LANGUAGE sql STABLE
                BEGIN ATOMIC SELECT sum("Doubled") FROM foobar; END;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                "Doubled" INT GENERATED ALWAYS AS (id + id) STORED NOT NULL,
                CONSTRAINT doubled_is_positive CHECK ("Doubled" > 0)
            );
            COMMENT ON COLUMN foobar."Doubled" IS 'twice the id';
            CREATE INDEX doubled_idx ON foobar ("Doubled") WHERE "Doubled" > 10;
            CREATE UNIQUE INDEX doubled_key ON foobar ("Doubled");
            GRANT SELECT ("Doubled") ON foobar TO reader;
            CREATE POLICY doubled_policy ON foobar USING ("Doubled" > 1);
            CREATE VIEW doubles AS SELECT "Doubled" FROM foobar;
            CREATE FUNCTION doubled_sum() RETURNS BIGINT LANGUAGE sql STABLE
                BEGIN ATOMIC SELECT sum("Doubled") FROM foobar; END;
			`,
		},
		// PostgreSQL rebuilds the indexes and rechecks the constraint itself, and nothing that reads the
		// column has to be re-created around it.
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"Doubled\" SET EXPRESSION AS ((id + id))",
			"ANALYZE \"public\".\"foobar\" (\"Doubled\")",
		},
		expectedHazardTypes: rewriteHazards,
	},
	{
		name:         "Change the expression of a stored column to call an added function",
		keptOptions:  []string{"set-expression"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) STORED);`},
		newSchemaDDL: []string{
			`
            CREATE FUNCTION twice(p INT) RETURNS INT LANGUAGE sql IMMUTABLE RETURN p * 2;
            CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (twice(id)) STORED);
			`,
		},
		expectedHazardTypes: rewriteHazards,
	},
	{
		name:         "Change the expression and the comment of a stored column",
		keptOptions:  []string{"set-expression"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) STORED); COMMENT ON COLUMN foobar.doubled IS 'old';`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id + id) STORED); COMMENT ON COLUMN foobar.doubled IS 'new';`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"doubled\" SET EXPRESSION AS ((id + id))",
			"ANALYZE \"public\".\"foobar\" (\"doubled\")",
			"COMMENT ON COLUMN \"public\".\"foobar\".\"doubled\" IS 'new'",
		},
		expectedHazardTypes: rewriteHazards,
	},
}

// renamedReadColumnCases have a stop for the column that a generated one reads. The rename changes the expression
// by itself, so every server can do it.
var renamedReadColumnCases = []acceptanceTestCase{
	{
		name:         "Rename the column that the expression of a stored column reads",
		keptOptions:  []string{`rename-to "after_col"`},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, before_col INT, total INT GENERATED ALWAYS AS (id + before_col) STORED);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, after_col INT, total INT GENERATED ALWAYS AS (id + after_col) STORED);`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" RENAME COLUMN \"before_col\" TO \"after_col\"",
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
}

// recreatedReadColumnCases need SET EXPRESSION for the option they keep.
var recreatedReadColumnCases = []acceptanceTestCase{
	{
		name:         "Change the expression of a stored column to read an added column instead of a dropped one",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, before_col INT, total INT GENERATED ALWAYS AS (id + before_col) STORED);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, total INT GENERATED ALWAYS AS (id + after_col) STORED, after_col INT);`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD COLUMN \"after_col\" integer",
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"total\" SET EXPRESSION AS ((id + after_col))",
			"ANALYZE \"public\".\"foobar\" (\"total\")",
			"ALTER TABLE \"public\".\"foobar\" DROP COLUMN \"before_col\"",
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
}

// plainAndStoredColumnCases make a plain column a stored generated one, or the other way round.
var plainAndStoredColumnCases = []acceptanceTestCase{
	{
		name:         "Make a plain column a stored generated one",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE bet (amount NUMERIC NOT NULL, multiplier NUMERIC NOT NULL, payout NUMERIC NOT NULL);`},
		newSchemaDDL: []string{`
            CREATE TABLE bet (amount NUMERIC NOT NULL, multiplier NUMERIC NOT NULL,
                payout NUMERIC GENERATED ALWAYS AS (amount * multiplier) STORED NOT NULL);
		`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."bet" DROP COLUMN "payout"`,
			`ALTER TABLE "public"."bet" ADD COLUMN "payout" numeric GENERATED ALWAYS AS ((amount * multiplier)) STORED NOT NULL`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
	{
		name:         "Make a stored generated column a plain one",
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) STORED);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT);`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" ALTER COLUMN "doubled" DROP EXPRESSION`,
		},
	},
	{
		name:        "Make a stored generated column a plain one and change everything else about it",
		keptOptions: []string{"drop"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, gone INT, doubled INT GENERATED ALWAYS AS (id * gone) STORED);
            COMMENT ON COLUMN foobar.doubled IS 'computed';
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id BIGINT, doubled BIGINT NOT NULL DEFAULT 7);
            COMMENT ON COLUMN foobar.doubled IS 'entered';
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name: "Make a stored generated column a plain one together with the drop of the function it calls",
		oldSchemaDDL: []string{`
            CREATE FUNCTION doubled(p INT) RETURNS INT LANGUAGE sql IMMUTABLE RETURN p * 2;
            CREATE TABLE foobar(id INT, bar INT GENERATED ALWAYS AS (doubled(id)) STORED);
		`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, bar INT);`},
	},
	{
		name:        "Make a plain column a stored one that calls an added function and reads an added column",
		keptOptions: []string{"drop-and-create"},
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, bar INT DEFAULT 3);
		`},
		newSchemaDDL: []string{`
            CREATE FUNCTION doubled(p INT) RETURNS INT LANGUAGE sql IMMUTABLE RETURN p * 2;
            CREATE TABLE foobar(id INT, bar BIGINT GENERATED ALWAYS AS (doubled(zoo)) STORED, zoo INT);
		`},
		// A column that is added goes to the end.
		expectedDBSchemaDDL: []string{`
            CREATE FUNCTION doubled(p INT) RETURNS INT LANGUAGE sql IMMUTABLE RETURN p * 2;
            CREATE TABLE foobar(id INT, zoo INT, bar BIGINT GENERATED ALWAYS AS (doubled(zoo)) STORED);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
	{
		name:         "Swap which one of two columns is generated",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2) STORED);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(a INT GENERATED ALWAYS AS (b / 2) STORED, b INT);`},
		expectedDBSchemaDDL: []string{
			`CREATE TABLE foobar(b INT, a INT GENERATED ALWAYS AS (b / 2) STORED);`,
		},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" ALTER COLUMN "b" DROP EXPRESSION`,
			`ALTER TABLE "public"."foobar" DROP COLUMN "a"`,
			`ALTER TABLE "public"."foobar" ADD COLUMN "a" integer GENERATED ALWAYS AS ((b / 2)) STORED`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
	{
		name:         "Make a serial column a stored generated one",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, number SERIAL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, number INT GENERATED ALWAYS AS (id + 1) STORED);`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
		},
	},
	{
		name:         "Make an identity column a stored generated one",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, number INT GENERATED ALWAYS AS IDENTITY);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, number INT GENERATED ALWAYS AS (id + 1) STORED);`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
		},
	},
	{
		name:         "Make a plain column a stored one with everything that can depend on it",
		keptOptions:  []string{"drop-and-create"},
		roles:        []string{"reader"},
		oldSchemaDDL: []string{fmt.Sprintf(everythingThatReadsAColumn, `INT NOT NULL`)},
		newSchemaDDL: []string{fmt.Sprintf(everythingThatReadsAColumn, `INT GENERATED ALWAYS AS (id * 2) STORED NOT NULL`)},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeAuthzUpdate,
			diff.MigrationHazardTypeCorrectness,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
			diff.MigrationHazardTypeIndexBuild,
			diff.MigrationHazardTypeIndexDropped,
		},
	},
	{
		name:         "Make a stored column with everything that can depend on it a plain one",
		roles:        []string{"reader"},
		oldSchemaDDL: []string{fmt.Sprintf(everythingThatReadsAColumn, `INT GENERATED ALWAYS AS (id * 2) STORED NOT NULL`)},
		newSchemaDDL: []string{fmt.Sprintf(everythingThatReadsAColumn, `INT NOT NULL`)},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" ALTER COLUMN "Doubled" DROP EXPRESSION`,
		},
	},
}

// everythingThatReadsAColumn is a schema in which each kind of object reads the column whose declaration is left out.
const everythingThatReadsAColumn = `
    CREATE FUNCTION noop() RETURNS TRIGGER LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
    CREATE TABLE foobar(
        id INT,
        other INT,
        "Doubled" %s,
        CONSTRAINT doubled_key UNIQUE ("Doubled"),
        CONSTRAINT positive CHECK ("Doubled" > 0),
        CONSTRAINT present CHECK ("Doubled" IS NOT NULL)
    );
    COMMENT ON COLUMN foobar."Doubled" IS 'twice the id';
    CREATE INDEX doubled_idx ON foobar ("Doubled");
    CREATE INDEX expression_idx ON foobar ((id + "Doubled")) WHERE "Doubled" > 5;
    CREATE INDEX included_idx ON foobar (id) INCLUDE ("Doubled");
    CREATE INDEX unrelated_idx ON foobar (other);
    CREATE STATISTICS doubled_stats ON id, "Doubled" FROM foobar;
    CREATE TABLE child(parent INT REFERENCES foobar("Doubled"));
    CREATE VIEW doubles AS SELECT "Doubled" FROM foobar;
    CREATE VIEW doubles_of_doubles AS SELECT "Doubled" FROM doubles;
    CREATE MATERIALIZED VIEW stored_doubles AS SELECT "Doubled" FROM foobar;
    CREATE FUNCTION sum_of_doubles() RETURNS BIGINT LANGUAGE sql BEGIN ATOMIC SELECT sum("Doubled") FROM foobar; END;
    CREATE POLICY small ON foobar FOR SELECT USING ("Doubled" < 100);
    CREATE POLICY unrelated ON foobar FOR SELECT USING (id < 100);
    ALTER TABLE foobar ENABLE ROW LEVEL SECURITY;
    CREATE TRIGGER on_doubled AFTER UPDATE ON foobar FOR EACH ROW WHEN (NEW."Doubled" > 1) EXECUTE FUNCTION noop();
    GRANT SELECT ("Doubled", id) ON foobar TO reader;
`

// refusedStoredColumnCases change what a stored column is, which no server does in place without
// losing what the declaration says.
var refusedStoredColumnCases = []acceptanceTestCase{
	{
		name:                      "Refuse to change the type of a stored generated column",
		oldSchemaDDL:              []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) STORED);`},
		newSchemaDDL:              []string{`CREATE TABLE foobar(id INT, doubled BIGINT GENERATED ALWAYS AS (id * 2) STORED);`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `column "doubled" of table "public"."foobar"`,
	},
	{
		name:                      "Refuse to change the type of a stored generated column together with its expression",
		oldSchemaDDL:              []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) STORED);`},
		newSchemaDDL:              []string{`CREATE TABLE foobar(id INT, doubled TEXT GENERATED ALWAYS AS (id::text || id::text) STORED);`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `column "doubled" of table "public"."foobar"`,
	},
}

var virtualColumnCases = []acceptanceTestCase{
	{
		name:         "Make a plain column a virtual one",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT CHECK (id > 0), doubled INT);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT CHECK (id > 0), doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL);`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" DROP COLUMN "doubled"`,
			`ALTER TABLE "public"."foobar" ADD COLUMN "doubled" integer GENERATED ALWAYS AS ((id * 2)) VIRTUAL`,
		},
	},
	{
		name:         "Make a virtual column a plain one",
		keptOptions:  []string{"drop-and-create"},
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT DEFAULT 5);`},
		expectedPlanDDL: []string{
			`ALTER TABLE "public"."foobar" DROP COLUMN "doubled"`,
			`ALTER TABLE "public"."foobar" ADD COLUMN "doubled" integer DEFAULT 5`,
		},
	},
	{
		name:         "Change the expression of a virtual column",
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id + id) VIRTUAL);`},
		// The value is computed when it is read, so nothing is rewritten.
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"doubled\" SET EXPRESSION AS ((id + id))",
		},
	},
	{
		name:  "Change the expression of a NOT NULL virtual column that a view and a column grant depend on",
		roles: []string{"reader"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT NOT NULL, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL NOT NULL);
            GRANT SELECT (doubled) ON foobar TO reader;
            CREATE VIEW doubles AS SELECT doubled FROM foobar;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT NOT NULL, doubled INT GENERATED ALWAYS AS (id + id) VIRTUAL NOT NULL);
            GRANT SELECT (doubled) ON foobar TO reader;
            CREATE VIEW doubles AS SELECT doubled FROM foobar;
			`,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ALTER COLUMN \"doubled\" SET EXPRESSION AS ((id + id))",
		},
		// Every row is read to prove the new expression is never null.
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeAcquiresAccessExclusiveLock},
	},
	{
		name:         "Change the expression of a virtual column that reads a column that becomes NOT NULL",
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT NOT NULL, doubled INT GENERATED ALWAYS AS (id + id) VIRTUAL);`},
	},
	{
		name:         "Change the expression of a virtual column on a table that gets a check constraint on another column",
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL);`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT CHECK (id > 0), doubled INT GENERATED ALWAYS AS (id + id) VIRTUAL);`},
	},
	{
		name:                      "Refuse to change the expression of a virtual column on a table with a check constraint",
		oldSchemaDDL:              []string{`CREATE TABLE foobar(id INT CHECK (id > 0), doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL);`},
		newSchemaDDL:              []string{`CREATE TABLE foobar(id INT CHECK (id > 0), doubled INT GENERATED ALWAYS AS (id + id) VIRTUAL);`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `column "doubled" of table "public"."foobar"`,
	},
	{
		name: "Refuse to change the expression of a virtual column together with the check constraint and the index that repeat it",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT, status TEXT NOT NULL,
                has_ended BOOLEAN GENERATED ALWAYS AS (status IN ('paid', 'canceled')) VIRTUAL NOT NULL,
                CONSTRAINT ended_or_live CHECK (has_ended OR status IN ('open'))
            );
            CREATE INDEX live_idx ON foobar (id) WHERE status NOT IN ('paid', 'canceled');
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT, status TEXT NOT NULL,
                has_ended BOOLEAN GENERATED ALWAYS AS (status IN ('paid', 'canceled', 'abandoned')) VIRTUAL NOT NULL,
                CONSTRAINT ended_or_live CHECK (has_ended OR status IN ('open'))
            );
            CREATE INDEX live_idx ON foobar (id) WHERE status NOT IN ('paid', 'canceled', 'abandoned');
			`,
		},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `column "has_ended" of table "public"."foobar"`,
	},
	{
		name: "Refuse to change the expression of a virtual column of a table that a publication names",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY, bar INT GENERATED ALWAYS AS (id + 1) VIRTUAL);
            CREATE PUBLICATION news FOR TABLE foobar;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY, bar INT GENERATED ALWAYS AS (id + 2) VIRTUAL);
            CREATE PUBLICATION news FOR TABLE foobar;
		`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `column "bar" of table "public"."foobar": PostgreSQL does not support SET EXPRESSION for a virtual column of a table that a publication names`,
	},
	{
		name: "Change the expression of a virtual column of a table that is published with all tables",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY, bar INT GENERATED ALWAYS AS (id + 1) VIRTUAL);
            CREATE PUBLICATION news FOR ALL TABLES;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY, bar INT GENERATED ALWAYS AS (id + 2) VIRTUAL);
            CREATE PUBLICATION news FOR ALL TABLES;
		`},
		expectedPlanDDL: []string{`ALTER TABLE "public"."foobar" ALTER COLUMN "bar" SET EXPRESSION AS ((id + 2))`},
	},
	{
		name: "Change the expression of a virtual column of a table that is published with its schema",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY, bar INT GENERATED ALWAYS AS (id + 1) VIRTUAL);
            CREATE PUBLICATION news FOR TABLES IN SCHEMA public;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY, bar INT GENERATED ALWAYS AS (id + 2) VIRTUAL);
            CREATE PUBLICATION news FOR TABLES IN SCHEMA public;
		`},
		expectedPlanDDL: []string{`ALTER TABLE "public"."foobar" ALTER COLUMN "bar" SET EXPRESSION AS ((id + 2))`},
	},
	{
		name:                      "Refuse to make a virtual column a stored one",
		oldSchemaDDL:              []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL);`},
		newSchemaDDL:              []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) STORED);`},
		expectedPlanErrorIs:       diff.ErrNotImplemented,
		expectedPlanErrorContains: `column "doubled" of table "public"."foobar"`,
	},
	{
		name:         "Change a check constraint that reads a virtual column",
		oldSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL, CONSTRAINT small CHECK (doubled < 10));`},
		newSchemaDDL: []string{`CREATE TABLE foobar(id INT, doubled INT GENERATED ALWAYS AS (id * 2) VIRTUAL, CONSTRAINT small CHECK (doubled < 20));`},
	},
}

func TestGeneratedColumnTestCases(t *testing.T) {
	version := serverVersion(t)

	cases := append([]acceptanceTestCase(nil), refusedStoredColumnCases...)
	for _, tc := range plainAndStoredColumnCases {
		// Every case that makes no plain column a generated one, and the swap, which does both.
		dropsExpression := !slices.Contains(tc.keptOptions, "drop-and-create") || strings.HasPrefix(tc.name, "Swap")
		if version < dropExpressionMinServerVersion && dropsExpression {
			tc.expectedPlanErrorIs = diff.ErrNotImplemented
			tc.expectedPlanErrorContains = "DROP EXPRESSION"
		}
		cases = append(cases, tc)
	}
	cases = append(cases, renamedReadColumnCases...)
	if version >= setExpressionMinServerVersion {
		cases = append(cases, recreatedReadColumnCases...)
	}
	for _, tc := range changedStoredExpressionCases {
		if version < setExpressionMinServerVersion {
			tc.expectedPlanDDL, tc.expectedHazardTypes = nil, nil
			tc.expectedPlanErrorIs = diff.ErrNotImplemented
			tc.expectedPlanErrorContains = "SET EXPRESSION"
		}
		cases = append(cases, tc)
	}
	if version >= virtualColumnMinServerVersion {
		cases = append(cases, virtualColumnCases...)
	}
	runTestCases(t, cases)
}

// TestPlainAndGeneratedColumnOnRows checks the values that rows have after a column becomes a generated one, and
// after it stops being one.
func TestPlainAndGeneratedColumnOnRows(t *testing.T) {
	const (
		plain  = `CREATE TABLE foobar(a INT, b INT NOT NULL UNIQUE);`
		stored = `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2) STORED NOT NULL UNIQUE);`
	)
	valueOfB := func(pool *sql.DB) (b int) {
		require.NoError(t, pool.QueryRow("SELECT b FROM foobar WHERE a = 1").Scan(&b))
		return b
	}

	becameStored := migrateRows(t, []string{plain, "INSERT INTO foobar VALUES (1, 100), (2, 200);"}, []string{stored}, "drop-and-create")
	assert.Equal(t, 2, valueOfB(becameStored), "the expression gives the value")

	if serverVersion(t) < dropExpressionMinServerVersion {
		return // The plan is refused there.
	}
	becamePlain := migrateRows(t, []string{stored, "INSERT INTO foobar(a) VALUES (1), (2);"}, []string{plain})
	assert.Equal(t, 2, valueOfB(becamePlain), "the stored value stays")
	_, err := becamePlain.Exec("UPDATE foobar SET b = 50 WHERE a = 1")
	require.NoError(t, err)
	assert.Equal(t, 50, valueOfB(becamePlain))
}

// TestChangedGenerationExpressionOnRows applies plans to a table that holds rows. The rows satisfy the
// old declaration with the old expression and the new declaration with the new one, and nothing in
// between, so they prove where the NOT NULL, the check constraints and the unique indexes are changed
// around the expression.
func TestChangedGenerationExpressionOnRows(t *testing.T) {
	version := serverVersion(t)
	if version < setExpressionMinServerVersion {
		// The plan is refused there (see changedStoredExpressionCases).
		return
	}
	const parity = `
        CREATE FUNCTION is_even(p INT) RETURNS BOOLEAN LANGUAGE sql IMMUTABLE RETURN p % 2 = 0;
        CREATE FUNCTION is_odd(p INT) RETURNS BOOLEAN LANGUAGE sql IMMUTABLE RETURN p % 2 = 1;
    `
	cases := []struct {
		name, old, new string
		rows           string
		// want is the generated value of the row with the smallest a.
		want sql.NullInt64
	}{
		{
			name: "a stored column becomes NOT NULL",
			old:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2) STORED);`,
			new:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (coalesce(a, 0) * 2) STORED NOT NULL);`,
			rows: "(NULL)", want: sql.NullInt64{Int64: 0, Valid: true},
		},
		{
			name: "a stored column becomes NOT NULL beside a check that says the same",
			old:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2) STORED);`,
			new: `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (coalesce(a, 0) * 2) STORED NOT NULL,
                CONSTRAINT b_present CHECK (b IS NOT NULL));`,
			rows: "(NULL)", want: sql.NullInt64{Int64: 0, Valid: true},
		},
		{
			name: "a stored column becomes nullable and loses a check that says it is not",
			old: `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (coalesce(a, 0) * 2) STORED NOT NULL,
                CONSTRAINT b_present CHECK (b IS NOT NULL));`,
			new:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2) STORED);`,
			rows: "(NULL)",
		},
		{
			name: "a check on a stored column changes with it",
			old:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2) STORED, CONSTRAINT parity CHECK (b % 2 = 0));`,
			new:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2 + 1) STORED, CONSTRAINT parity CHECK (b % 2 = 1));`,
			rows: "(1)", want: sql.NullInt64{Int64: 3, Valid: true},
		},
		{
			name: "a check on a stored column that calls a function changes with it",
			old:  parity + `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2) STORED, CONSTRAINT parity CHECK (is_even(b)));`,
			new:  parity + `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a * 2 + 1) STORED, CONSTRAINT parity CHECK (is_odd(b)));`,
			rows: "(1)", want: sql.NullInt64{Int64: 3, Valid: true},
		},
		{
			name: "a stored column loses its unique index",
			old: `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a) STORED);
                CREATE UNIQUE INDEX b_key ON foobar(b);`,
			new:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a / 2) STORED);`,
			rows: "(2), (3)", want: sql.NullInt64{Int64: 1, Valid: true},
		},
		{
			name: "a stored column loses its unique constraint",
			old:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a) STORED UNIQUE);`,
			new:  `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a / 2) STORED);`,
			rows: "(2), (3)", want: sql.NullInt64{Int64: 1, Valid: true},
		},
		{
			name: "the predicate of a changed unique index reads a stored column",
			old: `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a) STORED);
                CREATE UNIQUE INDEX one_b ON foobar((1)) WHERE b = 1;`,
			new: `CREATE TABLE foobar(a INT, b INT GENERATED ALWAYS AS (a / 2) STORED);
                CREATE UNIQUE INDEX one_b ON foobar(a) WHERE b = 1;`,
			rows: "(2), (3)", want: sql.NullInt64{Int64: 1, Valid: true},
		},
	}
	if version >= virtualColumnMinServerVersion {
		virtual := cases[:0:0]
		for _, tc := range cases {
			// PostgreSQL has no index on a virtual column, and a table that has a check constraint is
			// refused for one (see virtualColumnCases).
			if strings.Contains(tc.old, "CHECK") || strings.Contains(tc.old, "UNIQUE") {
				continue
			}
			tc.name = strings.ReplaceAll(tc.name, "stored", "virtual")
			tc.old, tc.new = strings.ReplaceAll(tc.old, "STORED", "VIRTUAL"), strings.ReplaceAll(tc.new, "STORED", "VIRTUAL")
			virtual = append(virtual, tc)
		}
		becomesNullable := virtual[0]
		becomesNullable.name = "a virtual column becomes nullable"
		becomesNullable.old, becomesNullable.new = virtual[0].new, virtual[0].old
		becomesNullable.want = sql.NullInt64{}
		cases = append(append(cases, virtual...), becomesNullable)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var keptOptions []string
			if strings.Contains(tc.new, "STORED") {
				keptOptions = []string{"set-expression"}
			}
			pool := migrateRows(t, []string{tc.old, fmt.Sprintf("INSERT INTO foobar(a) VALUES %s;", tc.rows)}, []string{tc.new}, keptOptions...)

			var got sql.NullInt64
			require.NoError(t, pool.QueryRow("SELECT b FROM foobar ORDER BY a LIMIT 1").Scan(&got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func serverVersion(t *testing.T) int {
	db, err := sql.Open("pgx", pgEngine.GetPostgresDatabaseDSN())
	require.NoError(t, err)
	defer db.Close()
	var version int
	require.NoError(t, db.QueryRow("SELECT current_setting('server_version_num')::int").Scan(&version))
	return version
}
