package main

import (
	"bytes"
	"context"
	"database/sql"
	"time"

	"github.com/postgres-migration-planner/pgmp/internal/pgdump"
	"github.com/postgres-migration-planner/pgmp/internal/pgengine"
)

func (suite *cmdTestSuite) TestApplyCmd() {
	// Non-comprehensive set of tests for the plan command. Not totally comprehensive to avoid needing to avoid
	// hindering developer velocity when updating the command.
	type testCase struct {
		name string
		// fromDbArg is an optional argument to override the default "--from-dsn" arg.
		fromDbArg func(db *pgengine.DB) []string
		args      []string
		// dynamicArgs is function that can be used to build args that are dynamic, i.e.,
		// saving schemas to a randomly generated temporary directory.
		dynamicArgs []dArgGenerator

		outputContains []string
		// expectedSchema is the schema that is expected to be in the database after the migration.
		// If nil, the expected schema will be the fromDDL.
		expectedSchemaDDL []string
		// expectErrContains is a list of substrings that are expected to be contained in the error returned by
		// cmd.RunE. This is DISTINCT from stdErr.
		expectErrContains []string
	}
	for _, tc := range []testCase{
		{
			name:        "to dir",
			dynamicArgs: []dArgGenerator{tempSchemaDirDArg("to-dir", []string{"CREATE TABLE foobar();"})},

			expectedSchemaDDL: []string{"CREATE TABLE foobar();"},
		},
		{
			name:        "to dsn",
			dynamicArgs: []dArgGenerator{tempDsnDArg(suite.pgEngine, "to-dsn", []string{"CREATE TABLE foobar();"})},

			expectedSchemaDDL: []string{"CREATE TABLE foobar();"},
		},
		{
			name: "from empty dsn",
			fromDbArg: func(db *pgengine.DB) []string {
				tempSetPqEnvVarsForDb(suite.T(), db)
				return []string{"--from-empty-dsn"}
			},
			dynamicArgs: []dArgGenerator{tempSchemaDirDArg("to-dir", []string{"CREATE TABLE foobar();"})},

			expectedSchemaDDL: []string{"CREATE TABLE foobar();"},
		},
		{
			name:              "no to schema provided",
			expectErrContains: []string{"must be set"},
		},
		{
			name:              "two to schemas provided",
			args:              []string{"--to-dir", "some-other-dir", "--to-dsn", "some-dsn"},
			expectErrContains: []string{"only one of"},
		},
	} {
		suite.Run(tc.name, func() {
			fromDb := tempDbWithSchema(suite.T(), suite.pgEngine, nil)
			if tc.fromDbArg == nil {
				tc.fromDbArg = func(db *pgengine.DB) []string {
					return []string{"--from-dsn", db.GetDSN()}
				}
			}
			args := append([]string{
				"apply",
				"--skip-confirm-prompt",
			}, tc.fromDbArg(fromDb)...)
			args = append(args, tc.args...)
			suite.runCmdWithAssertions(runCmdWithAssertionsParams{
				args:              args,
				dynamicArgs:       tc.dynamicArgs,
				outputContains:    tc.outputContains,
				expectErrContains: tc.expectErrContains,
			})
			// The migration should have been successful. Assert it was.
			expectedDb := tempDbWithSchema(suite.T(), suite.pgEngine, tc.expectedSchemaDDL)
			expectedDbDump, err := pgdump.GetDump(expectedDb, pgdump.WithSchemaOnly(), pgdump.WithRestrictKey(pgdump.FixedRestrictKey))
			suite.Require().NoError(err)
			fromDbDump, err := pgdump.GetDump(fromDb, pgdump.WithSchemaOnly(), pgdump.WithRestrictKey(pgdump.FixedRestrictKey))
			suite.Require().NoError(err)

			suite.Equal(expectedDbDump, fromDbDump)
		})
	}
}

// A statement that cannot get its lock has to fail by its lock timeout, which is far shorter than its
// statement timeout here. Another session holds a lock that conflicts with the statement, so the
// statement waits until one of the two timeouts ends it.
func (suite *cmdTestSuite) TestApplyCmdWaitsForALockOnlyAsLongAsItsLockTimeout() {
	fromDb := tempDbWithSchema(suite.T(), suite.pgEngine, []string{"CREATE TABLE foobar();"})

	holderPool, err := sql.Open("pgx", fromDb.GetDSN())
	suite.Require().NoError(err)
	suite.T().Cleanup(func() { suite.NoError(holderPool.Close()) })
	holderConn, err := holderPool.Conn(context.Background())
	suite.Require().NoError(err)
	suite.T().Cleanup(func() { suite.NoError(holderConn.Close()) })
	holderTx, err := holderConn.BeginTx(context.Background(), nil)
	suite.Require().NoError(err)
	suite.T().Cleanup(func() { _ = holderTx.Rollback() })
	// ACCESS SHARE conflicts with the ACCESS EXCLUSIVE lock of ALTER TABLE and blocks nothing else, so
	// reading the schema is not held up.
	_, err = holderTx.Exec("LOCK TABLE foobar IN ACCESS SHARE MODE")
	suite.Require().NoError(err)

	rootCmd := buildRootCmd()
	rootCmd.SetArgs(append([]string{
		"apply",
		"--skip-confirm-prompt",
		"--from-dsn", fromDb.GetDSN(),
		"--statement-timeout-modifier", `pattern="ADD COLUMN" timeout=6s`,
		"--lock-timeout-modifier", `pattern="ADD COLUMN" timeout=300ms`,
	}, tempSchemaDirDArg("to-dir", []string{"CREATE TABLE foobar(id int);"})(suite.T())...))
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})

	start := time.Now()
	err = rootCmd.Execute()
	elapsed := time.Since(start)

	suite.Require().Error(err)
	suite.ErrorContains(err, "canceling statement due to lock timeout")
	suite.NotContains(err.Error(), "canceling statement due to statement timeout")
	suite.Less(elapsed, 5*time.Second, "the statement waited for its statement timeout instead of its lock timeout")
}
