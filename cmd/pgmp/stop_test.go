package main

import (
	"bytes"
	"database/sql"
	"os/exec"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/pgdump"
	"github.com/postgres-migration-planner/pgmp/internal/pgengine"
)

func (suite *cmdTestSuite) runCmd(args ...string) (string, error) {
	cmd := buildRootCmd()
	cmd.SetArgs(args)
	out := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(&bytes.Buffer{})
	err := cmd.Execute()
	return out.String(), err
}

// dump is everything that a migration could change: the schema, the rows and the next values.
func (suite *cmdTestSuite) dump(db *pgengine.DB) string {
	dump, err := pgdump.GetDump(db, pgdump.WithRestrictKey(pgdump.FixedRestrictKey))
	suite.Require().NoError(err)
	return dump
}

func (suite *cmdTestSuite) TestApplyRunsNothingOfAPlanWithAStop() {
	db := tempDbWithSchema(suite.T(), suite.pgEngine, []string{`CREATE TABLE t (id INT, a INT); INSERT INTO t VALUES (1, 2);`})
	target := tempSchemaDir(suite.T(), []string{`CREATE TABLE t (id INT, b TEXT); CREATE TABLE u (id INT);`})
	before := suite.dump(db)
	apply := func(args ...string) error {
		_, err := suite.runCmd(append([]string{"apply", "--from-dsn", db.GetDSN(), "--to-dir", target, "--skip-confirm-prompt"}, args...)...)
		suite.Equal(before, suite.dump(db))
		return err
	}
	suite.ErrorContains(apply(), `column "public"."t"."a"`)
	suite.ErrorContains(apply("--allow-hazards", "INDEX_BUILD"), `column "public"."t"."a"`)
	suite.ErrorContains(apply("--allow-hazards", "INDEX_BUILD,deletes_data"), "cannot allow DELETES_DATA")
	suite.ErrorContains(apply("--allow-hazards", "NEEDS_DECISION"), "cannot allow NEEDS_DECISION")
}

// TestAnInsertedStatementIsAStop: a statement of --insert-statement is printed as a stop, and apply refuses the plan
// before its first statement, also when the hazard of the statement is allowed.
func (suite *cmdTestSuite) TestAnInsertedStatementIsAStop() {
	db := tempDbWithSchema(suite.T(), suite.pgEngine, []string{`CREATE TABLE t (id INT); INSERT INTO t VALUES (1);`})
	target := tempSchemaDir(suite.T(), []string{`CREATE TABLE t (id INT, a INT);`})
	args := []string{"--from-dsn", db.GetDSN(), "--to-dir", target,
		"--insert-statement", `index=2 statement="DELETE FROM t" timeout=5s lock_timeout=1s`}

	printed, err := suite.runCmd(append([]string{"plan"}, args...)...)
	suite.Require().NoError(err)
	suite.Contains(printed, "-- pgmp:stop 1 statement DELETE FROM t\nDO $pgmp$ BEGIN RAISE EXCEPTION")
	suite.Contains(printed, "\n-- pgmp:option run\n")
	suite.Contains(printed, "IS_USER_GENERATED")

	before := suite.dump(db)
	_, err = suite.runCmd(append([]string{"apply", "--skip-confirm-prompt", "--allow-hazards", "IS_USER_GENERATED"}, args...)...)
	suite.ErrorContains(err, "statement DELETE FROM t")
	suite.Equal(before, suite.dump(db))
}

// keepOption edits a printed plan like a person: of every block it leaves the statements of one option.
func keepOption(printed, option string) string {
	var kept []string
	isInBlock, isKept := false, true
	for _, line := range strings.Split(printed, "\n") {
		switch {
		case strings.HasPrefix(line, "-- pgmp:stop "):
			isInBlock, isKept = true, false
		case strings.HasPrefix(line, "-- pgmp:option "):
			isKept = line == "-- pgmp:option "+option
		case strings.HasPrefix(line, "-- pgmp:end "):
			isInBlock, isKept = false, true
		case isKept || !isInBlock:
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// TestAPrintedPlanWithOneOptionKept runs the text of a plan in one transaction.
func (suite *cmdTestSuite) TestAPrintedPlanWithOneOptionKept() {
	const (
		oldColumn = `CREATE TABLE t (id INT PRIMARY KEY, a INT UNIQUE); CREATE VIEW v AS SELECT a AS amount FROM t; INSERT INTO t VALUES (1, 100);`
		newColumn = `CREATE TABLE t (id INT PRIMARY KEY, b INT UNIQUE); CREATE VIEW v AS SELECT b AS amount FROM t;`
		oldTable  = `CREATE TABLE t (id SERIAL PRIMARY KEY, a INT); CREATE INDEX i ON t (a); INSERT INTO t (a) VALUES (100);`
		newTable  = `CREATE TABLE u (id SERIAL PRIMARY KEY, a INT); CREATE INDEX i ON u (a);`
	)
	for _, tc := range []struct{ name, old, new, option, query, expect string }{
		{"a renamed column", oldColumn, newColumn, "rename", "SELECT coalesce(sum(amount), 0) FROM v", "100"},
		{"a dropped and created column", oldColumn, newColumn, "drop-and-create", "SELECT coalesce(sum(amount), 0) FROM v", "0"},
		{"a renamed table", oldTable, newTable, "rename", "SELECT coalesce(sum(a), 0) FROM u", "100"},
		{"a dropped and created table", oldTable, newTable, "drop-and-create", "SELECT coalesce(sum(a), 0) FROM u", "0"},
	} {
		suite.Run(tc.name, func() {
			db := tempDbWithSchema(suite.T(), suite.pgEngine, []string{tc.old})
			target := tempSchemaDir(suite.T(), []string{tc.new})
			plan := func() string {
				out, err := suite.runCmd("plan", "--from-dsn", db.GetDSN(), "--to-dir", target, "--no-concurrent-index-ops")
				suite.Require().NoError(err)
				return out
			}
			psql := func(script string) error {
				cmd := exec.Command("psql", "-X", "-v", "ON_ERROR_STOP=1", "--single-transaction", "-d", db.GetDSN())
				cmd.Stdin = strings.NewReader(script)
				return cmd.Run()
			}
			printed, before := plan(), suite.dump(db)
			suite.Error(psql(printed), "nobody decided")
			suite.Equal(before, suite.dump(db))

			suite.Require().NoError(psql(keepOption(printed, tc.option)))
			suite.Empty(strings.TrimSpace(plan()))
			pool, err := sql.Open("pgx", db.GetDSN())
			suite.Require().NoError(err)
			defer pool.Close()
			var value string
			suite.Require().NoError(pool.QueryRow(tc.query).Scan(&value))
			suite.Equal(tc.expect, value)
		})
	}
}

func (suite *cmdTestSuite) TestAStopInThePrintedPlan() {
	for _, format := range []string{"sql", "pretty", "json"} {
		suite.runCmdWithAssertions(runCmdWithAssertionsParams{
			args: []string{"plan", "--output-format", format},
			dynamicArgs: []dArgGenerator{
				tempDsnDArg(suite.pgEngine, "from-dsn", []string{"CREATE TABLE t (id INT, \"a*/\nb\" INT);"}),
				tempSchemaDirDArg("to-dir", []string{"CREATE TABLE t (id INT);"}),
			},
			outputContains: map[string][]string{
				"sql": {
					"-- pgmp:stop 1 column \"public\".\"t\".\"a*/ b\"\nDO $pgmp$ BEGIN RAISE EXCEPTION",
					"\n-- pgmp:option drop\n-- Loses every value of the column.\n",
					"DROP COLUMN \"a*/\nb\";\n-- pgmp:end 1",
				},
				"pretty": {"Option drop", "-- Loses every value of the column."},
				"json":   {`"NEEDS_DECISION"`, `"name": "drop"`, `"comment": "Loses every value of the column."`},
			}[format],
		})
	}
}
