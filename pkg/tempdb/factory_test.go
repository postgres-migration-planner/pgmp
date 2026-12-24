package tempdb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v4/stdlib"
	"github.com/postgres-migration-planner/pgmp/internal/pgengine"
	internalschema "github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/stretchr/testify/suite"

	"github.com/postgres-migration-planner/pgmp/pkg/log"
)

type onInstanceTempDbFactorySuite struct {
	suite.Suite

	engine *pgengine.Engine
}

func (suite *onInstanceTempDbFactorySuite) SetupSuite() {
	engine, err := pgengine.StartEngine()
	suite.Require().NoError(err)
	suite.engine = engine
}

func (suite *onInstanceTempDbFactorySuite) TearDownSuite() {
	suite.engine.Close()
}

func (suite *onInstanceTempDbFactorySuite) mustBuildFactory(opt ...OnInstanceFactoryOpt) Factory {
	factory, err := NewOnInstanceFactory(context.Background(), func(ctx context.Context, dbName string) (*sql.DB, error) {
		return suite.getConnPoolForDb(dbName)
	}, opt...)
	suite.Require().NoError(err)
	return factory
}

func (suite *onInstanceTempDbFactorySuite) getConnPoolForDb(dbName string) (*sql.DB, error) {
	return sql.Open("pgx", suite.engine.GetPostgresDatabaseConnOpts().With("dbname", dbName).ToDSN())
}

func (suite *onInstanceTempDbFactorySuite) mustRunSQL(conn *sql.Conn) {
	_, err := conn.ExecContext(context.Background(), `
		CREATE TABLE foobar(
		  id INT PRIMARY KEY,
		  message TEXT
		);
		CREATE INDEX message_idx ON foobar(message);
 	`)
	suite.Require().NoError(err)

	_, err = conn.ExecContext(context.Background(), `
		INSERT INTO foobar VALUES (1, 'some message'), (2, 'some other message'), (3, 'a final message');
	`)
	suite.Require().NoError(err)

	res, err := conn.QueryContext(context.Background(), `
		SELECT id, message FROM foobar;
	`)
	suite.Require().NoError(err)

	var rows [][]any
	for res.Next() {
		var id int
		var message string
		suite.Require().NoError(res.Scan(&id, &message))
		rows = append(rows, []any{
			id, message,
		})
	}
	suite.ElementsMatch([][]any{
		{1, "some message"},
		{2, "some other message"},
		{3, "a final message"},
	}, rows)

	// Drop the table we just created
	_, err = conn.ExecContext(context.Background(), "DROP TABLE foobar")
	suite.Require().NoError(err)
}

func (suite *onInstanceTempDbFactorySuite) TestNew_ConnectsToWrongDatabase() {
	db, err := suite.engine.CreateDatabaseWithName("not-postgres")
	suite.Require().NoError(err)
	defer db.DropDB()

	_, err = NewOnInstanceFactory(context.Background(), func(ctx context.Context, dbName string) (*sql.DB, error) {
		return suite.getConnPoolForDb("not-postgres")
	})
	suite.ErrorContains(err, "connection pool is on")
}

func (suite *onInstanceTempDbFactorySuite) TestNew_ErrorsOnNonSimpleDbPrefix() {
	_, err := NewOnInstanceFactory(context.Background(), func(ctx context.Context, dbName string) (*sql.DB, error) {
		suite.Fail("shouldn't be reached")
		return nil, nil
	}, WithDbPrefix("non-simple identifier"))
	suite.ErrorContains(err, "must be a simple PostgreSQL identifier")
}

func (suite *onInstanceTempDbFactorySuite) TestCreate_CreateAndDropFlow() {
	const (
		dbPrefix       = "some_prefix"
		metadataSchema = "some metadata schema"
		metadataTable  = "some metadata table"
		rootDbName     = "some_root_db"
	)

	rootDb, err := suite.engine.CreateDatabaseWithName(rootDbName)
	suite.Require().NoError(err)
	defer func(rootDb *pgengine.DB) {
		suite.Require().NoError(rootDb.DropDB())
	}(rootDb)

	factory := suite.mustBuildFactory(
		WithDbPrefix(dbPrefix),
		WithMetadataSchema(metadataSchema),
		WithMetadataTable(metadataTable),
		WithLogger(log.SimpleLogger()),
		WithRootDatabase(rootDbName),
	)
	defer func(factory Factory) {
		suite.Require().NoError(factory.Close())
	}(factory)

	tempDb, err := factory.Create(context.Background())
	suite.Require().NoError(err)
	// Don't defer dropping. we want to run assertions after it drops. if dropping fails,
	// it shouldn't be a problem because names shouldn't conflict
	afterTimeOfCreation := time.Now()

	conn1, err := tempDb.ConnPool.Conn(context.Background())
	suite.Require().NoError(err)

	var dbName string
	suite.Require().NoError(conn1.QueryRowContext(context.Background(), "SELECT current_database()").Scan(&dbName))
	suite.True(strings.HasPrefix(dbName, dbPrefix))
	suite.Len(dbName, len(dbPrefix)+36) // should be length of prefix + length of uuid

	// Make sure SQL can run on the connection
	suite.mustRunSQL(conn1)

	// Check the metadata entry exists
	var createdAt time.Time
	metadataQuery := fmt.Sprintf(`
		SELECT * FROM "%s"."%s"
	`, metadataSchema, metadataTable)
	suite.Require().NoError(conn1.QueryRowContext(context.Background(), metadataQuery).Scan(&createdAt))
	suite.True(createdAt.Before(afterTimeOfCreation))

	// Get another connection from the pool and make sure it's also set to the correct db while
	// the other connection is still open
	conn2, err := tempDb.ConnPool.Conn(context.Background())
	suite.Require().NoError(err)
	var dbNameFromConn2 string
	suite.Require().NoError(conn2.QueryRowContext(context.Background(), "SELECT current_database()").Scan(&dbNameFromConn2))
	suite.Equal(dbName, dbNameFromConn2)

	suite.Require().NoError(conn1.Close())
	suite.Require().NoError(conn2.Close())

	// Get the schema without the exclude options. It should not be empty because of the metadata schema.
	schema, err := internalschema.GetSchema(context.Background(), tempDb.ConnPool)
	suite.Require().NoError(err)
	suite.NotEmpty(schema)

	// Get the schema with the exclude options (it should be empty)
	schema, err = internalschema.GetSchema(context.Background(), tempDb.ConnPool, tempDb.ExcludeMetadataOptions...)
	suite.Require().NoError(err)
	// PostgreSQL 15 moved the public schema from the bootstrap superuser to pg_database_owner and
	// cut its privileges down to PUBLIC's USAGE.
	publicSchema := internalschema.NamedSchema{
		Name:        "public",
		Description: "standard public schema",
		Owner:       "pg_database_owner",
		Privileges: []internalschema.SchemaPrivilege{{
			Grantee:     "",
			Privilege:   "USAGE",
			IsGrantable: false,
		}},
	}
	var serverVersionNum int
	suite.Require().NoError(tempDb.ConnPool.QueryRow("SELECT current_setting('server_version_num')::int").Scan(&serverVersionNum))
	if serverVersionNum < 150000 {
		publicSchema.Owner = "postgres"
		publicSchema.Privileges = []internalschema.SchemaPrivilege{
			{Grantee: "", Privilege: "CREATE", IsGrantable: false},
			{Grantee: "", Privilege: "USAGE", IsGrantable: false},
		}
	}
	suite.Equal(internalschema.Schema{
		ApplyingRole:     "postgres",
		ServerVersionNum: serverVersionNum,
		NamedSchemas:     []internalschema.NamedSchema{publicSchema},
	}, schema)

	// Drop database
	suite.Require().NoError(tempDb.Close(context.Background()))

	// Expect an error when attempting to query the database, since it should be dropped.
	// when a db pool is opened, it has no connections.
	// a query is needed in order to find if the database still exists.
	conn, err := suite.getConnPoolForDb(dbName)
	suite.Require().NoError(err)
	suite.Require().ErrorContains(conn.QueryRowContext(context.Background(), metadataQuery).Scan(&createdAt), "SQLSTATE 3D000")
	suite.True(createdAt.Before(afterTimeOfCreation))
}

func (suite *onInstanceTempDbFactorySuite) TestCreate_ConnectsToWrongDatabase() {
	factory, err := NewOnInstanceFactory(context.Background(), func(ctx context.Context, dbName string) (*sql.DB, error) {
		return suite.getConnPoolForDb("postgres")
	})
	suite.Require().NoError(err)
	defer func(factory Factory) {
		suite.Require().NoError(factory.Close())
	}(factory)

	_, err = factory.Create(context.Background())
	suite.ErrorContains(err, "connection pool is on")
}

func (suite *onInstanceTempDbFactorySuite) TestDropTempDB_CannotDropNonTempDb() {
	factory := suite.mustBuildFactory()
	defer func(factory Factory) {
		suite.Require().NoError(factory.Close())
	}(factory)

	suite.ErrorContains(factory.(*onInstanceFactory).dropTempDatabase(context.Background(), "some_db"), "drop non-temporary database")
}

func (suite *onInstanceTempDbFactorySuite) TestClose_DropsDatabaseWithCanceledContext() {
	factory := suite.mustBuildFactory()
	defer func(factory Factory) {
		suite.Require().NoError(factory.Close())
	}(factory)

	tempDb, err := factory.Create(context.Background())
	suite.Require().NoError(err)

	var dbName string
	suite.Require().NoError(tempDb.ConnPool.QueryRow("SELECT current_database()").Scan(&dbName))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	suite.Require().NoError(tempDb.Close(ctx))

	// The pool has no connections until it is used, so the query opens one and finds the database
	// gone if the drop ran despite the canceled context.
	pool, err := suite.getConnPoolForDb(dbName)
	suite.Require().NoError(err)
	defer pool.Close()
	suite.ErrorContains(pool.QueryRowContext(context.Background(), "SELECT 1").Scan(new(int)), "SQLSTATE 3D000")
}

// holdLock runs the statement, which locks a database for others until the returned function is called.
func (suite *onInstanceTempDbFactorySuite) holdLock(statement string) (release func()) {
	pool, err := suite.getConnPoolForDb("postgres")
	suite.Require().NoError(err)
	tx, err := pool.Begin()
	suite.Require().NoError(err)
	_, err = tx.Exec(statement)
	suite.Require().NoError(err)
	return func() {
		suite.NoError(tx.Rollback())
		suite.NoError(pool.Close())
	}
}

// slowness is longer than a database takes to be created or dropped on any server that is not busy.
const slowness = 4 * time.Second

func (suite *onInstanceTempDbFactorySuite) TestCreateAndDrop_OnASlowServer() {
	factory := suite.mustBuildFactory()
	defer func() { suite.Require().NoError(factory.Close()) }()

	time.AfterFunc(slowness, suite.holdLock("COMMENT ON DATABASE template0 IS 'locked'"))
	started := time.Now()
	tempDb, err := factory.Create(context.Background())
	suite.Require().NoError(err)
	suite.GreaterOrEqual(time.Since(started), slowness-time.Second, "nothing made the create slow")

	time.AfterFunc(slowness, suite.holdLock(fmt.Sprintf("COMMENT ON DATABASE %s IS 'locked'", suite.databaseName(tempDb.ConnPool))))
	started = time.Now()
	suite.Require().NoError(tempDb.Close(context.Background()))
	suite.GreaterOrEqual(time.Since(started), slowness-time.Second, "nothing made the drop slow")
	suite.Empty(suite.tempDatabases())
}

func (suite *onInstanceTempDbFactorySuite) TestCreateAndDrop_LimitsAreTheCallers() {
	factory := suite.mustBuildFactory(WithCreateTimeout(time.Millisecond*300), WithDropTimeout(time.Millisecond*300))
	defer func() { suite.Require().NoError(factory.Close()) }()

	release := suite.holdLock("COMMENT ON DATABASE template0 IS 'locked'")
	_, err := factory.Create(context.Background())
	release()
	suite.ErrorContains(err, "statement timeout")
	suite.Empty(suite.tempDatabases())

	patient := suite.mustBuildFactory(WithDropTimeout(time.Millisecond * 300))
	defer func() { suite.Require().NoError(patient.Close()) }()
	tempDb, err := patient.Create(context.Background())
	suite.Require().NoError(err)
	name := suite.databaseName(tempDb.ConnPool)
	release = suite.holdLock(fmt.Sprintf("COMMENT ON DATABASE %s IS 'locked'", name))
	err = tempDb.Close(context.Background())
	release()
	suite.ErrorContains(err, "statement timeout")
	suite.ErrorContains(err, name, "the database that stays is named")
	suite.Equal([]string{name}, suite.tempDatabases())

	suite.NoError(tempDb.Close(context.Background()), "a drop that failed can be repeated")
	suite.Empty(suite.tempDatabases())
}

// The next user of a pooled connection would run its first statement, the one that sets its own timeout, under
// the timeout of the user before.
func (suite *onInstanceTempDbFactorySuite) TestCreateAndDrop_LeaveNoTimeoutOnAConnection() {
	factory := suite.mustBuildFactory()
	defer func() { suite.Require().NoError(factory.Close()) }()
	rootDb := factory.(*onInstanceFactory).rootDb
	rootDb.SetMaxOpenConns(1)

	assertNoTimeout := func(pool *sql.DB) {
		var timeout string
		suite.Require().NoError(pool.QueryRow("SHOW statement_timeout").Scan(&timeout))
		suite.Equal("0", timeout)
	}
	assertNoTimeout(rootDb)
	tempDb, err := factory.Create(context.Background())
	suite.Require().NoError(err)
	tempDb.ConnPool.SetMaxOpenConns(1)
	assertNoTimeout(rootDb)
	assertNoTimeout(tempDb.ConnPool)
	suite.Require().NoError(tempDb.Close(context.Background()))
	assertNoTimeout(rootDb)
}

func (suite *onInstanceTempDbFactorySuite) databaseName(pool *sql.DB) string {
	var name string
	suite.Require().NoError(pool.QueryRow("SELECT current_database()").Scan(&name))
	return name
}

func (suite *onInstanceTempDbFactorySuite) tempDatabases() []string {
	pool, err := suite.getConnPoolForDb("postgres")
	suite.Require().NoError(err)
	defer pool.Close()
	rows, err := pool.Query("SELECT datname FROM pg_catalog.pg_database WHERE starts_with(datname, $1)", DefaultOnInstanceDbPrefix)
	suite.Require().NoError(err)
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		suite.Require().NoError(rows.Scan(&name))
		names = append(names, name)
	}
	suite.Require().NoError(rows.Err())
	return names
}

func TestOnInstanceFactorySuite(t *testing.T) {
	suite.Run(t, new(onInstanceTempDbFactorySuite))
}
