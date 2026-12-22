package main

import (
	"bytes"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/postgres-migration-planner/pgmp/internal/pgengine"
)

// TestAPrintedPlanDoesNotRunOnASchemaItWasNotMadeFor: the plan was validated against one schema. When the
// database has another one by the time the printed plan runs, nothing of the plan is applied.
func TestAPrintedPlanDoesNotRunOnASchemaItWasNotMadeFor(t *testing.T) {
	engine, err := pgengine.StartEngine()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, engine.Close()) })
	db := tempDbWithSchema(t, engine, []string{`CREATE TABLE t (id INT)`})

	cmd := buildRootCmd()
	cmd.SetArgs([]string{"plan", "--from-dsn", db.GetDSN(), "--to-dir", tempSchemaDir(t, []string{`CREATE TABLE t (id INT, note TEXT)`})})
	printed := &bytes.Buffer{}
	cmd.SetOut(printed)
	require.NoError(t, cmd.Execute())
	require.Contains(t, printed.String(), "ADD COLUMN")

	pool, err := sql.Open("pgx", db.GetDSN())
	require.NoError(t, err)
	defer pool.Close()
	_, err = pool.Exec(`ALTER TABLE t ADD COLUMN amount NUMERIC`)
	require.NoError(t, err)

	_, err = pool.Exec(printed.String())
	assert.Error(t, err, "the plan ran on a schema it was not made for")
}
