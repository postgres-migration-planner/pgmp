package diff_test

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v4/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/postgres-migration-planner/pgmp/internal/pgengine"
	"github.com/postgres-migration-planner/pgmp/internal/stopstest"
	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

// rowsServer is a PostgreSQL server of one test, with a database for each case.
type rowsServer struct {
	engine  *pgengine.Engine
	factory tempdb.Factory
}

func newRowsServer(t *testing.T) rowsServer {
	t.Helper()
	engine, err := pgengine.StartEngine()
	require.NoError(t, err)
	t.Cleanup(func() { _ = engine.Close() })
	factory, err := tempdb.NewOnInstanceFactory(context.Background(), func(_ context.Context, dbName string) (*sql.DB, error) {
		return sql.Open("pgx", engine.GetPostgresDatabaseConnOpts().With("dbname", dbName).ToDSN())
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = factory.Close() })
	return rowsServer{engine: engine, factory: factory}
}

func (s rowsServer) database(t *testing.T, ddl string) (*sql.DB, *pgengine.DB) {
	t.Helper()
	db, err := s.engine.CreateDatabase()
	require.NoError(t, err)
	pool, err := sql.Open("pgx", db.GetDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	_, err = pool.Exec(ddl)
	require.NoError(t, err)
	return pool, db
}

func (s rowsServer) generate(t *testing.T, pool *sql.DB, new string) diff.Plan {
	t.Helper()
	// The plan has to run in one transaction.
	plan, err := diff.Generate(context.Background(), diff.DBSchemaSource(pool), diff.DDLSchemaSource([]string{new}),
		diff.WithTempDbFactory(s.factory), diff.WithNoConcurrentIndexOps())
	require.NoError(t, err)
	return plan
}

// migrate keeps one option of each stop, applies the plan in one transaction and requires that nothing is left
// to plan. It returns the error of the statement that fails.
func (s rowsServer) migrate(t *testing.T, pool *sql.DB, new string, choices ...string) error {
	t.Helper()
	statements, err := stopstest.Keep(s.generate(t, pool, new).Statements, choices)
	require.NoError(t, err)
	tx, err := pool.Begin()
	require.NoError(t, err)
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt.ToSQL()); err != nil {
			require.NoError(t, tx.Rollback())
			return err
		}
	}
	require.NoError(t, tx.Commit())
	assert.Empty(t, s.generate(t, pool, new).Statements)
	return nil
}

func queryText(t *testing.T, pool *sql.DB, query string) string {
	t.Helper()
	var text string
	require.NoError(t, pool.QueryRow("SELECT coalesce(string_agg(v::text, ',' ORDER BY v), '') FROM ("+query+") AS q (v)").Scan(&text))
	return text
}

// TestEveryKindOfStop: a step that can lose or distort what the rows hold is not planned, and its stop names the
// object and has the options.
func TestEveryKindOfStop(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct {
		name, old, new string
		stops          map[string][]string
	}{
		{
			name: "a renamed column",
			old:  `CREATE TABLE t (id INT, amount_old NUMERIC NOT NULL DEFAULT 0); INSERT INTO t VALUES (1, 100);`,
			new:  `CREATE TABLE t (id INT, amount_new NUMERIC NOT NULL DEFAULT 0);`,
			stops: map[string][]string{
				`column "public"."t"."amount_old"`: {`rename-to "amount_new"`, "drop-and-create"},
			},
		},
		{
			name: "a renamed table",
			old:  `CREATE TABLE t_old (id INT); INSERT INTO t_old VALUES (1);`,
			new:  `CREATE TABLE t_new (id INT);`,
			stops: map[string][]string{
				`table "public"."t_old"`: {`rename-to "public"."t_new"`, "drop-and-create"},
			},
		},
		{
			name: "two columns that might be either of two others",
			old:  `CREATE TABLE t (a INT, b INT);`,
			new:  `CREATE TABLE t (c INT, d INT);`,
			stops: map[string][]string{
				`column "public"."t"."a"`: {`rename-to "c"`, `rename-to "d"`, "drop-and-create"},
				`column "public"."t"."b"`: {`rename-to "d"`, "drop-and-create", `rename-to "c"`},
			},
		},
		{
			name: "a dropped column and a dropped table",
			old:  `CREATE TABLE t (id INT, a INT); CREATE TABLE u (id INT);`,
			new:  `CREATE TABLE t (id INT);`,
			stops: map[string][]string{
				`column "public"."t"."a"`: {"drop"},
				`table "public"."u"`:      {"drop"},
			},
		},
		{
			name:  "a table that becomes a view",
			old:   `CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`,
			new:   `CREATE VIEW t AS SELECT 1 AS id;`,
			stops: map[string][]string{`table "public"."t"`: {"drop"}},
		},
		{
			name:  "a plain column that becomes a generated one",
			old:   `CREATE TABLE t (a INT, b INT); INSERT INTO t VALUES (1, 5);`,
			new:   `CREATE TABLE t (a INT, b INT GENERATED ALWAYS AS (a * 2) STORED);`,
			stops: map[string][]string{`column "public"."t"."b"`: {"drop-and-create"}},
		},
		{
			name:  "a dropped sequence",
			old:   `CREATE SEQUENCE numbers;`,
			new:   ``,
			stops: map[string][]string{`sequence "public"."numbers"`: {"drop"}},
		},
		{
			name:  "a dropped identity",
			old:   `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY); INSERT INTO t DEFAULT VALUES;`,
			new:   `CREATE TABLE t (id INT NOT NULL);`,
			stops: map[string][]string{`identity of column "public"."t"."id"`: {"drop"}},
		},
		{
			name:  "a numeric with fewer decimals",
			old:   `CREATE TABLE t (amount NUMERIC(38, 18)); INSERT INTO t VALUES (10.129999999999999999);`,
			new:   `CREATE TABLE t (amount NUMERIC(18, 2));`,
			stops: map[string][]string{`column "public"."t"."amount"`: {"change-type", "drop-and-create"}},
		},
		{
			name:  "an unlimited numeric that gets a scale",
			old:   `CREATE TABLE t (amount NUMERIC); INSERT INTO t VALUES (0.12345678901234567899);`,
			new:   `CREATE TABLE t (amount NUMERIC(36, 18));`,
			stops: map[string][]string{`column "public"."t"."amount"`: {"change-type", "drop-and-create"}},
		},
		{
			name:  "a shorter varchar",
			old:   `CREATE TABLE t (label VARCHAR(20)); INSERT INTO t VALUES ('abcdefghij');`,
			new:   `CREATE TABLE t (label VARCHAR(4));`,
			stops: map[string][]string{`column "public"."t"."label"`: {"change-type", "drop-and-create"}},
		},
		{
			name:  "a timestamp that becomes a date",
			old:   `CREATE TABLE t (happened_at TIMESTAMPTZ); INSERT INTO t VALUES ('2026-12-22 15:30Z');`,
			new:   `CREATE TABLE t (happened_at DATE);`,
			stops: map[string][]string{`column "public"."t"."happened_at"`: {"change-type", "drop-and-create"}},
		},
		{
			name:  "a bigint of seconds that becomes a timestamp",
			old:   `CREATE TABLE t (happened_at BIGINT); INSERT INTO t VALUES (1766417400);`,
			new:   `CREATE TABLE t (happened_at TIMESTAMP);`,
			stops: map[string][]string{`column "public"."t"."happened_at"`: {"change-type", "drop-and-create"}},
		},
		{
			name:  "a unique amount that is rounded into a duplicate",
			old:   `CREATE TABLE t (amount NUMERIC UNIQUE); INSERT INTO t VALUES (1.1), (1.2);`,
			new:   `CREATE TABLE t (amount INT);`,
			stops: map[string][]string{`column "public"."t"."amount"`: {"change-type", "drop-and-create"}},
		},
		{
			name:  "an identity added to rows",
			old:   `CREATE TABLE t (id INT PRIMARY KEY); INSERT INTO t VALUES (1);`,
			new:   `CREATE TABLE t (id INT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY);`,
			stops: map[string][]string{`identity of column "public"."t"."id"`: {"after-existing-values", "stated-next-value"}},
		},
		{
			name:  "an identity that is altered",
			old:   `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY);`,
			new:   `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY (INCREMENT 5));`,
			stops: map[string][]string{`identity of column "public"."t"."id"`: {"after-existing-values", "keep-next-value", "stated-next-value"}},
		},
		{
			name:  "a default from a new sequence",
			old:   `CREATE TABLE t (id INT NOT NULL); INSERT INTO t VALUES (1);`,
			new:   `CREATE TABLE t (id SERIAL);`,
			stops: map[string][]string{`default of column "public"."t"."id"`: {"after-existing-values", "stated-next-value"}},
		},
		{
			name:  "a sequence that is altered",
			old:   `CREATE SEQUENCE numbers;`,
			new:   `CREATE SEQUENCE numbers INCREMENT 2;`,
			stops: map[string][]string{`sequence "public"."numbers"`: {"keep-next-value", "stated-next-value"}},
		},
		{
			name:  "a default from a sequence that is named as text",
			old:   `CREATE SEQUENCE numbers; CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`,
			new:   `CREATE SEQUENCE numbers; CREATE TABLE t (id INT DEFAULT nextval('numbers'::text));`,
			stops: map[string][]string{`default of column "public"."t"."id"`: {"after-existing-values", "stated-next-value"}},
		},
		{
			name: "a default from a function that draws from a sequence",
			old: `CREATE SEQUENCE numbers; CREATE FUNCTION next_id() RETURNS INT LANGUAGE sql AS $$ SELECT nextval('numbers')::int $$;
				CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`,
			new: `CREATE SEQUENCE numbers; CREATE FUNCTION next_id() RETURNS INT LANGUAGE sql AS $$ SELECT nextval('numbers')::int $$;
				CREATE TABLE t (id INT DEFAULT next_id());`,
			stops: map[string][]string{`default of column "public"."t"."id"`: {"set-default"}},
		},
		{
			name:  "a default that computes otherwise with the same sequence",
			old:   `CREATE SEQUENCE numbers; CREATE TABLE t (id BIGINT DEFAULT nextval('numbers')); INSERT INTO t DEFAULT VALUES;`,
			new:   `CREATE SEQUENCE numbers; CREATE TABLE t (id BIGINT DEFAULT nextval('numbers') - 1);`,
			stops: map[string][]string{`default of column "public"."t"."id"`: {"stated-next-value"}},
		},
		{
			name:  "a default of a domain that draws from a sequence",
			old:   `CREATE SEQUENCE numbers; CREATE DOMAIN number AS BIGINT; CREATE TABLE t (id number); INSERT INTO t VALUES (1);`,
			new:   `CREATE SEQUENCE numbers; CREATE DOMAIN number AS BIGINT DEFAULT nextval('numbers'); CREATE TABLE t (id number);`,
			stops: map[string][]string{`default of domain "public"."number"`: {"set-default"}},
		},
		{
			name: "a dropped default that leaves the one of the domain",
			old: `CREATE SEQUENCE numbers; CREATE FUNCTION next_id() RETURNS BIGINT LANGUAGE sql AS $$ SELECT nextval('numbers') $$;
				CREATE DOMAIN number AS BIGINT DEFAULT next_id(); CREATE TABLE t (id number DEFAULT 7); INSERT INTO t VALUES (1);`,
			new: `CREATE SEQUENCE numbers; CREATE FUNCTION next_id() RETURNS BIGINT LANGUAGE sql AS $$ SELECT nextval('numbers') $$;
				CREATE DOMAIN number AS BIGINT DEFAULT next_id(); CREATE TABLE t (id number);`,
			stops: map[string][]string{`default of column "public"."t"."id"`: {"drop-default"}},
		},
		{
			name:  "a dropped extension",
			old:   `CREATE EXTENSION btree_gist;`,
			new:   ``,
			stops: map[string][]string{`extension "btree_gist"`: {"drop"}},
		},
		{
			name:  "a table that becomes unlogged",
			old:   `CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`,
			new:   `CREATE UNLOGGED TABLE t (id INT);`,
			stops: map[string][]string{`table "public"."t"`: {"set-unlogged"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			assert.Equal(t, tc.stops, stopstest.Options(server.generate(t, pool, tc.new).Statements))
		})
	}
}

func TestAChangeThatKeepsEveryValueHasNoStop(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct{ name, old, new string }{
		{"a longer varchar", `CREATE TABLE t (a VARCHAR(4));`, `CREATE TABLE t (a VARCHAR(20));`},
		{"a varchar that becomes text", `CREATE TABLE t (a VARCHAR(4));`, `CREATE TABLE t (a TEXT);`},
		{"a wider integer", `CREATE TABLE t (a INT);`, `CREATE TABLE t (a BIGINT);`},
		{"a numeric with more digits on both sides", `CREATE TABLE t (a NUMERIC(10, 2));`, `CREATE TABLE t (a NUMERIC(14, 4));`},
		{"defaults that draw from no sequence",
			`CREATE TABLE t (a INT, b TEXT, c TIMESTAMPTZ, d UUID, e NUMERIC(10, 2)[]);`,
			`CREATE TABLE t (a INT DEFAULT 1 + 2, b TEXT DEFAULT upper('nextval(1)'), c TIMESTAMPTZ DEFAULT now(), d UUID DEFAULT gen_random_uuid(), e NUMERIC(10, 2)[] DEFAULT '{1.5}');`},
		{"an added column and table", `CREATE TABLE t (a INT);`, `CREATE TABLE t (a INT, b INT); CREATE TABLE u (id SERIAL);`},
		{"a table that becomes logged", `CREATE UNLOGGED TABLE t (a INT);`, `CREATE TABLE t (a INT);`},
		{"an identity that only takes values of its own", `CREATE TABLE t (a INT GENERATED BY DEFAULT AS IDENTITY);`, `CREATE TABLE t (a INT GENERATED ALWAYS AS IDENTITY);`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			assert.NoError(t, server.migrate(t, pool, tc.new))
		})
	}
}

// TestResolvedStopsOnRows applies the plan of every option to rows and reads them back.
func TestResolvedStopsOnRows(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct {
		name, old, new string
		choices        []string
		query, expect  string
	}{
		{
			name: "a renamed column with everything that uses it",
			old: `
				CREATE TABLE t (id INT PRIMARY KEY, a NUMERIC NOT NULL DEFAULT 0 CONSTRAINT positive CHECK (a >= 0), UNIQUE (a));
				CREATE VIEW v AS SELECT a AS amount FROM t;
				CREATE FUNCTION total() RETURNS NUMERIC LANGUAGE sql BEGIN ATOMIC SELECT sum(a) FROM t; END;
				INSERT INTO t VALUES (1, 100);`,
			new: `
				CREATE TABLE t (id INT PRIMARY KEY, b NUMERIC NOT NULL DEFAULT 0 CONSTRAINT positive CHECK (b >= 0), UNIQUE (b));
				CREATE VIEW v AS SELECT b AS amount FROM t;
				CREATE FUNCTION total() RETURNS NUMERIC LANGUAGE sql BEGIN ATOMIC SELECT sum(b) FROM t; END;`,
			choices: []string{`rename-to "b"`},
			query:   "SELECT b FROM t UNION ALL SELECT amount + 1 FROM v UNION ALL SELECT total() + 2",
			expect:  "100,101,102",
		},
		{
			name:    "a renamed table with its indexes and sequence",
			old:     `CREATE TABLE t (id SERIAL PRIMARY KEY); INSERT INTO t DEFAULT VALUES; CREATE TABLE r (t_id INT REFERENCES t); INSERT INTO r VALUES (1);`,
			new:     `CREATE TABLE u (id SERIAL PRIMARY KEY); CREATE TABLE r (t_id INT REFERENCES u);`,
			choices: []string{`rename-to "public"."u"`},
			query:   "SELECT id FROM u UNION ALL SELECT nextval('u_id_seq')",
			expect:  "1,2",
		},
		{
			name:    "a renamed table with a renamed column inside, after one another",
			old:     `CREATE TABLE t_old (id INT, amount_old INT); INSERT INTO t_old VALUES (1, 100);`,
			new:     `CREATE TABLE t_new (id INT, amount_new INT);`,
			choices: []string{`rename-to "public"."t_new"`, `rename-to "amount_new"`},
			query:   "SELECT amount_new FROM t_new",
			expect:  "100",
		},
		{
			name:    "names that need quotes",
			old:     `CREATE TABLE "My t" (id INT, "a.b" INT); INSERT INTO "My t" VALUES (1, 7);`,
			new:     `CREATE TABLE "New ""t" (id INT, "Ж" INT);`,
			choices: []string{`rename-to "public"."New ""t"`, `rename-to "Ж"`},
			query:   `SELECT "Ж" FROM "New ""t"`,
			expect:  "7",
		},
		{
			name:    "a renamed column of a type that holds every value",
			old:     `CREATE TABLE t (a INT DEFAULT 1); INSERT INTO t VALUES (7);`,
			new:     `CREATE TABLE t (b BIGINT DEFAULT 4);`,
			choices: []string{`rename-to "b"`},
			query:   "SELECT b FROM t",
			expect:  "7",
		},
		{
			name:    "a column that is dropped while one of another type appears",
			old:     `CREATE TABLE t (a TEXT); INSERT INTO t VALUES ('x');`,
			new:     `CREATE TABLE t (b INT DEFAULT 4);`,
			choices: []string{"drop-and-create"},
			query:   "SELECT b FROM t",
			expect:  "4",
		},
		{
			name: "a renamed column of a type that does not hold every value",
			old: `
				CREATE TABLE t (id INT, a NUMERIC DEFAULT 1.5); CREATE INDEX i ON t (a);
				CREATE VIEW v AS SELECT a AS amount FROM t; INSERT INTO t VALUES (1, 1.7);`,
			new: `
				CREATE TABLE t (id INT, b INT DEFAULT 4); CREATE INDEX i ON t (b);
				CREATE VIEW v AS SELECT b AS amount FROM t;`,
			choices: []string{`rename-to "b": floor(b)::int`},
			query:   "SELECT amount FROM v",
			expect:  "1",
		},
		{
			name:    "the most similar column is the renamed one",
			old:     `CREATE TABLE t (a TEXT, b INT); INSERT INTO t VALUES ('x', 2);`,
			new:     `CREATE TABLE t (c INT);`,
			choices: []string{`rename-to "c"`, "drop"},
			query:   "SELECT c FROM t",
			expect:  "2",
		},
		{
			name:    "one column renamed and the other dropped",
			old:     `CREATE TABLE t (a INT, b INT); INSERT INTO t VALUES (1, 2);`,
			new:     `CREATE TABLE t (c INT);`,
			choices: []string{`rename-to "c"`, "drop"},
			query:   "SELECT c FROM t",
			expect:  "1",
		},
		{
			name:    "a renamed column that a generated one reads",
			old:     `CREATE TABLE t (id INT, a INT, total INT GENERATED ALWAYS AS (id + a) STORED); INSERT INTO t VALUES (1, 100);`,
			new:     `CREATE TABLE t (id INT, b INT, total INT GENERATED ALWAYS AS (id + b) STORED);`,
			choices: []string{`rename-to "b"`},
			query:   "SELECT b + total FROM t",
			expect:  "201",
		},
		{
			name:    "two renamed columns",
			old:     `CREATE TABLE t (a INT, b INT); INSERT INTO t VALUES (1, 2);`,
			new:     `CREATE TABLE t (c INT, d INT);`,
			choices: []string{`rename-to "c"`, `rename-to "d"`},
			query:   "SELECT c * 10 + d FROM t",
			expect:  "12",
		},
		{
			name: "a column that is dropped and created with everything that uses it",
			old: `
				CREATE TABLE t (id INT PRIMARY KEY, a NUMERIC NOT NULL DEFAULT 0 CONSTRAINT positive CHECK (a >= 0), UNIQUE (a));
				CREATE VIEW v AS SELECT a AS amount FROM t;
				CREATE FUNCTION total() RETURNS NUMERIC LANGUAGE sql BEGIN ATOMIC SELECT sum(a) FROM t; END;
				INSERT INTO t VALUES (1, 100);`,
			new: `
				CREATE TABLE t (id INT PRIMARY KEY, b NUMERIC NOT NULL DEFAULT 0 CONSTRAINT positive CHECK (b >= 0), UNIQUE (b));
				CREATE VIEW v AS SELECT b AS amount FROM t;
				CREATE FUNCTION total() RETURNS NUMERIC LANGUAGE sql BEGIN ATOMIC SELECT sum(b) FROM t; END;`,
			choices: []string{"drop-and-create"},
			query:   "SELECT b FROM t UNION ALL SELECT amount + 1 FROM v UNION ALL SELECT total() + 2",
			expect:  "0,1,2",
		},
		{
			name:    "a renamed key that another table references",
			old:     `CREATE TABLE t (id INT PRIMARY KEY); CREATE TABLE r (t_id INT REFERENCES t); INSERT INTO t VALUES (1); INSERT INTO r VALUES (1);`,
			new:     `CREATE TABLE t (uid INT PRIMARY KEY); CREATE TABLE r (t_id INT REFERENCES t);`,
			choices: []string{`rename-to "uid"`},
			query:   "SELECT uid FROM t JOIN r ON t_id = uid",
			expect:  "1",
		},
		{
			name:    "a renamed table with a renamed column of which only the table is kept",
			old:     `CREATE TABLE t_old (id INT, amount_old INT); INSERT INTO t_old VALUES (1, 100);`,
			new:     `CREATE TABLE t_new (id INT, amount_new INT);`,
			choices: []string{`rename-to "public"."t_new"`, "drop-and-create"},
			query:   "SELECT id + coalesce(amount_new, 0) FROM t_new",
			expect:  "1",
		},
		{
			name:    "a column that is dropped and created",
			old:     `CREATE TABLE t (id INT, a INT NOT NULL); INSERT INTO t VALUES (1, 100);`,
			new:     `CREATE TABLE t (id INT, b INT NOT NULL DEFAULT 5);`,
			choices: []string{"drop-and-create"},
			query:   "SELECT b FROM t",
			expect:  "5",
		},
		{
			name:    "a table that is dropped and created",
			old:     `CREATE TABLE t (id SERIAL PRIMARY KEY); INSERT INTO t DEFAULT VALUES;`,
			new:     `CREATE TABLE u (id SERIAL PRIMARY KEY);`,
			choices: []string{"drop-and-create"},
			query:   "SELECT id FROM u",
			expect:  "",
		},
		{
			name:    "a type that changes with an expression",
			old:     `CREATE TABLE t (at BIGINT DEFAULT 5 UNIQUE); INSERT INTO t VALUES (1766417400);`,
			new:     `CREATE TABLE t (at TIMESTAMP DEFAULT '2000-01-01' UNIQUE);`,
			choices: []string{"change-type: to_timestamp(at)\n  at time zone 'UTC'"},
			query:   "SELECT at FROM t",
			expect:  "2025-12-22 15:30:00",
		},
		{
			name:    "a type that changes by dropping the column",
			old:     `CREATE TABLE t (id INT, a TEXT); CREATE INDEX i ON t (a); INSERT INTO t VALUES (1, 'x');`,
			new:     `CREATE TABLE t (id INT, a INT DEFAULT 3); CREATE INDEX i ON t (a);`,
			choices: []string{"drop-and-create"},
			query:   "SELECT a FROM t",
			expect:  "3",
		},
		{
			name:    "a column that becomes an identity of another type, after one another",
			old:     `CREATE TABLE t (id BIGINT NOT NULL); INSERT INTO t VALUES (41);`,
			new:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY);`,
			choices: []string{"after-existing-values", "change-type: id::int"},
			query:   "SELECT id FROM t UNION ALL SELECT nextval('t_id_seq')",
			expect:  "41,42",
		},
		{
			name:    "an identity past the rows",
			old:     `CREATE TABLE t (id INT PRIMARY KEY); INSERT INTO t VALUES (1), (41);`,
			new:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY PRIMARY KEY);`,
			choices: []string{"after-existing-values"},
			query:   "SELECT nextval('t_id_seq')",
			expect:  "42",
		},
		{
			name:    "a descending identity past the rows",
			old:     `CREATE TABLE t (id INT NOT NULL); INSERT INTO t VALUES (-1), (-41);`,
			new:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY (INCREMENT -1));`,
			choices: []string{"after-existing-values"},
			query:   "SELECT nextval('t_id_seq')",
			expect:  "-42",
		},
		{
			name:    "an identity of a table without rows",
			old:     `CREATE TABLE t (id INT NOT NULL);`,
			new:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY (START 7));`,
			choices: []string{"after-existing-values"},
			query:   "SELECT nextval('t_id_seq')",
			expect:  "7",
		},
		{
			name:    "an identity with a stated next value",
			old:     `CREATE TABLE t (id INT NOT NULL); INSERT INTO t VALUES (1), (2);`,
			new:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY);`,
			choices: []string{"stated-next-value: 1000"},
			query:   "SELECT nextval('t_id_seq')",
			expect:  "1000",
		},
		{
			name:    "an altered identity that goes on",
			old:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY); INSERT INTO t DEFAULT VALUES; INSERT INTO t DEFAULT VALUES;`,
			new:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY (INCREMENT 10));`,
			choices: []string{"keep-next-value"},
			query:   "SELECT nextval('t_id_seq')",
			expect:  "12",
		},
		{
			name:    "an altered identity that goes on past the rows",
			old:     `CREATE TABLE t (id INT GENERATED BY DEFAULT AS IDENTITY); INSERT INTO t VALUES (500);`,
			new:     `CREATE TABLE t (id INT GENERATED BY DEFAULT AS IDENTITY (MINVALUE 100 START 100));`,
			choices: []string{"after-existing-values"},
			query:   "SELECT nextval('t_id_seq')",
			expect:  "501",
		},
		{
			name:    "an altered sequence with a stated next value outside of its old limits",
			old:     `CREATE SEQUENCE numbers MAXVALUE 10; SELECT nextval('numbers');`,
			new:     `CREATE SEQUENCE numbers MINVALUE 100 MAXVALUE 200;`,
			choices: []string{"stated-next-value: 150"},
			query:   "SELECT nextval('numbers')",
			expect:  "150",
		},
		{
			name:    "an altered serial that goes on past the rows",
			old:     `CREATE TABLE t (id SERIAL); INSERT INTO t VALUES (30);`,
			new:     `CREATE TABLE t (id SERIAL); ALTER SEQUENCE t_id_seq INCREMENT 2;`,
			choices: []string{"after-existing-values"},
			query:   "SELECT nextval('t_id_seq')",
			expect:  "32",
		},
		{
			name:    "a text column that draws from a new sequence",
			old:     `CREATE TABLE t (id TEXT); INSERT INTO t VALUES ('9'), ('10');`,
			new:     `CREATE SEQUENCE numbers; CREATE TABLE t (id TEXT DEFAULT nextval('numbers'));`,
			choices: []string{"after-existing-values"},
			query:   "SELECT nextval('numbers')",
			expect:  "11",
		},
		{
			name:    "a default that computes with a new sequence",
			old:     `CREATE TABLE t (id TEXT); INSERT INTO t VALUES ('n9');`,
			new:     `CREATE SEQUENCE numbers; CREATE TABLE t (id TEXT DEFAULT 'n' || nextval('numbers'));`,
			choices: []string{"stated-next-value: 10"},
			query:   "SELECT nextval('numbers')",
			expect:  "10",
		},
		{
			name:    "a column that draws from a sequence that is ahead of it",
			old:     `CREATE SEQUENCE numbers; SELECT setval('numbers', 50); CREATE TABLE t (id INT); INSERT INTO t VALUES (3);`,
			new:     `CREATE SEQUENCE numbers; CREATE TABLE t (id INT DEFAULT nextval('numbers'));`,
			choices: []string{"after-existing-values"},
			query:   "SELECT nextval('numbers')",
			expect:  "51",
		},
		{
			name:    "a dropped identity",
			old:     `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY); INSERT INTO t DEFAULT VALUES;`,
			new:     `CREATE TABLE t (id INT NOT NULL);`,
			choices: []string{"drop"},
			query:   "SELECT id FROM t",
			expect:  "1",
		},
		{
			name:    "a table that becomes unlogged",
			old:     `CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`,
			new:     `CREATE UNLOGGED TABLE t (id INT);`,
			choices: []string{"set-unlogged"},
			query:   "SELECT id FROM t",
			expect:  "1",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			require.NoError(t, server.migrate(t, pool, tc.new, tc.choices...))
			assert.Equal(t, tc.expect, queryText(t, pool, tc.query))
		})
	}
}

// TestAVanishedTableHasAnOptionForEachCandidate: whichever new table the rows belong in, the path that renames the
// table to it keeps them there. A stop of another vanished table is inside each option, with the candidates that are
// still free.
func TestAVanishedTableHasAnOptionForEachCandidate(t *testing.T) {
	const (
		shop        = `CREATE SCHEMA shop; CREATE TABLE shop.carts (id uuid PRIMARY KEY); CREATE TABLE shop.orders (id uuid PRIMARY KEY);`
		ordersPhone = `CREATE TABLE shop.orders__phone (
			id uuid NOT NULL PRIMARY KEY REFERENCES shop.orders (id) ON DELETE CASCADE, details jsonb NOT NULL);
			INSERT INTO shop.orders VALUES ('00000000-0000-0000-0000-000000000001');
			INSERT INTO shop.orders__phone VALUES ('00000000-0000-0000-0000-000000000001', '{"a": 1}');`
		variantOf = `CREATE TABLE shop.%s (id uuid NOT NULL PRIMARY KEY REFERENCES shop.%s (id) ON DELETE CASCADE, details jsonb NOT NULL);`
		twoTables = `CREATE TABLE a (id INT, x INT); INSERT INTO a VALUES (1, 1); CREATE TABLE b (id INT, x INT); INSERT INTO b VALUES (2, 2);`
	)
	server := newRowsServer(t)
	for _, tc := range []struct {
		name, old, new string
		path           []string
		query, expect  string
	}{
		{
			name: "the candidate whose foreign key it keeps",
			old:  shop + ordersPhone,
			new: shop + fmt.Sprintf(variantOf, "carts__app", "carts") +
				fmt.Sprintf(variantOf, "orders__app", "orders"),
			path:   []string{`rename-to "shop"."orders__app"`},
			query:  "SELECT details::text FROM shop.orders__app",
			expect: `{"a": 1}`,
		},
		{
			name: "a candidate that comes after the first one by name, with nothing to tell them apart",
			old: `CREATE SCHEMA shop; CREATE TABLE shop.orders__phone (id uuid NOT NULL PRIMARY KEY, details jsonb NOT NULL);
				INSERT INTO shop.orders__phone VALUES ('00000000-0000-0000-0000-000000000001', '{"a": 1}');`,
			new: `CREATE SCHEMA shop;
				CREATE TABLE shop.orders__app (id uuid NOT NULL PRIMARY KEY, details jsonb NOT NULL);
				CREATE TABLE shop.carts__app (id uuid NOT NULL PRIMARY KEY, details jsonb NOT NULL);`,
			path:   []string{`rename-to "shop"."orders__app"`},
			query:  "SELECT details::text FROM shop.orders__app",
			expect: `{"a": 1}`,
		},
		{
			name: "the second of two candidates that keep the same foreign key",
			old:  shop + ordersPhone,
			new: shop + fmt.Sprintf(variantOf, "orders__app", "orders") +
				fmt.Sprintf(variantOf, "orders__email", "orders"),
			path:   []string{`rename-to "shop"."orders__email"`},
			query:  "SELECT details::text FROM shop.orders__email",
			expect: `{"a": 1}`,
		},
		{
			name: "the candidate that the references of another table follow",
			old: `CREATE TABLE parent (id int PRIMARY KEY); CREATE TABLE child (parent_id int REFERENCES parent (id));
				INSERT INTO parent VALUES (7); INSERT INTO child VALUES (7);`,
			new:    `CREATE TABLE other (id int PRIMARY KEY); CREATE TABLE renamed_parent (id int PRIMARY KEY); CREATE TABLE child (parent_id int REFERENCES renamed_parent (id));`,
			path:   []string{`rename-to "public"."renamed_parent"`},
			query:  "SELECT id FROM renamed_parent JOIN child ON parent_id = id",
			expect: "7",
		},
		{
			name:   "two vanished tables renamed crosswise",
			old:    twoTables,
			new:    `CREATE TABLE c (id INT, x INT); CREATE TABLE d (id INT, x INT);`,
			path:   []string{`rename-to "public"."d"`, `rename-to "public"."c"`},
			query:  "SELECT (SELECT x FROM c) * 10 + (SELECT x FROM d)",
			expect: "21",
		},
		{
			name:   "a vanished table dropped and the other one renamed to the candidate that the first could have become",
			old:    twoTables,
			new:    `CREATE TABLE c (id INT, x INT); CREATE TABLE d (id INT, x INT);`,
			path:   []string{"drop-and-create", `rename-to "public"."c"`},
			query:  "SELECT (SELECT x FROM c) * 10 + (SELECT count(*) FROM d)",
			expect: "20",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			require.NoError(t, server.migrate(t, pool, tc.new, tc.path...))
			assert.Equal(t, tc.expect, queryText(t, pool, tc.query))
		})
	}
}

// TestTheOptionsOfAVanishedTableComeMostSimilarFirst: a foreign key that a candidate keeps puts it ahead of one that
// comes first by name.
func TestTheOptionsOfAVanishedTableComeMostSimilarFirst(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct {
		name, old, new, table string
		options               []string
	}{
		{
			name: "its own foreign key",
			old: `CREATE TABLE carts (id INT PRIMARY KEY); CREATE TABLE orders (id INT PRIMARY KEY);
				CREATE TABLE orders_phone (id INT PRIMARY KEY REFERENCES orders (id));`,
			new: `CREATE TABLE carts (id INT PRIMARY KEY); CREATE TABLE orders (id INT PRIMARY KEY);
				CREATE TABLE carts_app (id INT PRIMARY KEY REFERENCES carts (id));
				CREATE TABLE orders_app (id INT PRIMARY KEY REFERENCES orders (id));`,
			table:   `table "public"."orders_phone"`,
			options: []string{`rename-to "public"."orders_app"`, `rename-to "public"."carts_app"`, "drop-and-create"},
		},
		{
			name:    "the foreign key of another table",
			old:     `CREATE TABLE parent (id INT PRIMARY KEY); CREATE TABLE child (parent_id INT REFERENCES parent (id));`,
			new:     `CREATE TABLE other (id INT PRIMARY KEY); CREATE TABLE renamed_parent (id INT PRIMARY KEY); CREATE TABLE child (parent_id INT REFERENCES renamed_parent (id));`,
			table:   `table "public"."parent"`,
			options: []string{`rename-to "public"."renamed_parent"`, `rename-to "public"."other"`, "drop-and-create"},
		},
		{
			name: "a foreign key that references its own table",
			old:  `CREATE TABLE elsewhere (id INT PRIMARY KEY); CREATE TABLE node (id INT PRIMARY KEY, parent_id INT REFERENCES node (id));`,
			new: `CREATE TABLE elsewhere (id INT PRIMARY KEY); CREATE TABLE a_unrelated (id INT PRIMARY KEY, parent_id INT REFERENCES elsewhere (id));
				CREATE TABLE tree (id INT PRIMARY KEY, parent_id INT REFERENCES tree (id));`,
			table:   `table "public"."node"`,
			options: []string{`rename-to "public"."tree"`, `rename-to "public"."a_unrelated"`, "drop-and-create"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			assert.Equal(t, tc.options, stopstest.Options(server.generate(t, pool, tc.new).Statements)[tc.table])
		})
	}
}

// TestAVanishedColumnHasAnOptionForEachCandidate: whichever new column the values belong in, the path that renames
// the column to it keeps them there, with what reads the column. A stop of another vanished column of the table is
// inside each option, with the candidates that are still free.
func TestAVanishedColumnHasAnOptionForEachCandidate(t *testing.T) {
	const (
		oneColumn = `CREATE TABLE t (id INT, a INT); CREATE VIEW v AS SELECT a AS amount FROM t; INSERT INTO t VALUES (1, 7);`
		twoNew    = `CREATE TABLE t (id INT, b INT, c INT); CREATE VIEW v AS SELECT c AS amount FROM t;`
		twoOld    = `CREATE TABLE t (a INT, b INT); INSERT INTO t VALUES (1, 2);`
		twoOthers = `CREATE TABLE t (c INT, d INT);`

		referencing = `CREATE TABLE x (id INT PRIMARY KEY); CREATE TABLE t (a INT REFERENCES x); INSERT INTO x VALUES (7); INSERT INTO t VALUES (7);`
		referenced  = `CREATE TABLE t (a INT PRIMARY KEY); CREATE TABLE r (t_id INT REFERENCES t); INSERT INTO t VALUES (7), (8); INSERT INTO r VALUES (7), (8);`
	)
	server := newRowsServer(t)
	for _, tc := range []struct {
		name, old, new string
		path           []string
		query, expect  string
	}{
		{
			name:   "the first candidate",
			old:    oneColumn,
			new:    twoNew,
			path:   []string{`rename-to "b"`},
			query:  "SELECT b * 10 + coalesce(c, 0) FROM t UNION ALL SELECT coalesce(amount, -1) FROM v",
			expect: "-1,70",
		},
		{
			name:   "a candidate after the first one, that a view reads",
			old:    oneColumn,
			new:    twoNew,
			path:   []string{`rename-to "c"`},
			query:  "SELECT coalesce(b, 0) * 10 + c FROM t UNION ALL SELECT amount + 1 FROM v",
			expect: "7,8",
		},
		{
			name:   "two vanished columns renamed crosswise",
			old:    twoOld,
			new:    twoOthers,
			path:   []string{`rename-to "d"`, `rename-to "c"`},
			query:  "SELECT c * 10 + d FROM t",
			expect: "21",
		},
		{
			name:   "a vanished column dropped and the other one renamed to the candidate that the first could have become",
			old:    twoOld,
			new:    twoOthers,
			path:   []string{"drop-and-create", `rename-to "c"`},
			query:  "SELECT c * 10 + coalesce(d, 0) FROM t",
			expect: "20",
		},
		{
			name:   "a column of another type, after the most similar one is dropped",
			old:    `CREATE TABLE t (a TEXT, b INT); INSERT INTO t VALUES ('5', 2);`,
			new:    `CREATE TABLE t (c INT);`,
			path:   []string{"drop-and-create", `rename-to "c": c::int`},
			query:  "SELECT c FROM t",
			expect: "5",
		},
		{
			name:   "a foreign key goes with the first candidate and is not made for the other one",
			old:    referencing,
			new:    `CREATE TABLE x (id INT PRIMARY KEY); CREATE TABLE t (b INT NOT NULL DEFAULT 0, c INT REFERENCES x);`,
			path:   []string{`rename-to "b"`},
			query:  "SELECT b * 10 + coalesce(c, 0) FROM t",
			expect: "70",
		},
		{
			name:   "a foreign key stays with the candidate that keeps it, beside a new column whose values it refuses",
			old:    referencing,
			new:    `CREATE TABLE x (id INT PRIMARY KEY); CREATE TABLE t (b INT NOT NULL DEFAULT 0, c INT REFERENCES x);`,
			path:   []string{`rename-to "c"`},
			query:  "SELECT b * 10 + c FROM t",
			expect: "7",
		},
		{
			name:   "a foreign key that the target does not have is not made for the only candidate",
			old:    referencing,
			new:    `CREATE TABLE x (id INT PRIMARY KEY); CREATE TABLE t (b INT NOT NULL DEFAULT 0);`,
			path:   []string{"drop-and-create"},
			query:  "SELECT b FROM t",
			expect: "0",
		},
		{
			name:   "a generated column goes with the candidate that it reads",
			old:    `CREATE TABLE t (id INT, a INT, total INT GENERATED ALWAYS AS (id + a) STORED); INSERT INTO t VALUES (1, 100);`,
			new:    `CREATE TABLE t (id INT, b INT, c INT, total INT GENERATED ALWAYS AS (id + c) STORED);`,
			path:   []string{`rename-to "c"`},
			query:  "SELECT total + c FROM t",
			expect: "201",
		},
		{
			name:   "a key that another table references goes with the rows",
			old:    referenced,
			new:    `CREATE TABLE t (b INT NOT NULL DEFAULT 0, c INT PRIMARY KEY); CREATE TABLE r (t_id INT REFERENCES t);`,
			path:   []string{`rename-to "c"`},
			query:  "SELECT b * 10 + c FROM t JOIN r ON t_id = c",
			expect: "7,8",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			require.NoError(t, server.migrate(t, pool, tc.new, tc.path...))
			assert.Equal(t, tc.expect, queryText(t, pool, tc.query))
		})
	}
}

// TestTheOptionsOfAVanishedColumnComeMostSimilarFirst: a candidate of the same type comes ahead of one that comes
// first by name.
func TestTheOptionsOfAVanishedColumnComeMostSimilarFirst(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (a INT);`)
	assert.Equal(t, map[string][]string{
		`column "public"."t"."a"`: {`rename-to "c"`, `rename-to "b"`, "drop-and-create"},
	}, stopstest.Options(server.generate(t, pool, `CREATE TABLE t (b TEXT, c INT);`).Statements))
}

// TestAStatementOfAStopFailsWhenItIsRun: a plan with a stop that nobody decided about changes nothing in one
// transaction, and neither does one with a part that nobody wrote.
func TestAStatementOfAStopFailsWhenItIsRun(t *testing.T) {
	server := newRowsServer(t)
	const integerAmount = `CREATE TABLE t (amount INT);`
	pool, _ := server.database(t, `CREATE TABLE t (amount NUMERIC); INSERT INTO t VALUES (1.7);`)
	stop := server.generate(t, pool, integerAmount).Statements[0]
	require.NotNil(t, stop.Stop())
	_, err := pool.Exec(stop.ToSQL())
	assert.ErrorContains(t, err, "decide about column")
	assert.Error(t, server.migrate(t, pool, integerAmount, "change-type: <expression>"))
	assert.Equal(t, "1.7", queryText(t, pool, "SELECT amount FROM t"))
}

// TestAStatementWithoutAClaimIsAStop: a statement about which nobody says that it keeps the stored data is not run.
func TestAStatementWithoutAClaimIsAStop(t *testing.T) {
	plan, err := diff.Plan{}.InsertStatement(0, diff.Statement{DDL: "DELETE FROM t"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"statement DELETE FROM t": {"run"}}, stopstest.Options(plan.Statements))
	assert.NotContains(t, plan.Statements[0].ToSQL(), "DELETE FROM t;")
	assert.NotNil(t, diff.Statement{DDL: "DELETE FROM t"}.Stop())
}

// TestAChangedStoredExpressionIsAStop: SET EXPRESSION, which PostgreSQL has since 17, writes another value into
// every row.
func TestAChangedStoredExpressionIsAStop(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (amount NUMERIC, fee NUMERIC GENERATED ALWAYS AS (amount * 0.02) STORED); INSERT INTO t VALUES (100);`)
	const target = `CREATE TABLE t (amount NUMERIC, fee NUMERIC GENERATED ALWAYS AS (amount * 0.03) STORED);`
	if queryText(t, pool, "SELECT current_setting('server_version_num')::int >= 170000") == "false" {
		_, err := diff.Generate(context.Background(), diff.DBSchemaSource(pool), diff.DDLSchemaSource([]string{target}), diff.WithTempDbFactory(server.factory))
		assert.ErrorContains(t, err, "SET EXPRESSION needs PostgreSQL 17")
		return
	}
	assert.Equal(t, map[string][]string{`column "public"."t"."fee"`: {"set-expression"}}, stopstest.Options(server.generate(t, pool, target).Statements))
	require.NoError(t, server.migrate(t, pool, target, "set-expression"))
	assert.Equal(t, "3.00", queryText(t, pool, "SELECT fee FROM t"))
}

// TestThePathsThroughTheStopsOfVanishedColumnsHaveALimit: up to the limit every candidate has an option. Past it the
// stops stay, each says what its column could have become, and nothing is chosen.
func TestThePathsThroughTheStopsOfVanishedColumnsHaveALimit(t *testing.T) {
	server := newRowsServer(t)
	table := func(prefix string, n int) string {
		ddl := "CREATE TABLE t (id INT"
		for i := range n {
			ddl += fmt.Sprintf(", %s_%d INT", prefix, i)
		}
		return ddl + ");"
	}

	t.Run("two columns and three candidates, 13 paths", func(t *testing.T) {
		pool, _ := server.database(t, table("old", 2))
		all := []string{`rename-to "new_0"`, `rename-to "new_1"`, `rename-to "new_2"`, "drop-and-create"}
		options := stopstest.Options(server.generate(t, pool, table("new", 3)).Statements)
		require.Len(t, options, 2)
		assert.Equal(t, all, options[`column "public"."t"."old_0"`])
		assert.ElementsMatch(t, all, options[`column "public"."t"."old_1"`])
	})

	t.Run("one column and thirteen candidates, 14 paths", func(t *testing.T) {
		pool, _ := server.database(t, table("old", 1))
		var stops []*diff.Stop
		for _, stmt := range server.generate(t, pool, table("new", 13)).Statements {
			if stop := stmt.Stop(); stop != nil {
				stops = append(stops, stop)
			}
		}
		require.Len(t, stops, 1)
		require.Len(t, stops[0].Options, 1)
		assert.Equal(t, `column "public"."t"."old_0"`, stops[0].Object)
		assert.Equal(t, "drop-and-create", stops[0].Options[0].Name)
		for i := range 13 {
			assert.Contains(t, stops[0].Options[0].Comment, fmt.Sprintf(`column "public"."t"."new_%d"`, i))
		}
		assert.Contains(t, stops[0].Options[0].Comment, "more than 13 paths")
		assert.Contains(t, stops[0].Options[0].Comment, "make the rename a change of its own")
		require.NoError(t, server.migrate(t, pool, table("new", 13), "drop-and-create"))
	})
}

// TestADroppedTableTakesAlongWhatARenameCannot: no statement is planned for the rule, so a renamed table would keep
// it, and the plan falls back to the drop.
func TestADroppedTableTakesAlongWhatARenameCannot(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE a (id INT); CREATE RULE keep AS ON DELETE TO a DO INSTEAD NOTHING;`)
	statements := server.generate(t, pool, `CREATE TABLE b (id INT);`).Statements
	assert.Equal(t, map[string][]string{`table "public"."a"`: {"drop"}}, stopstest.Options(statements))
	for _, stmt := range statements {
		if stmt.Stop() != nil {
			assert.Contains(t, stmt.Stop().Options[0].Comment, `It could have become table "public"."b"`)
		}
	}
}

// countingFactory counts the temporary databases, each of which is a copy of the schema.
type countingFactory struct {
	tempdb.Factory
	created int
}

func (f *countingFactory) Create(ctx context.Context) (*tempdb.Database, error) {
	f.created++
	return f.Factory.Create(ctx)
}

// TestAnUnrelatedErrorIsNotSearchedForInEveryRename: the error of a plan does not cost a plan for each pair.
func TestAnUnrelatedErrorIsNotSearchedForInEveryRename(t *testing.T) {
	server := newRowsServer(t)
	databases := func(tables int) int {
		old, new := `CREATE TYPE m AS ENUM ('a', 'b'); CREATE TABLE e (id m);`, `CREATE TYPE m AS ENUM ('a'); CREATE TABLE e (id m);`
		for i := range tables {
			old += fmt.Sprintf("CREATE TABLE t%d (id INT, a INT);", i)
			new += fmt.Sprintf("CREATE TABLE t%d (id INT, b INT);", i)
		}
		pool, _ := server.database(t, old)
		factory := &countingFactory{Factory: server.factory}
		_, err := diff.Generate(context.Background(), diff.DBSchemaSource(pool), diff.DDLSchemaSource([]string{new}), diff.WithTempDbFactory(factory))
		require.Error(t, err)
		return factory.created
	}
	assert.Equal(t, 2, databases(4)-databases(2), "one for each pair more")
}

// TestAnUnloggedIdentityOfRowsIsAStop: a crash sets the new sequence back to its start, and the rows stay.
func TestAnUnloggedIdentityOfRowsIsAStop(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (id INT NOT NULL); INSERT INTO t VALUES (1);`)
	if queryText(t, pool, "SELECT current_setting('server_version_num')::int >= 150000") == "false" {
		return // Sequences have no persistence of their own.
	}
	const target = `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY); ALTER SEQUENCE t_id_seq SET UNLOGGED;`
	assert.Equal(t, map[string][]string{
		`identity of column "public"."t"."id"`: {"after-existing-values", "stated-next-value"},
		`sequence "public"."t_id_seq"`:         {"set-unlogged"},
	}, stopstest.Options(server.generate(t, pool, target).Statements))
}

// TestADefaultOfADomainOnRows: the option sets the default, and a default that draws nothing needs no decision.
func TestADefaultOfADomainOnRows(t *testing.T) {
	server := newRowsServer(t)
	const drawingFunction = `CREATE SEQUENCE numbers START 10; CREATE FUNCTION next_id() RETURNS BIGINT LANGUAGE sql AS $$ SELECT nextval('numbers') $$;`
	pool, _ := server.database(t, drawingFunction+`CREATE DOMAIN number AS BIGINT; CREATE TABLE t (id number); INSERT INTO t VALUES (1);`)
	require.NoError(t, server.migrate(t, pool, drawingFunction+`CREATE DOMAIN number AS BIGINT DEFAULT next_id(); CREATE TABLE t (id number);`, "set-default"))
	_, err := pool.Exec("INSERT INTO t DEFAULT VALUES")
	require.NoError(t, err)
	assert.Equal(t, "1,10", queryText(t, pool, "SELECT id::bigint FROM t"))
	require.NoError(t, server.migrate(t, pool, drawingFunction+`CREATE DOMAIN number AS BIGINT DEFAULT 3; CREATE TABLE t (id number);`))
}

func TestAStatedNextValueThatARowHasReachedFails(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (id INT NOT NULL); INSERT INTO t VALUES (10);`)
	err := server.migrate(t, pool, `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY);`, "stated-next-value: 10")
	assert.ErrorContains(t, err, "have reached the next value 10")
	assert.Equal(t, "0", queryText(t, pool, "SELECT count(*) FROM pg_sequences"))
}

// TestATimeoutModifierReachesTheOptions: the statement of an option is a statement of the plan.
func TestATimeoutModifierReachesTheOptions(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (id INT);`)
	plan := server.generate(t, pool, ``).ApplyStatementTimeoutModifier(regexp.MustCompile("DROP TABLE"), time.Hour)
	kept, err := stopstest.Keep(plan.Statements, []string{"drop"})
	require.NoError(t, err)
	assert.Equal(t, time.Hour, kept[0].Timeout)
}

// TestARenameThatCannotBePlannedLeavesTheOthers: a view still has the name of the new table, so the table has no
// option to be renamed and says why. The column of another table keeps both of its options.
// A table that goes to another schema keeps its rows, and everything that belongs to it.
func TestATableThatMovesToAnotherSchema(t *testing.T) {
	const belongings = `
		CREATE TABLE %[1]s.t (id SERIAL PRIMARY KEY, code INT GENERATED ALWAYS AS IDENTITY, amount NUMERIC, note TEXT);
		CREATE INDEX t_amount ON %[1]s.t (amount);
		COMMENT ON TABLE %[1]s.t IS 'moves';
		CREATE TABLE child (t_id INT REFERENCES %[1]s.t (id));
		CREATE VIEW amounts AS SELECT amount FROM %[1]s.t;
		CREATE FUNCTION amount_of(t %[1]s.t) RETURNS NUMERIC LANGUAGE sql RETURN t.amount;
		ALTER TABLE %[1]s.t ENABLE ROW LEVEL SECURITY;
		CREATE POLICY positive ON %[1]s.t USING (amount > 0);
	`
	const rows = `INSERT INTO a.t (amount, note) VALUES (10, 'x'), (20, 'y'); INSERT INTO child VALUES (2);`
	in := func(schemaName string) string { return fmt.Sprintf(belongings, schemaName) }
	server := newRowsServer(t)

	for _, tc := range []struct {
		name, old, new string
		choices        []string
		want           string
	}{
		{
			name:    "to a schema that exists",
			old:     `CREATE SCHEMA a; CREATE SCHEMA b;` + in("a") + rows,
			new:     `CREATE SCHEMA a; CREATE SCHEMA b;` + in("b"),
			choices: []string{`set-schema-to "b"."t"`},
			want:    "30",
		},
		{
			name:    "to a schema that the plan creates, out of one that it drops",
			old:     `CREATE SCHEMA a;` + in("a") + rows,
			new:     `CREATE SCHEMA b; COMMENT ON SCHEMA b IS 'new';` + in("b"),
			choices: []string{`set-schema-to "b"."t"`},
			want:    "30",
		},
		{
			name: "with a column that is dropped, one that is added and an index with another name",
			old:  `CREATE SCHEMA a; CREATE SCHEMA b;` + in("a") + rows,
			new: `CREATE SCHEMA a; CREATE SCHEMA b;` + strings.NewReplacer("note TEXT", "label INT, more INT DEFAULT 5", "t_amount", "t_by_amount").
				Replace(in("b")),
			choices: []string{`set-schema-to "b"."t"`, "drop-and-create"},
			want:    "30",
		},
		{
			name:    "that is created again after all",
			old:     `CREATE SCHEMA a; CREATE TABLE a.t (id INT, amount NUMERIC); INSERT INTO a.t VALUES (1, 10);`,
			new:     `CREATE SCHEMA b; CREATE TABLE b.t (id INT, amount NUMERIC);`,
			choices: []string{"drop-and-create"},
			want:    "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			require.NoError(t, server.migrate(t, pool, tc.new, tc.choices...))
			assert.Equal(t, tc.want, queryText(t, pool, "SELECT coalesce(sum(amount)::text, '') FROM b.t"))
		})
	}
}

func TestAMoveThatIsNotOfferedSaysWhy(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct {
		name, old, new string
		options        []string
		comment        string
	}{
		{
			"a view has the name", `CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE a.t (id INT); CREATE VIEW b.t AS SELECT 1 AS id;`,
			`CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE b.t (id INT);`,
			[]string{"drop"}, `It could have become table "b"."t"`,
		},
		{
			"no column is the same", `CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE a.t (id INT);`,
			`CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE b.t (other INT);`,
			[]string{"drop"}, "",
		},
		{
			"the name is another one too", `CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE a.t (id INT);`,
			`CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE b.u (id INT);`,
			[]string{"drop"}, "",
		},
		{
			"a table of the same schema fits too", `CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE a.t (id INT);`,
			`CREATE SCHEMA a; CREATE SCHEMA b; CREATE TABLE b.t (id INT); CREATE TABLE a.u (id INT);`,
			[]string{`rename-to "a"."u"`, `set-schema-to "b"."t"`, "drop-and-create"}, "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			for _, stmt := range server.generate(t, pool, tc.new).Statements {
				if stmt.Stop() != nil && stmt.Stop().Object == `table "a"."t"` {
					assert.Equal(t, tc.options, stopstest.Options([]diff.Statement{stmt})[`table "a"."t"`])
					assert.Contains(t, stmt.Stop().Options[0].Comment, tc.comment)
					return
				}
			}
			t.Fatal("the plan has no stop for the table")
		})
	}
}

func TestARenameThatCannotBePlannedLeavesTheOthers(t *testing.T) {
	server := newRowsServer(t)
	const target = `CREATE TABLE b (id INT); CREATE TABLE t (id INT, d INT);`
	pool, _ := server.database(t, `CREATE TABLE a (id INT); CREATE VIEW b AS SELECT 1 AS id; CREATE TABLE t (id INT, c INT); INSERT INTO t VALUES (1, 2);`)
	plan := server.generate(t, pool, target)
	assert.Equal(t, map[string][]string{
		`table "public"."a"`:      {"drop"},
		`column "public"."t"."c"`: {`rename-to "d"`, "drop-and-create"},
	}, stopstest.Options(plan.Statements))
	for _, stmt := range plan.Statements {
		if stmt.Stop() != nil && stmt.Stop().Object == `table "public"."a"` {
			assert.Contains(t, stmt.Stop().Options[0].Comment, `It could have become table "public"."b"`)
			assert.Contains(t, stmt.Stop().Options[0].Comment, "already exists")
		}
	}
	require.NoError(t, server.migrate(t, pool, target, `rename-to "d"`, "drop"))
	assert.Equal(t, "2", queryText(t, pool, "SELECT d FROM t"))
}

// TestARenameWhoseTypeCannotChangeLeavesTheOthers: a policy reads the column, so PostgreSQL does not change its
// type. The rename of the other table keeps both of its options.
func TestARenameWhoseTypeCannotChangeLeavesTheOthers(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (a INT); CREATE POLICY p ON t FOR INSERT WITH CHECK (a > 0); CREATE TABLE u (c INT);`)
	plan := server.generate(t, pool, `CREATE TABLE t (b BIGINT); CREATE POLICY p ON t FOR INSERT WITH CHECK (b > 0); CREATE TABLE u (d INT);`)
	assert.Equal(t, map[string][]string{
		`column "public"."t"."a"`: {"drop"},
		`column "public"."u"."c"`: {`rename-to "d"`, "drop-and-create"},
	}, stopstest.Options(plan.Statements))
}

// TestTheCommentOfAStopSaysWhatToDo: an option that needs a person, or that cannot do everything, says so where
// the choice is made.
func TestTheCommentOfAStopSaysWhatToDo(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct{ name, old, new, option, comment string }{
		{
			"a rename with a type that does not hold every value", `CREATE TABLE t (a NUMERIC);`, `CREATE TABLE t (b INT);`,
			`rename-to "b"`, "write the expression that gives each row its new value",
		},
		{
			"a new default from a sequence that the plan creates", `CREATE TABLE t (a INT);`,
			`CREATE SEQUENCE s; CREATE TABLE t (b INT DEFAULT nextval('s'));`,
			"drop-and-create", "get the old default or none",
		},
		{
			"a new default from a function that the plan creates", `CREATE TABLE t (a INT);`,
			`CREATE FUNCTION f() RETURNS INT LANGUAGE sql AS 'SELECT 1'; CREATE TABLE t (b INT DEFAULT f());`,
			"drop-and-create", "get the old default or none",
		},
		{
			"a rename that the plan cannot do", `CREATE TABLE t (a INT);`,
			`CREATE TYPE mood AS ENUM ('ok'); CREATE TABLE t (b mood);`,
			"drop", "make the rename a change of its own",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			comments := make(map[string]string)
			for _, stmt := range server.generate(t, pool, tc.new).Statements {
				if stmt.Stop() != nil && stmt.Stop().Object == `column "public"."t"."a"` {
					for _, option := range stmt.Stop().Options {
						comments[option.Name] = option.Comment
					}
				}
			}
			assert.Contains(t, comments[tc.option], tc.comment)
		})
	}
}

// TestAnOptionThatTheServerCannotDoIsNotOffered: before PostgreSQL 17 a generated column cannot read another
// column, so the one that it reads cannot be dropped and created. The rename says why it stands alone.
func TestAnOptionThatTheServerCannotDoIsNotOffered(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (id INT, a INT, total INT GENERATED ALWAYS AS (id + a) STORED);`)
	statements := server.generate(t, pool, `CREATE TABLE t (id INT, b INT, total INT GENERATED ALWAYS AS (id + b) STORED);`).Statements
	expected := []string{`rename-to "b"`, "drop-and-create"}
	if queryText(t, pool, "SELECT current_setting('server_version_num')::int >= 170000") == "false" {
		expected = expected[:1]
		assert.Contains(t, statements[0].Stop().Options[0].Comment, "SET EXPRESSION needs PostgreSQL 17")
	}
	assert.Equal(t, map[string][]string{`column "public"."t"."a"`: expected}, stopstest.Options(statements))
}

// TestACandidateThatCannotBeRenamedToLeavesTheOthers: the option that loses the values says what is missing and why.
func TestACandidateThatCannotBeRenamedToLeavesTheOthers(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (a INT);`)
	statements := server.generate(t, pool, `CREATE TYPE mood AS ENUM ('ok'); CREATE TABLE t (b mood, c INT);`).Statements
	assert.Equal(t, map[string][]string{`column "public"."t"."a"`: {`rename-to "c"`, "drop-and-create"}}, stopstest.Options(statements))
	for _, stmt := range statements {
		if stop := stmt.Stop(); stop != nil {
			assert.Empty(t, stop.Options[0].Comment)
			assert.Contains(t, stop.Options[1].Comment, `It could have become column "public"."t"."b"`)
			assert.Contains(t, stop.Options[1].Comment, "make the rename a change of its own")
		}
	}
}

// TestARenameThatChangesWhatAnotherColumnIsComputedFromAsksAboutThatOne: the expression of the generated column reads
// the other candidate, so the rename to the first one computes its values again. Before PostgreSQL 17 no statement does
// that, and only the other candidate is left.
func TestARenameThatChangesWhatAnotherColumnIsComputedFromAsksAboutThatOne(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE t (id INT, a INT, total INT GENERATED ALWAYS AS (id + a) STORED); INSERT INTO t VALUES (1, 100);`)
	const target = `CREATE TABLE t (id INT, b INT, c INT DEFAULT 5, total INT GENERATED ALWAYS AS (id + c) STORED);`
	options := stopstest.Options(server.generate(t, pool, target).Statements)
	if queryText(t, pool, "SELECT current_setting('server_version_num')::int >= 170000") == "false" {
		assert.Equal(t, map[string][]string{`column "public"."t"."a"`: {`rename-to "c"`}}, options)
		return
	}
	assert.Equal(t, map[string][]string{
		`column "public"."t"."a"`:     {`rename-to "b"`, `rename-to "c"`, "drop-and-create"},
		`column "public"."t"."total"`: {"set-expression"},
	}, options)
	require.NoError(t, server.migrate(t, pool, target, `rename-to "b"`, "set-expression"))
	assert.Equal(t, "100,6", queryText(t, pool, "SELECT b || ',' || total FROM t"))
}

// TestAPlanIsTheSameForTheSameSchemas: only the names of temporary objects are drawn at random.
func TestAPlanIsTheSameForTheSameSchemas(t *testing.T) {
	server := newRowsServer(t)
	pool, _ := server.database(t, `CREATE TABLE a (id INT, x INT, y TEXT); CREATE TABLE c (id INT); CREATE SEQUENCE s; CREATE VIEW v AS SELECT x FROM a;`)
	const target = `CREATE TABLE b (id INT, z INT, y VARCHAR(3)); CREATE UNLOGGED TABLE c (id INT); CREATE VIEW v AS SELECT z AS x FROM b;`
	assert.Equal(t, server.generate(t, pool, target), server.generate(t, pool, target))
}

// TestThePathsThroughTheStopsOfVanishedTablesHaveALimit: each path holds the rest of the plan and is validated in a
// temporary database of its own. Up to the limit every candidate has an option. Past it the stops stay, each says what
// its table could have become, and nothing is chosen.
func TestThePathsThroughTheStopsOfVanishedTablesHaveALimit(t *testing.T) {
	server := newRowsServer(t)
	tables := func(prefix string, n int) string {
		var ddl string
		for i := range n {
			ddl += fmt.Sprintf("CREATE TABLE %s_%d (id INT);", prefix, i)
		}
		return ddl
	}

	t.Run("two tables and three candidates, 13 paths", func(t *testing.T) {
		pool, _ := server.database(t, tables("old", 2))
		all := []string{`rename-to "public"."new_0"`, `rename-to "public"."new_1"`, `rename-to "public"."new_2"`, "drop-and-create"}
		options := stopstest.Options(server.generate(t, pool, tables("new", 3)).Statements)
		assert.Equal(t, map[string][]string{`table "public"."old_0"`: all, `table "public"."old_1"`: options[`table "public"."old_1"`]}, options)
		assert.ElementsMatch(t, all, options[`table "public"."old_1"`])
	})

	for _, tc := range []struct {
		name          string
		vanished, new int
	}{
		{"one table and thirteen candidates, 14 paths", 1, 13},
		{"four tables and four candidates, 209 paths", 4, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tables("old", tc.vanished))
			statements := server.generate(t, pool, tables("new", tc.new)).Statements
			var path []string
			for i := range tc.vanished {
				require.Len(t, statements, 1, "the stop of the next table is inside the option")
				stop, ok := statements[0].StoredData.(*diff.Stop)
				require.True(t, ok)
				assert.Equal(t, fmt.Sprintf(`table "public"."old_%d"`, i), stop.Object)
				require.Len(t, stop.Options, 1)
				assert.Equal(t, "drop-and-create", stop.Options[0].Name)
				assert.Contains(t, stop.Options[0].Comment, "Loses the data of "+stop.Object)
				assert.Contains(t, stop.Options[0].Comment, "more than 13 paths")
				assert.Contains(t, stop.Options[0].Comment, "make the rename a change of its own")
				for j := range tc.new {
					candidate := fmt.Sprintf(`table "public"."new_%d"`, j)
					assert.Contains(t, statements[0].Hazards[0].Message, candidate)
					assert.Contains(t, stop.Options[0].Comment, candidate)
				}
				path = append(path, "drop-and-create")
				statements = stop.Options[0].Statements
			}
			require.NoError(t, server.migrate(t, pool, tables("new", tc.new), path...))
		})
	}
}
