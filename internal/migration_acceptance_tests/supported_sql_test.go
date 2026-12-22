package migration_acceptance_tests

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/postgres-migration-planner/pgmp/pkg/log"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
	"github.com/stretchr/testify/require"
)

const supportedSQLRequiredServerVersionNum = 180000

var (
	supportedSQLRegion = regexp.MustCompile(`(?s)<!-- #region supported-sql -->(.*?)<!-- #endregion supported-sql -->`)
	supportedSQLBlock  = regexp.MustCompile("(?s)```sql\n(.*?)```")
)

// supportedSQLFromReadme returns the SQL of the "Supported SQL" section of the README, in order.
func supportedSQLFromReadme(t *testing.T) string {
	readme, err := os.ReadFile("../../README.md")
	require.NoError(t, err)
	region := supportedSQLRegion.FindSubmatch(readme)
	require.NotNil(t, region, "the README has no supported-sql region")
	var statements []string
	for _, block := range supportedSQLBlock.FindAllSubmatch(region[1], -1) {
		statements = append(statements, string(block[1]))
	}
	require.NotEmpty(t, statements, "the supported-sql region has no SQL block")
	return strings.Join(statements, "\n")
}

// TestSupportedSQLFromReadmeIsPlannedAndConverges runs the SQL the README shows as supported: it
// plans from an empty database to it, applies the plan, and requires the next plan to be empty.
// The section is written for PostgreSQL 18, so on an older server no case is generated.
func TestSupportedSQLFromReadmeIsPlannedAndConverges(t *testing.T) {
	rootDb, err := sql.Open("pgx", pgEngine.GetPostgresDatabaseDSN())
	require.NoError(t, err)
	defer rootDb.Close()
	var serverVersionNum int
	require.NoError(t, rootDb.QueryRow("SELECT current_setting('server_version_num')::int").Scan(&serverVersionNum))
	if serverVersionNum < supportedSQLRequiredServerVersionNum {
		return
	}

	t.Run("PostgreSQL 18", func(t *testing.T) {
		readmeSQL := supportedSQLFromReadme(t)
		// Roles are server-wide and the tool does not create them.
		for _, role := range []string{"shop_reader", "shop_owner"} {
			_, err := rootDb.Exec(fmt.Sprintf("CREATE ROLE %s", role))
			require.NoError(t, err)
		}

		emptyDb, err := pgEngine.CreateDatabaseWithName(fmt.Sprintf("pgtemp_%s", uuid.NewString()))
		require.NoError(t, err)
		defer emptyDb.DropDB()
		connPool, err := sql.Open("pgx", emptyDb.GetDSN())
		require.NoError(t, err)
		defer connPool.Close()
		connPool.SetMaxOpenConns(1)

		tempDbFactory, err := tempdb.NewOnInstanceFactory(context.Background(), func(ctx context.Context, dbName string) (*sql.DB, error) {
			return sql.Open("pgx", pgEngine.GetPostgresDatabaseConnOpts().With("dbname", dbName).ToDSN())
		})
		require.NoError(t, err)
		defer func() { require.NoError(t, tempDbFactory.Close()) }()

		plan := func() diff.Plan {
			generated, err := diff.Generate(context.Background(), diff.DBSchemaSource(connPool), diff.DDLSchemaSource([]string{readmeSQL}),
				diff.WithLogger(log.SimpleLogger()), diff.WithTempDbFactory(tempDbFactory))
			require.NoError(t, err)
			return generated
		}

		first := plan()
		require.NotEmpty(t, first.Statements, "an empty database must need statements to reach the section")
		require.NoError(t, applyPlan(emptyDb, first), prettySprintPlan(first))

		second := plan()
		require.Empty(t, second.Statements, prettySprintPlan(second))
	})
}
