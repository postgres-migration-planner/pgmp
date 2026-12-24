package migration_acceptance_tests

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

// A policy the plan re-creates must not be absent from its table longer than the re-creation
// needs: its CREATE POLICY follows its DROP POLICY with no unrelated statement in between.
func TestRecreatedPolicyIsCreatedRightAfterItsDrop(t *testing.T) {
	for _, tc := range []struct {
		name         string
		oldSchemaDDL string
		newSchemaDDL string
	}{
		{
			name: "re-created restrictive policy calling a new function over a new indexed table",
			oldSchemaDDL: `
                CREATE TABLE t(id INT PRIMARY KEY, owner_id INT);
                ALTER TABLE t ENABLE ROW LEVEL SECURITY;
                CREATE POLICY t_read ON t AS PERMISSIVE FOR SELECT TO PUBLIC USING (true);
                CREATE POLICY t_owner_only ON t AS RESTRICTIVE FOR SELECT TO PUBLIC USING (owner_id = 1);
			`,
			newSchemaDDL: `
                CREATE TABLE t(id INT PRIMARY KEY, owner_id INT);
                ALTER TABLE t ENABLE ROW LEVEL SECURITY;
                CREATE POLICY t_read ON t AS PERMISSIVE FOR SELECT TO PUBLIC USING (true);
                CREATE TABLE v(id INT PRIMARY KEY, owner_id INT, b INT);
                CREATE INDEX v_owner_idx ON v(owner_id);
                CREATE INDEX v_b_idx ON v(b);
                CREATE FUNCTION allowed_owner_ids() RETURNS SETOF INT LANGUAGE SQL STABLE
                BEGIN ATOMIC
                    SELECT owner_id FROM v;
                END;
                CREATE POLICY t_owner_only ON t AS RESTRICTIVE FOR ALL TO PUBLIC
                    USING (owner_id IN (SELECT allowed_owner_ids()));
			`,
		},
		{
			name: "policy that only stops reading a dropped column",
			oldSchemaDDL: `
                CREATE TABLE t(id INT PRIMARY KEY, owner_id INT, legacy_flag BOOLEAN);
                ALTER TABLE t ENABLE ROW LEVEL SECURITY;
                CREATE POLICY t_read ON t AS PERMISSIVE FOR SELECT TO PUBLIC USING (true);
                CREATE POLICY t_owner_only ON t AS RESTRICTIVE FOR SELECT TO PUBLIC USING (owner_id = 1 AND legacy_flag);
			`,
			newSchemaDDL: `
                CREATE TABLE t(id INT PRIMARY KEY, owner_id INT);
                ALTER TABLE t ENABLE ROW LEVEL SECURITY;
                CREATE POLICY t_read ON t AS PERMISSIVE FOR SELECT TO PUBLIC USING (true);
                CREATE POLICY t_owner_only ON t AS RESTRICTIVE FOR SELECT TO PUBLIC USING (owner_id = 1);
			`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := generatePlanFromDB(t, tc.oldSchemaDDL, tc.newSchemaDDL)

			drop := statementIndex(plan, `DROP POLICY "t_owner_only"`)
			create := statementIndex(plan, `CREATE POLICY "t_owner_only"`)
			if drop == -1 {
				// Altered in place: never absent.
				return
			}
			require.NotEqual(t, -1, create, prettySprintPlan(plan))
			require.Equal(t, drop+1, create, "the restrictive policy is absent across unrelated statements:\n%s", prettySprintPlan(plan))
		})
	}
}

// generatePlanFromDB plans from a database holding oldSchemaDDL to newSchemaDDL, with validation.
func generatePlanFromDB(t *testing.T, oldSchemaDDL, newSchemaDDL string) diff.Plan {
	oldDb, err := pgEngine.CreateDatabaseWithName(fmt.Sprintf("pgtemp_%s", uuid.NewString()))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, oldDb.DropDB()) })
	require.NoError(t, applyDDL(oldDb, []string{oldSchemaDDL}))

	conn, err := sql.Open("pgx", oldDb.GetDSN())
	require.NoError(t, err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)

	tempDbFactory, err := tempdb.NewOnInstanceFactory(context.Background(), func(ctx context.Context, dbName string) (*sql.DB, error) {
		return sql.Open("pgx", pgEngine.GetPostgresDatabaseConnOpts().With("dbname", dbName).ToDSN())
	})
	require.NoError(t, err)
	defer func() { require.NoError(t, tempDbFactory.Close()) }()

	plan, err := diff.Generate(context.Background(), diff.DBSchemaSource(conn), diff.DDLSchemaSource([]string{newSchemaDDL}), diff.WithTempDbFactory(tempDbFactory))
	require.NoError(t, err)
	return plan
}

// statementIndex returns the index of the first statement of plan whose DDL starts with prefix, or -1.
func statementIndex(plan diff.Plan, prefix string) int {
	for i, stmt := range plan.Statements {
		if strings.HasPrefix(stmt.DDL, prefix) {
			return i
		}
	}
	return -1
}
