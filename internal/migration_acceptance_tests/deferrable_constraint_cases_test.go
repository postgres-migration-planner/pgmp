package migration_acceptance_tests

import (
	"fmt"
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var deferrableConstraintAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "Keep deferrable constraints",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(
                id INT PRIMARY KEY DEFERRABLE INITIALLY DEFERRED,
                place INT UNIQUE DEFERRABLE
            );
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(
                id INT PRIMARY KEY DEFERRABLE INITIALLY DEFERRED,
                place INT UNIQUE DEFERRABLE
            );
		`},
		expectEmptyPlan: true,
	},
	{
		name: "Attach a deferrable unique constraint to an index that exists",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, place INT);
            CREATE UNIQUE INDEX foobar_place ON foobar (place);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, place INT);
            CREATE UNIQUE INDEX foobar_place ON foobar (place);
            ALTER TABLE foobar ADD CONSTRAINT foobar_place UNIQUE USING INDEX foobar_place DEFERRABLE INITIALLY DEFERRED;
		`},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"foobar_place\" UNIQUE USING INDEX \"foobar_place\" DEFERRABLE INITIALLY DEFERRED",
		},
	},
	{
		name: "Create a table with a deferrable constraint on a column whose name has the words of one",
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, " DEFERRABLE" INT, UNIQUE (" DEFERRABLE"), UNIQUE (id, " DEFERRABLE") DEFERRABLE);
		`},
	},
	{
		name: "Replace a unique constraint whose deferral changes online",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, place INT CONSTRAINT foobar_place UNIQUE);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT, place INT CONSTRAINT foobar_place UNIQUE DEFERRABLE);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeIndexBuild,
		},
		expectedPlanDDL: []string{
			"ALTER INDEX \"public\".\"foobar_place\" RENAME TO \"pgmp_tmpidx_foobar_place_EBESExQVRheYGRobHB0eHw\"",
			"CREATE UNIQUE INDEX CONCURRENTLY foobar_place ON public.foobar USING btree (place)",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"foobar_place\" UNIQUE USING INDEX \"foobar_place\" DEFERRABLE",
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"pgmp_tmpidx_foobar_place_EBESExQVRheYGRobHB0eHw\"",
		},
	},
	{
		name: "Name the time without uniqueness when the deferral of a primary key changes",
		oldSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE foobar(id INT PRIMARY KEY DEFERRABLE);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeIndexDropped,
			diff.MigrationHazardTypeCorrectness,
			diff.MigrationHazardTypeIndexBuild,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar\" DROP CONSTRAINT \"foobar_pkey\"",
			"CREATE UNIQUE INDEX CONCURRENTLY foobar_pkey ON public.foobar USING btree (id)",
			"ALTER TABLE \"public\".\"foobar\" ADD CONSTRAINT \"foobar_pkey\" PRIMARY KEY USING INDEX \"foobar_pkey\" DEFERRABLE",
		},
	},
}

func TestDeferrableConstraintTestCases(t *testing.T) {
	runTestCases(t, deferrableConstraintAcceptanceTestCases)
}

// Each deferral of a constraint is reached from every other one, on a table with rows and with a new
// table, and afterwards two rows can swap their values in one transaction exactly when the constraint waits.
func TestDeferralOnRows(t *testing.T) {
	const (
		notDeferrable = "NOT DEFERRABLE"
		deferrable    = "DEFERRABLE"
		deferred      = "DEFERRABLE INITIALLY DEFERRED"
	)
	const rows = "INSERT INTO foobar VALUES ('a', 1), ('b', 2);"
	for _, kind := range []string{"PRIMARY KEY", "UNIQUE"} {
		withDeferral := func(deferral string) string {
			return fmt.Sprintf("CREATE TABLE foobar(label TEXT, id INT NOT NULL, CONSTRAINT foobar_id %s (id) %s);", kind, deferral)
		}
		for name, tc := range map[string]struct {
			old        []string
			target     string
			rowsAfter  string
			isDeferred bool
			canWait    bool
		}{
			"new table, deferrable":     {target: withDeferral(deferrable), rowsAfter: rows, canWait: true},
			"new table, deferred":       {target: withDeferral(deferred), rowsAfter: rows, canWait: true, isDeferred: true},
			"new constraint, deferred":  {old: []string{"CREATE TABLE foobar(label TEXT, id INT NOT NULL);", rows}, target: withDeferral(deferred), canWait: true, isDeferred: true},
			"plain to deferrable":       {old: []string{withDeferral(notDeferrable), rows}, target: withDeferral(deferrable), canWait: true},
			"plain to deferred":         {old: []string{withDeferral(notDeferrable), rows}, target: withDeferral(deferred), canWait: true, isDeferred: true},
			"deferrable to deferred":    {old: []string{withDeferral(deferrable), rows}, target: withDeferral(deferred), canWait: true, isDeferred: true},
			"deferrable to plain":       {old: []string{withDeferral(deferrable), rows}, target: withDeferral(notDeferrable)},
			"deferred to deferrable":    {old: []string{withDeferral(deferred), rows}, target: withDeferral(deferrable), canWait: true},
			"deferred to plain":         {old: []string{withDeferral(deferred), rows}, target: withDeferral(notDeferrable)},
			"new constraint, not asked": {old: []string{"CREATE TABLE foobar(label TEXT, id INT NOT NULL);", rows}, target: withDeferral(notDeferrable)},
		} {
			t.Run(kind+" "+name, func(t *testing.T) {
				t.Parallel()
				pool := migrateRows(t, tc.old, []string{tc.target})
				pool.SetMaxOpenConns(1)
				_, err := pool.Exec(tc.rowsAfter)
				require.NoError(t, err)

				swap := "UPDATE foobar SET id = 2 WHERE label = 'a'; UPDATE foobar SET id = 1 WHERE label = 'b';"
				swapAgain := "UPDATE foobar SET id = CASE id WHEN 11 THEN 12 ELSE 11 END WHERE label = 'a'; " +
					"UPDATE foobar SET id = CASE id WHEN 11 THEN 12 ELSE 11 END WHERE label = 'b';"
				_, err = pool.Exec("BEGIN; " + swap + " COMMIT;")
				assertSwap(t, tc.isDeferred, err)
				_, err = pool.Exec("ROLLBACK")
				require.NoError(t, err)
				_, err = pool.Exec("UPDATE foobar SET id = id + 10")
				require.NoError(t, err)
				_, err = pool.Exec("BEGIN; SET CONSTRAINTS ALL DEFERRED; " + swapAgain + " COMMIT;")
				assertSwap(t, tc.canWait, err)
			})
		}
	}
}

func assertSwap(t *testing.T, succeeds bool, err error) {
	t.Helper()
	if succeeds {
		assert.NoError(t, err)
	} else {
		assert.ErrorContains(t, err, "duplicate key value")
	}
}
