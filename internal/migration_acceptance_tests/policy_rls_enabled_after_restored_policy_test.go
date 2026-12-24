package migration_acceptance_tests

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A policy that calls a function the plan drops and creates again is dropped before the function
// and created after it. When the same plan enables RLS on the table, RLS is enabled only after the
// policy exists again, so no query is refused in between.
func TestRLSIsEnabledAfterAPolicyRestoredAroundAFunction(t *testing.T) {
	plan := generatePlanFromDB(t, `
        CREATE TABLE t(id INT PRIMARY KEY);
        CREATE FUNCTION visible_ids() RETURNS SETOF INT LANGUAGE SQL STABLE AS 'SELECT 1';
        CREATE POLICY t_read ON t AS PERMISSIVE FOR SELECT TO PUBLIC USING (id IN (SELECT visible_ids()));
	`, `
        CREATE TABLE t(id INT PRIMARY KEY);
        CREATE FUNCTION visible_ids() RETURNS SETOF BIGINT LANGUAGE SQL STABLE AS 'SELECT 1::bigint';
        CREATE POLICY t_read ON t AS PERMISSIVE FOR SELECT TO PUBLIC USING (id IN (SELECT visible_ids()));
        ALTER TABLE t ENABLE ROW LEVEL SECURITY;
	`)

	create := statementIndex(plan, `CREATE POLICY "t_read"`)
	enable := statementIndex(plan, `ALTER TABLE "public"."t" ENABLE ROW LEVEL SECURITY`)
	require.NotEqual(t, -1, create, prettySprintPlan(plan))
	require.NotEqual(t, -1, enable, prettySprintPlan(plan))
	require.Less(t, create, enable, "RLS is enabled before the policy that admits readers exists:\n%s", prettySprintPlan(plan))
}
