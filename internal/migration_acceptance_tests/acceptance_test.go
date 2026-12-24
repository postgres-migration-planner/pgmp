package migration_acceptance_tests

import (
	"context"
	"database/sql"
	"fmt"
	stdlog "log"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v4/stdlib"
	"github.com/kr/pretty"
	"github.com/postgres-migration-planner/pgmp/internal/pgdump"
	"github.com/postgres-migration-planner/pgmp/internal/pgengine"
	"github.com/postgres-migration-planner/pgmp/internal/stopstest"
	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/postgres-migration-planner/pgmp/pkg/log"
	"github.com/postgres-migration-planner/pgmp/pkg/sqldb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

var (
	errValidatingPlan = fmt.Errorf("validating migration plan")
)

type (
	planFactory func(ctx context.Context, connPool sqldb.Queryable, tempDbFactory tempdb.Factory, newSchemaDDL []string, opts ...diff.PlanOpt) (diff.Plan, error)

	acceptanceTestCase struct {
		name string

		// planOpts is a list of options that should be passed to the plan generator
		planOpts []diff.PlanOpt

		// roles is a list of roles that should be created before the DDL is applied
		roles        []string
		oldSchemaDDL []string
		newSchemaDDL []string

		// keptOptions are the options that a person keeps, one for each stop in the order of the plan. The assertions
		// about the plan are about the plan with these in place of the stops.
		keptOptions []string

		// planFactory is used to generate the actual plan. This is useful for testing different plan generation paths
		// outside of the normal path. If not specified, a plan will be generated using a default.
		planFactory planFactory

		// expectedHazardTypes should contain all the unique migration hazard types that are expected to be within the
		// generated plan
		expectedHazardTypes []diff.MigrationHazardType
		// oldSchemaDDLBeforePG15 and newSchemaDDLBeforePG15, when non-nil, replace oldSchemaDDL and newSchemaDDL
		// on servers before PostgreSQL 15, when a fixture uses an option those versions do not have.
		oldSchemaDDLBeforePG15    []string
		newSchemaDDLBeforePG15    []string
		expectedPlanErrorIs       error
		expectedPlanErrorContains string
		// expectedPlanDDL is used to assert the exact DDL (of the statements) that  generated. This is useful when asserting
		// exactly how a migration is performed
		expectedPlanDDL []string
		// expectEmptyPlan asserts the plan is expectEmptyPlan
		expectEmptyPlan bool
		// expectedDBSchemaDDL should be the DDL required to reconstruct the expected output state of the database
		//
		// The expectedDBSchemaDDL might differ from the newSchemaDDL due to options passed to the migrator. For example,
		// the data packing option will cause the column ordering for new tables in the expectedDBSchemaDDL to differ from
		// the column ordering of those tables defined in newSchemaDDL
		//
		// If no expectedDBSchemaDDL is specified, the newSchemaDDL will be used
		expectedDBSchemaDDL []string
	}
)

var pgEngine *pgengine.Engine

func TestMain(m *testing.M) {
	engine, err := pgengine.StartEngine()
	if err != nil {
		stdlog.Fatalf("Failed to start engine: %v", err)
	}
	pgEngine = engine
	exitCode := m.Run()
	if err := pgEngine.Close(); err != nil {
		stdlog.Fatalf("Failed to close engine: %v", err)
	}
	os.Exit(exitCode)
}

// Simulates migrating a database and uses pgdump to compare the actual state to the expected state
func runTestCases(t *testing.T, acceptanceTestCases []acceptanceTestCase) {
	t.Parallel()
	for _, _tc := range acceptanceTestCases {
		// Copy the test case since we are using t.Parallel (effectively spinning out a go routine).
		tc := _tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runTest(t, tc)
		})
	}
}

func runTest(t *testing.T, tc acceptanceTestCase) {
	deterministicRandReader := &deterministicRandReader{}
	// We moved a call to the random  when we made tests run in parallel. This caused assertions on exact statements to fail.
	// To keep the assertions passing, we will generate a UUID and throw it out. In the future, we should just create
	// a more advanced system for asserting random statements that captures variables and allows them to be referenced
	// in future assertions.
	_, err := uuid.NewRandomFromReader(deterministicRandReader)
	require.NoError(t, err)
	tc.planOpts = append([]diff.PlanOpt{diff.WithLogger(log.SimpleLogger()), diff.WithRandReader(deterministicRandReader)}, tc.planOpts...)
	if tc.planFactory == nil {
		tc.planFactory = func(ctx context.Context, connPool sqldb.Queryable, tempDbFactory tempdb.Factory, newSchemaDDL []string, opts ...diff.PlanOpt) (diff.Plan, error) {

			connSource := diff.DBSchemaSource(connPool)

			return diff.Generate(ctx, connSource, diff.DDLSchemaSource(newSchemaDDL),
				append(tc.planOpts,
					diff.WithTempDbFactory(tempDbFactory),
				)...)
		}
	}

	engine := pgEngine
	if len(tc.roles) > 0 {
		// If the test needs roles (server-wide), provide isolation by spinning out a dedicated pgengine.
		dedicatedEngine, err := pgengine.StartEngine()
		require.NoError(t, err)
		defer dedicatedEngine.Close()
		engine = dedicatedEngine
	}

	// Create roles since they are global
	rootDb, err := sql.Open("pgx", engine.GetPostgresDatabaseDSN())
	require.NoError(t, err)
	defer rootDb.Close()
	var serverVersionNum int
	require.NoError(t, rootDb.QueryRow("SELECT current_setting('server_version_num')::int").Scan(&serverVersionNum))
	if serverVersionNum < 150000 {
		if tc.oldSchemaDDLBeforePG15 != nil {
			tc.oldSchemaDDL = tc.oldSchemaDDLBeforePG15
		}
		if tc.newSchemaDDLBeforePG15 != nil {
			tc.newSchemaDDL = tc.newSchemaDDLBeforePG15
		}
	}
	if tc.expectedDBSchemaDDL == nil {
		tc.expectedDBSchemaDDL = tc.newSchemaDDL
	}
	for _, r := range tc.roles {
		_, err := rootDb.Exec(fmt.Sprintf("CREATE ROLE %s", r))
		require.NoError(t, err)
	}

	// Apply old schema DDL to old DB
	require.NoError(t, err)
	oldDb, err := engine.CreateDatabaseWithName(fmt.Sprintf("pgtemp_%s", uuid.NewString()))
	require.NoError(t, err)
	defer oldDb.DropDB()
	// Apply the old schema
	require.NoError(t, applyDDL(oldDb, tc.oldSchemaDDL))

	// Migrate the old DB
	oldDBConnPool, err := sql.Open("pgx", oldDb.GetDSN())
	require.NoError(t, err)
	defer oldDBConnPool.Close()
	oldDBConnPool.SetMaxOpenConns(1)

	tempDbFactory, err := tempdb.NewOnInstanceFactory(context.Background(), func(ctx context.Context, dbName string) (*sql.DB, error) {
		return sql.Open("pgx", engine.GetPostgresDatabaseConnOpts().With("dbname", dbName).ToDSN())
	}, tempdb.WithRandReader(deterministicRandReader))
	require.NoError(t, err)
	defer func(tempDbFactory tempdb.Factory) {
		// It's important that this closes properly (the temp database is dropped),
		// so assert it has no error for acceptance tests
		require.NoError(t, tempDbFactory.Close())
	}(tempDbFactory)

	plan, err := tc.planFactory(context.Background(), oldDBConnPool, tempDbFactory, tc.newSchemaDDL, tc.planOpts...)
	if tc.expectedPlanErrorIs != nil || len(tc.expectedPlanErrorContains) > 0 {
		if tc.expectedPlanErrorIs != nil {
			assert.ErrorIs(t, err, tc.expectedPlanErrorIs)
		}
		if len(tc.expectedPlanErrorContains) > 0 {
			assert.ErrorContains(t, err, tc.expectedPlanErrorContains)
		}
		return
	}
	// Partitioned tables are not supported by the tool (see the README). The inherited
	// partition cases document the shapes the tool must refuse, so they assert the explicit
	// "not supported" error instead of a plan.
	if declaresPartitionedTables(tc.oldSchemaDDL) || declaresPartitionedTables(tc.newSchemaDDL) {
		require.ErrorIs(t, err, diff.ErrNotImplemented, prettySprintPlan(plan))
		require.ErrorContains(t, err, "partitioned tables are not supported", prettySprintPlan(plan))
		return
	}
	require.NoError(t, err)
	plan = keepOptions(t, plan, tc.keptOptions)

	assertValidPlan(t, plan)
	if tc.expectEmptyPlan {
		// It shouldn't be necessary, but we'll run all checks below this point just in case rather than exiting early
		assert.Empty(t, plan.Statements)
	}
	assert.ElementsMatch(t, tc.expectedHazardTypes, getUniqueHazardTypesFromStatements(plan.Statements), prettySprintPlan(plan))

	// Apply the plan
	require.NoError(t, applyPlan(oldDb, plan), prettySprintPlan(plan))

	// Make sure the pgdump after running the migration is the same as the
	// pgdump from a database where we directly run the newSchemaDDL
	oldDbDump, err := pgdump.GetDump(oldDb, pgdump.WithSchemaOnly(), pgdump.WithRestrictKey(pgdump.FixedRestrictKey))
	require.NoError(t, err)

	newDbDump := directlyRunDDLAndGetDump(t, engine, tc.expectedDBSchemaDDL)
	assert.Equal(t, newDbDump, oldDbDump, prettySprintPlan(plan))

	if tc.expectedPlanDDL != nil {
		var generatedDDL []string
		for _, stmt := range plan.Statements {
			generatedDDL = append(generatedDDL, stmt.DDL)
		}
		// PostgreSQL 14 and 15 qualify a view's column references with the relation ("SELECT foo.id")
		// where 16 and later omit the qualifier when it is unambiguous. The generated text is the
		// server's deparse either way, so compare both sides in the same dialect.
		for i := range tc.expectedPlanDDL {
			tc.expectedPlanDDL[i] = canonicalizeViewDeparseQualifiers(tc.expectedPlanDDL[i])
		}
		for i := range generatedDDL {
			generatedDDL[i] = canonicalizeViewDeparseQualifiers(generatedDDL[i])
		}
		// In the future, we might want to allow users to assert expectations for vanilla options and data packing
		//
		// We can also make the system more advanced by using tokens in place of the "randomly" generated UUIDs, such
		// the test case doesn't need to be updated if the UUID generation changes. If we built this functionality, we
		// should also integrate it with the schema_migration_plan_test.go tests.
		assert.Equal(t, tc.expectedPlanDDL, generatedDDL, "data packing can change the the generated UUID and DDL")
	}

	// Make sure no diff is found if we try to regenerate a plan
	plan, err = tc.planFactory(context.Background(), oldDBConnPool, tempDbFactory, tc.newSchemaDDL, tc.planOpts...)
	require.NoError(t, err)
	assert.Empty(t, plan.Statements, prettySprintPlan(plan))
}

// migrateRows plans the change from a database that the statements of old built and filled to the
// target schema and applies the plan to those rows. Validation runs a plan on empty tables, so only
// rows show a statement that the values of a table refuse. It returns the migrated database.
func migrateRows(t *testing.T, old, target []string, keptOptions ...string) *sql.DB {
	ctx := context.Background()
	db, err := pgEngine.CreateDatabase()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.DropDB()) })
	pool, err := sql.Open("pgx", db.GetDSN())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	require.NoError(t, applyDDL(db, old))

	tempDbFactory, err := tempdb.NewOnInstanceFactory(ctx, func(ctx context.Context, dbName string) (*sql.DB, error) {
		return sql.Open("pgx", pgEngine.GetPostgresDatabaseConnOpts().With("dbname", dbName).ToDSN())
	})
	require.NoError(t, err)
	defer tempDbFactory.Close()
	generate := func() diff.Plan {
		plan, err := diff.Generate(ctx, diff.DBSchemaSource(pool), diff.DDLSchemaSource(target),
			diff.WithTempDbFactory(tempDbFactory), diff.WithLogger(log.SimpleLogger()), diff.WithRandReader(&deterministicRandReader{}))
		require.NoError(t, err)
		return plan
	}
	plan := keepOptions(t, generate(), keptOptions)
	require.NoError(t, applyPlan(db, plan), prettySprintPlan(plan))
	assert.Empty(t, generate().Statements)
	return pool
}

func keepOptions(t *testing.T, plan diff.Plan, keptOptions []string) diff.Plan {
	t.Helper()
	statements, err := stopstest.Keep(plan.Statements, keptOptions)
	require.NoError(t, err)
	plan.Statements = statements
	return plan
}

func assertValidPlan(t *testing.T, plan diff.Plan) {
	for _, stmt := range plan.Statements {
		assert.Greater(t, stmt.Timeout.Nanoseconds(), int64(0), "timeout should be greater than 0. stmt=%+v", stmt)
		assert.Greater(t, stmt.LockTimeout.Nanoseconds(), int64(0), "lock timeout should be greater than 0. stmt=%+v", stmt)
	}
}

var (
	viewStatementPrefix    = regexp.MustCompile(`^CREATE (OR REPLACE )?(MATERIALIZED )?VIEW `)
	relationQualifierRegex = regexp.MustCompile(`(^|[^A-Za-z0-9_."])([A-Za-z_][A-Za-z0-9_]*)\.`)
)

// canonicalizeViewDeparseQualifiers removes the relation qualifier PostgreSQL 14 and 15 print in a
// view definition when PostgreSQL 16 and later leave it out. It is applied to both the expected and
// the generated DDL, so the assertion keeps comparing the whole statement; only the deparse
// dialect, which depends on the server version, is dropped.
func canonicalizeViewDeparseQualifiers(ddl string) string {
	if !viewStatementPrefix.MatchString(ddl) {
		return ddl
	}
	return relationQualifierRegex.ReplaceAllString(ddl, "$1")
}

// declaresPartitionedTables reports whether the DDL declares a partitioned table, one of its
// partitions, or attaches a partition. The tool refuses such schemas; see the README.
func declaresPartitionedTables(ddl []string) bool {
	for _, stmt := range ddl {
		upper := strings.ToUpper(stmt)
		if strings.Contains(upper, "PARTITION BY") ||
			strings.Contains(upper, "PARTITION OF") ||
			strings.Contains(upper, "ATTACH PARTITION") {
			return true
		}
	}
	return false
}

func directlyRunDDLAndGetDump(t *testing.T, engine *pgengine.Engine, ddl []string) string {
	newDb, err := engine.CreateDatabase()
	require.NoError(t, err)
	defer newDb.DropDB()
	require.NoError(t, applyDDL(newDb, ddl))

	newDbDump, err := pgdump.GetDump(newDb, pgdump.WithSchemaOnly(), pgdump.WithRestrictKey(pgdump.FixedRestrictKey))
	require.NoError(t, err)
	return newDbDump
}

func applyDDL(db *pgengine.DB, ddl []string) error {
	conn, err := sql.Open("pgx", db.GetDSN())
	if err != nil {
		return err
	}
	defer conn.Close()

	for _, stmt := range ddl {
		_, err := conn.Exec(stmt)
		if err != nil {
			return fmt.Errorf("DDL:\n: %w"+stmt, err)
		}
	}
	return nil
}

func applyPlan(db *pgengine.DB, plan diff.Plan) error {
	// The plan runs on a session with the default settings, the way a migration does: whatever the
	// plan needs from the session (the body check off while it creates its routines) it sets itself.
	var ddl []string
	for _, stmt := range plan.Statements {
		ddl = append(ddl, stmt.ToSQL())
	}
	return applyDDL(db, ddl)
}

func getUniqueHazardTypesFromStatements(statements []diff.Statement) []diff.MigrationHazardType {
	var seenHazardTypes = make(map[diff.MigrationHazardType]bool)
	var hazardTypes []diff.MigrationHazardType
	for _, stmt := range statements {
		for _, hazard := range stmt.Hazards {
			if _, hasHazard := seenHazardTypes[hazard.Type]; !hasHazard {
				seenHazardTypes[hazard.Type] = true
				hazardTypes = append(hazardTypes, hazard.Type)
			}
		}
	}
	return hazardTypes
}

func prettySprintPlan(plan diff.Plan) string {
	return fmt.Sprintf("%# v", pretty.Formatter(plan.Statements))
}

type deterministicRandReader struct {
	counter int8
}

func (r *deterministicRandReader) Read(p []byte) (int, error) {
	for i := 0; i < len(p); i++ {
		p[i] = byte(r.counter)
		r.counter++
	}
	return len(p), nil
}
