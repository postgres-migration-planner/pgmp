package diff

import (
	"context"
	"crypto/rand"
	"database/sql"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v4/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/postgres-migration-planner/pgmp/internal/pgengine"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/postgres-migration-planner/pgmp/pkg/log"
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

func (s rowsServer) database(t *testing.T, ddl string) (*sql.DB, schema.Schema) {
	t.Helper()
	db, err := s.engine.CreateDatabase()
	require.NoError(t, err)
	pool, err := sql.Open("pgx", db.GetDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	_, err = pool.Exec(ddl)
	require.NoError(t, err)
	read, err := schema.GetSchema(context.Background(), pool)
	require.NoError(t, err)
	return pool, read
}

func apply(t *testing.T, pool *sql.DB, statements []Statement) {
	t.Helper()
	for _, stmt := range statements {
		_, err := pool.Exec(stmt.ToSQL())
		require.NoError(t, err, stmt.DDL)
	}
}

func queryText(t *testing.T, pool *sql.DB, query string) string {
	t.Helper()
	var text string
	require.NoError(t, pool.QueryRow("SELECT coalesce(string_agg(v::text, ',' ORDER BY v), '') FROM ("+query+") AS q (v)").Scan(&text))
	return text
}

// TestDataLossesNamesEveryLoss: a step that can lose what the rows hold is found and names the object.
func TestDataLossesNamesEveryLoss(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct{ name, old, new, names string }{
		{
			name:  "a renamed column",
			old:   `CREATE TABLE t (id INT, amount_old NUMERIC NOT NULL DEFAULT 0); INSERT INTO t VALUES (1, 100);`,
			new:   `CREATE TABLE t (id INT, amount_new NUMERIC NOT NULL DEFAULT 0);`,
			names: "amount_old",
		},
		{
			name:  "a renamed table",
			old:   `CREATE TABLE t_old (id INT); INSERT INTO t_old VALUES (1);`,
			new:   `CREATE TABLE t_new (id INT);`,
			names: "t_old",
		},
		{
			name:  "a numeric with fewer decimals",
			old:   `CREATE TABLE t (amount NUMERIC(38, 18)); INSERT INTO t VALUES (10.129999999999999999);`,
			new:   `CREATE TABLE t (amount NUMERIC(18, 2));`,
			names: "amount",
		},
		{
			name:  "an unlimited numeric that gets a scale",
			old:   `CREATE TABLE t (amount NUMERIC); INSERT INTO t VALUES (0.12345678901234567899);`,
			new:   `CREATE TABLE t (amount NUMERIC(36, 18));`,
			names: "amount",
		},
		{
			name:  "a shorter varchar",
			old:   `CREATE TABLE t (label VARCHAR(20)); INSERT INTO t VALUES ('abcdefghij');`,
			new:   `CREATE TABLE t (label VARCHAR(4));`,
			names: "label",
		},
		{
			name:  "a timestamp that becomes a date",
			old:   `CREATE TABLE t (happened_at TIMESTAMPTZ); INSERT INTO t VALUES ('2026-12-22 15:30Z');`,
			new:   `CREATE TABLE t (happened_at DATE);`,
			names: "happened_at",
		},
		{
			name:  "a bigint of seconds that becomes a timestamp",
			old:   `CREATE TABLE t (happened_at BIGINT); INSERT INTO t VALUES (1766417400);`,
			new:   `CREATE TABLE t (happened_at TIMESTAMP);`,
			names: "happened_at",
		},
		{
			name:  "a unique amount that is rounded into a duplicate",
			old:   `CREATE TABLE t (amount NUMERIC UNIQUE); INSERT INTO t VALUES (1.1), (1.2);`,
			new:   `CREATE TABLE t (amount INT);`,
			names: "amount",
		},
		{
			name:  "a table that becomes unlogged",
			old:   `CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`,
			new:   `CREATE UNLOGGED TABLE t (id INT);`,
			names: `"t"`,
		},
		{
			name:  "a dropped sequence",
			old:   `CREATE SEQUENCE numbers; SELECT nextval('numbers');`,
			new:   ``,
			names: "numbers",
		},
		{
			name:  "a dropped identity",
			old:   `CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY); INSERT INTO t DEFAULT VALUES;`,
			new:   `CREATE TABLE t (id INT NOT NULL);`,
			names: "t_id_seq",
		},
		{
			name:  "a sequence that becomes unlogged",
			old:   `CREATE SEQUENCE numbers;`,
			new:   `CREATE UNLOGGED SEQUENCE numbers;`,
			names: "numbers",
		},
		{
			name:  "a default from a new sequence",
			old:   `CREATE TABLE t (id INT NOT NULL); INSERT INTO t VALUES (1);`,
			new:   `CREATE TABLE t (id SERIAL);`,
			names: `"id"`,
		},
		{
			name:  "a table that becomes a view",
			old:   `CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`,
			new:   `CREATE VIEW t AS SELECT 1 AS id;`,
			names: `"t"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, old := server.database(t, tc.old)
			_, new := server.database(t, tc.new)
			diff, _, err := buildSchemaDiff(old, new, nil)
			require.NoError(t, err)
			var losses []string
			for _, loss := range dataLosses(diff) {
				losses = append(losses, loss.String())
			}
			assert.Contains(t, strings.Join(losses, "\n"), tc.names)
		})
	}
}

func TestDataLossesIsEmptyWhenEveryValueStays(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct{ name, old, new string }{
		{"a longer varchar", `CREATE TABLE t (a VARCHAR(4));`, `CREATE TABLE t (a VARCHAR(20));`},
		{"a varchar that becomes text", `CREATE TABLE t (a VARCHAR(4));`, `CREATE TABLE t (a TEXT);`},
		{"a wider integer", `CREATE TABLE t (a INT);`, `CREATE TABLE t (a BIGINT);`},
		{"a numeric with more digits on both sides", `CREATE TABLE t (a NUMERIC(10, 2));`, `CREATE TABLE t (a NUMERIC(14, 4));`},
		{"an added column and table", `CREATE TABLE t (a INT);`, `CREATE TABLE t (a INT, b INT); CREATE TABLE u (id SERIAL);`},
		{"a table that becomes logged", `CREATE UNLOGGED TABLE t (a INT);`, `CREATE TABLE t (a INT);`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, old := server.database(t, tc.old)
			_, new := server.database(t, tc.new)
			diff, _, err := buildSchemaDiff(old, new, nil)
			require.NoError(t, err)
			assert.Empty(t, dataLosses(diff))
		})
	}
}

// TestAColumnThatStartsToDrawFromASequenceDoesNotRepeatItsValues: the next row gets a value that no row has.
func TestAColumnThatStartsToDrawFromASequenceDoesNotRepeatItsValues(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct{ name, old, new, next, expect string }{
		{
			"an identity", `CREATE TABLE t (id INT PRIMARY KEY); INSERT INTO t VALUES (1), (41);`,
			`CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY PRIMARY KEY);`, "SELECT nextval('t_id_seq')", "42",
		},
		{
			"a descending identity", `CREATE TABLE t (id INT NOT NULL); INSERT INTO t VALUES (-1), (-41);`,
			`CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY (INCREMENT -1));`, "SELECT nextval('t_id_seq')", "-42",
		},
		{
			"an identity of a table without rows", `CREATE TABLE t (id INT NOT NULL);`,
			`CREATE TABLE t (id INT GENERATED ALWAYS AS IDENTITY (START 7));`, "SELECT nextval('t_id_seq')", "7",
		},
		{
			"a text column with a new sequence", `CREATE TABLE t (id TEXT); INSERT INTO t VALUES ('9'), ('10');`,
			`CREATE SEQUENCE numbers; CREATE TABLE t (id TEXT DEFAULT nextval('numbers'));`, "SELECT nextval('numbers')", "11",
		},
		{
			"a sequence that is ahead of the rows", `CREATE SEQUENCE numbers; SELECT setval('numbers', 50); CREATE TABLE t (id INT); INSERT INTO t VALUES (3);`,
			`CREATE SEQUENCE numbers; CREATE TABLE t (id INT DEFAULT nextval('numbers'));`, "SELECT nextval('numbers')", "51",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool, _ := server.database(t, tc.old)
			plan, err := Generate(context.Background(), DBSchemaSource(pool), DDLSchemaSource([]string{tc.new}), WithTempDbFactory(server.factory))
			require.NoError(t, err)
			apply(t, pool, plan.Statements)
			assert.Equal(t, tc.expect, queryText(t, pool, tc.next))
		})
	}
}

// TestRenamedObjectsKeepTheRows renames on rows, applies the plan from the renamed schema to the target, and
// requires that nothing is left to plan.
func TestRenamedObjectsKeepTheRows(t *testing.T) {
	server := newRowsServer(t)
	for _, tc := range []struct {
		name, old, new string
		rename         func(*renamedObjects)
		query, expect  string
	}{
		{
			name: "a column with everything that uses it",
			old: `
				CREATE TABLE t (id INT PRIMARY KEY, a NUMERIC NOT NULL DEFAULT 0 CONSTRAINT positive CHECK (a >= 0), UNIQUE (a));
				CREATE VIEW v AS SELECT a AS amount FROM t;
				CREATE FUNCTION total() RETURNS NUMERIC LANGUAGE sql BEGIN ATOMIC SELECT sum(a) FROM t; END;
				INSERT INTO t VALUES (1, 100);`,
			new: `
				CREATE TABLE t (id INT PRIMARY KEY, b NUMERIC NOT NULL DEFAULT 0 CONSTRAINT positive CHECK (b >= 0), UNIQUE (b));
				CREATE VIEW v AS SELECT b AS amount FROM t;
				CREATE FUNCTION total() RETURNS NUMERIC LANGUAGE sql BEGIN ATOMIC SELECT sum(b) FROM t; END;`,
			rename: func(r *renamedObjects) { r.rename(r.relationNamed(publicName("t")).columnNamed("a"), "b") },
			query:  "SELECT b FROM t UNION ALL SELECT amount + 1 FROM v UNION ALL SELECT total() + 2",
			expect: "100,101,102",
		},
		{
			name:   "a table with its indexes and sequence",
			old:    `CREATE TABLE t (id SERIAL PRIMARY KEY); INSERT INTO t DEFAULT VALUES; CREATE TABLE r (t_id INT REFERENCES t); INSERT INTO r VALUES (1);`,
			new:    `CREATE TABLE u (id SERIAL PRIMARY KEY); CREATE TABLE r (t_id INT REFERENCES u);`,
			rename: func(r *renamedObjects) { r.rename(r.relationNamed(publicName("t")), "u") },
			query:  "SELECT id FROM u UNION ALL SELECT nextval('u_id_seq')",
			expect: "1,2",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			pool, old := server.database(t, tc.old)
			_, new := server.database(t, tc.new)
			options := &planOptions{tempDbFactory: server.factory, randReader: rand.Reader, logger: log.SimpleLogger(), ignoreChangesToColOrder: true}

			objects := newRenamedObjects(old, new)
			tc.rename(objects)
			objects.followOwners(old)
			renamed, err := objects.renamedSchema(ctx, old, options)
			require.NoError(t, err)
			statements, err := generateMigrationStatements(renamed, new, options)
			require.NoError(t, err)
			for _, stmt := range statements {
				assert.NotContains(t, stmt.DDL, "DROP TABLE")
				assert.NotContains(t, stmt.DDL, "DROP COLUMN")
			}
			apply(t, pool, objects.statements)
			apply(t, pool, statements)
			assert.Equal(t, tc.expect, queryText(t, pool, tc.query))

			migrated, err := schema.GetSchema(ctx, pool)
			require.NoError(t, err)
			left, err := generateMigrationStatements(migrated, new, options)
			require.NoError(t, err)
			assert.Empty(t, left)
		})
	}
}

func publicName(name string) schema.SchemaQualifiedName {
	return schema.SchemaQualifiedName{SchemaName: "public", EscapedName: schema.EscapeIdentifier(name)}
}
