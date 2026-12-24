package migration_acceptance_tests

import (
	"fmt"
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

// Each of these functions stores an expression of the row type of the table, which the newest minor version of each
// PostgreSQL protects. An older one takes the same changes with the functions in place.
const functionsThatStoreARowType = `
    CREATE TYPE pair AS (r foobar, n INT);
    CREATE FUNCTION field_of_parameter(p foobar) RETURNS NUMERIC LANGUAGE sql RETURN p.amount;
    CREATE FUNCTION whole_parameter(p foobar) RETURNS foobar LANGUAGE sql RETURN p;
    CREATE FUNCTION array_parameter(p foobar[]) RETURNS NUMERIC LANGUAGE sql RETURN (p[1]).amount;
    CREATE FUNCTION nested_parameter(p pair) RETURNS NUMERIC LANGUAGE sql RETURN ((p).r).amount;
    CREATE FUNCTION caller(p foobar) RETURNS NUMERIC LANGUAGE sql RETURN field_of_parameter(p) + 1;
    CREATE VIEW amounts AS SELECT field_of_parameter(f) AS amount FROM foobar AS f;
    COMMENT ON FUNCTION field_of_parameter IS 'its amount';
    GRANT EXECUTE ON FUNCTION field_of_parameter TO reader;
`

func storedRowTypeCase(name, oldTable, newTable string, hazards ...diff.MigrationHazardType) acceptanceTestCase {
	return acceptanceTestCase{
		name:                name,
		roles:               []string{"reader"},
		oldSchemaDDL:        []string{fmt.Sprintf("CREATE TABLE foobar(%s);", oldTable) + functionsThatStoreARowType},
		newSchemaDDL:        []string{fmt.Sprintf("CREATE TABLE foobar(%s);", newTable) + functionsThatStoreARowType},
		expectedHazardTypes: hazards,
	}
}

func TestStoredRowTypeCases(t *testing.T) {
	runTestCases(t, []acceptanceTestCase{
		storedRowTypeCase("Add a column with a default", "id INT, amount NUMERIC", "id INT, amount NUMERIC, extra INT DEFAULT 5"),
		storedRowTypeCase("Add an identity column", "id INT, amount NUMERIC", "id INT, amount NUMERIC, extra INT GENERATED ALWAYS AS IDENTITY"),
		storedRowTypeCase("Add a stored generated column", "id INT, amount NUMERIC",
			"id INT, amount NUMERIC, extra INT GENERATED ALWAYS AS (id * 2) STORED", diff.MigrationHazardTypeAcquiresAccessExclusiveLock),
		storedRowTypeCase("Change the type of a column that no function reads", "id INT, amount NUMERIC", "id BIGINT, amount NUMERIC",
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock, diff.MigrationHazardTypeImpactsDatabasePerformance),
	})
}

// A function that is in no one's way stays, on every server.
func TestFunctionsThatStayBesideAChangedRowType(t *testing.T) {
	const stored = `CREATE FUNCTION field_of_parameter(p foobar) RETURNS NUMERIC LANGUAGE sql RETURN p.amount;`
	const table = `CREATE TABLE foobar(id INT, amount NUMERIC);`
	runTestCases(t, []acceptanceTestCase{{
		name:            "Add a column without a value beside a function that stores the row type",
		oldSchemaDDL:    []string{table + stored},
		newSchemaDDL:    []string{`CREATE TABLE foobar(id INT, amount NUMERIC, extra INT);` + stored},
		expectedPlanDDL: []string{`ALTER TABLE "public"."foobar" ADD COLUMN "extra" integer`},
	}, {
		name:            "Add a column with a default beside a string body that takes the row",
		oldSchemaDDL:    []string{table + `CREATE FUNCTION by_name(p foobar) RETURNS NUMERIC LANGUAGE sql AS 'SELECT p.amount';`},
		newSchemaDDL:    []string{`CREATE TABLE foobar(id INT, amount NUMERIC, extra INT DEFAULT 5); CREATE FUNCTION by_name(p foobar) RETURNS NUMERIC LANGUAGE sql AS 'SELECT p.amount';`},
		expectedPlanDDL: []string{`ALTER TABLE "public"."foobar" ADD COLUMN "extra" integer DEFAULT 5`},
	}})
}
