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

// keepPath edits a printed plan like a person: of every stop it leaves the statements of one option, the next of
// the path. A stop inside a kept option comes next on the path; one inside an option that is removed goes with it.
func keepPath(printed string, path ...string) string {
	// Each open stop has the option of the path, empty while the stop is inside an option that is removed.
	type openStop struct{ kept string }
	var open []openStop
	isKept := func() bool { return len(open) == 0 || open[len(open)-1].kept == "kept" }
	var kept []string
	for _, line := range strings.Split(printed, "\n") {
		switch {
		case strings.HasPrefix(line, "-- pgmp:stop "):
			stop := openStop{}
			if isKept() {
				stop.kept = path[0]
				path = path[1:]
			}
			open = append(open, stop)
		case strings.HasPrefix(line, "-- pgmp:option "):
			stop := &open[len(open)-1]
			switch {
			case stop.kept == "kept" || stop.kept == "removed":
				stop.kept = "removed"
			case stop.kept != "" && line == "-- pgmp:option "+stop.kept:
				stop.kept = "kept"
			}
		case strings.HasPrefix(line, "-- pgmp:end "):
			open = open[:len(open)-1]
		case isKept():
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
	const (
		oldTables = `CREATE TABLE a (id INT, x INT); INSERT INTO a VALUES (1, 1); CREATE TABLE b (id INT, x INT); INSERT INTO b VALUES (2, 2);`
		newTables = `CREATE TABLE c (id INT, x INT); CREATE TABLE d (id INT, x INT);`
	)
	for _, tc := range []struct {
		name, old, new string
		path           []string
		query, expect  string
	}{
		{"a renamed column", oldColumn, newColumn, []string{"rename"}, "SELECT coalesce(sum(amount), 0) FROM v", "100"},
		{"a dropped and created column", oldColumn, newColumn, []string{"drop-and-create"}, "SELECT coalesce(sum(amount), 0) FROM v", "0"},
		{"a renamed table", oldTable, newTable, []string{`rename-to "public"."u"`}, "SELECT coalesce(sum(a), 0) FROM u", "100"},
		{"a dropped and created table", oldTable, newTable, []string{"drop-and-create"}, "SELECT coalesce(sum(a), 0) FROM u", "0"},
		{
			"two tables renamed crosswise, the second stop inside the option of the first", oldTables, newTables,
			[]string{`rename-to "public"."d"`, `rename-to "public"."c"`}, "SELECT (SELECT x FROM c) || ',' || (SELECT x FROM d)", "2,1",
		},
		{
			"a table dropped and the other one renamed inside that option", oldTables, newTables,
			[]string{"drop-and-create", `rename-to "public"."d"`}, "SELECT (SELECT count(*) FROM c) || ',' || (SELECT x FROM d)", "0,2",
		},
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

			suite.Require().NoError(psql(keepPath(printed, tc.path...)))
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

// TestANameWithALineBreakStaysInTheMarkOfItsOption: what follows the line break would be run as a statement.
func (suite *cmdTestSuite) TestANameWithALineBreakStaysInTheMarkOfItsOption() {
	db := tempDbWithSchema(suite.T(), suite.pgEngine, []string{`CREATE TABLE t (id INT);`})
	target := tempSchemaDir(suite.T(), []string{"CREATE TABLE \"u\nDROP TABLE t; --\" (id INT);"})
	printed, err := suite.runCmd("plan", "--from-dsn", db.GetDSN(), "--to-dir", target)
	suite.Require().NoError(err)
	suite.Contains(printed, "\n-- pgmp:option rename-to \"public\".\"u DROP TABLE t; --\"\n")
}

// TestANestedStopInThePrintedPlan: the stop of the second vanished table is inside each option of the first, with the
// candidates that are still free, and has the next number.
func (suite *cmdTestSuite) TestANestedStopInThePrintedPlan() {
	for _, format := range []string{"sql", "pretty", "json"} {
		suite.runCmdWithAssertions(runCmdWithAssertionsParams{
			args: []string{"plan", "--output-format", format},
			dynamicArgs: []dArgGenerator{
				tempDsnDArg(suite.pgEngine, "from-dsn", []string{"CREATE TABLE a (id INT); CREATE TABLE b (id INT);"}),
				tempSchemaDirDArg("to-dir", []string{"CREATE TABLE c (id INT); CREATE TABLE d (id INT);"}),
			},
			outputContains: map[string][]string{
				"sql": {
					"-- pgmp:stop 1 table \"public\".\"a\"\n",
					"-- pgmp:option rename-to \"public\".\"c\"\n",
					"/*\nStatement 1, rename-to \"public\".\"c\", step 2\n",
					"-- pgmp:stop 2 table \"public\".\"b\"\n",
					"-- pgmp:option rename-to \"public\".\"d\"\n",
					"-- pgmp:end 2\n-- pgmp:option rename-to \"public\".\"d\"\n",
					"-- pgmp:stop 3 table \"public\".\"b\"\n",
					"-- pgmp:end 1",
				},
				"pretty": {
					"Decide about table \"public\".\"a\"",
					"\tOption rename-to \"public\".\"c\"",
					"\tDecide about table \"public\".\"b\"",
					"\t\tOption rename-to \"public\".\"d\"",
				},
				"json": {`"name": "rename-to \"public\".\"c\""`, `"object": "table \"public\".\"b\""`},
			}[format],
		})
	}
}
