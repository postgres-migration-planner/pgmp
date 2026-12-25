# Using the Go library

The command line is a thin layer over the library. Everything it does you can
do in your own program: generate a plan, review it, store it, and apply it your
way.

```
go get github.com/postgres-migration-planner/pgmp@latest
```

Package documentation: <https://pkg.go.dev/github.com/postgres-migration-planner/pgmp>.
`cmd/pgmp` is a complete example.

The packages:

- `pkg/diff`: `Generate`, the schema sources, the plan options, `Plan`, `Statement` and the hazard types.
- `pkg/tempdb`: the factory that creates temporary databases.
- `pkg/schema`: `GetSchemaHash`, for [drift detection](detecting-drift-between-a-database-and-its-declared-schema.md).
- `pkg/sqldb`: `Queryable`, the interface a database handle has to satisfy (`*sql.DB` or `*sql.Conn`).
- `pkg/log`: the `Logger` interface and a simple implementation.

## 1. Generate a plan

```go
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	"github.com/jackc/pgx/v4"
	"github.com/jackc/pgx/v4/stdlib"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

func main() {
	ctx := context.Background()
	dsn := "postgres://postgres@localhost:5432/mydb"

	connConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		log.Fatal(err)
	}
	open := func(ctx context.Context, dbName string) (*sql.DB, error) {
		cfg := connConfig.Copy()
		cfg.Database = dbName
		return stdlib.OpenDB(*cfg), nil
	}

	db, err := open(ctx, connConfig.Database)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// The factory makes the temporary databases that reading SQL files and
	// validating the plan need.
	tempDbFactory, err := tempdb.NewOnInstanceFactory(ctx, open,
		tempdb.WithRootDatabase(connConfig.Database))
	if err != nil {
		log.Fatal(err)
	}
	defer tempDbFactory.Close()

	target, err := diff.DirSchemaSource([]string{"./schema"})
	if err != nil {
		log.Fatal(err)
	}

	plan, err := diff.Generate(ctx, diff.DBSchemaSource(db), target,
		diff.WithTempDbFactory(tempDbFactory),
		diff.WithDataPackNewTables(),
	)
	if err != nil {
		log.Fatal(err)
	}
	for i, stmt := range plan.Statements {
		fmt.Println(i, stmt.DDL, stmt.Hazards)
	}
}
```

### Schema sources

Each function reads the schema from a different place:

- `diff.DBSchemaSource(queryable)`: a live database. Give it a `*sql.DB` with a maximum number of connections set.
- `diff.DirSchemaSource(dirs)`: the `.sql` files under the directories. Needs a temporary database factory.
- `diff.DDLSchemaSource(statements)`: DDL strings. Needs a temporary database factory.

### Plan options

The options:

- `WithTempDbFactory`: the factory for temporary databases. Required for DDL sources and for validation.
- `WithDataPackNewTables`: pack the columns of new tables.
- `WithRespectColumnOrder`: treat a change in the column order of an existing table as a change (refused). Default: ignored.
- `WithDoNotValidatePlan`: skip [validation](how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves.md).
- `WithIncludeSchemas`, `WithExcludeSchemas`: limit the schemas read. `WithGetSchemaOpts` takes the options of `pkg/schema`.
- `WithNoConcurrentIndexOps`: create and drop indexes without `CONCURRENTLY`.
- `WithLogger`: where non-fatal errors go.
- `WithRandReader`: seeds the random names of temporary objects, so tests can be deterministic.

## 2. The plan

`Plan` holds `Statements` and `CurrentSchemaHash`, and marshals to JSON.

`Statement` holds the `DDL` (without a trailing semicolon; `ToSQL()` adds
it), the `Timeout` and `LockTimeout` to set before running it, the `Hazards`,
`SkipValidation`, and `StoredData`: `KeepsStoredData{}` or a `*Stop`. `Stop()` returns
the stop. A statement with one fails when it is run: run the statements of one of its
`Options` in its place. A statement of an option is a stop of its own only where its
`StoredData` is a `*Stop`; keep one of its options in turn (see
[Stops](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md)). Methods of `Plan` change a plan before it is applied:

- `ApplyStatementTimeoutModifier(regexp, duration)`
- `ApplyLockTimeoutModifier(regexp, duration)`
- `InsertStatement(index, statement)`. Set `StoredData: diff.KeepsStoredData{}` when
  the statement loses and rewrites nothing; the claim is yours, and nothing checks it.
  Without it the plan gets a stop.

A feature the tool refuses returns an error that wraps `diff.ErrNotImplemented`.
A plan whose stops of vanished tables would have too many paths returns a
`*diff.TooManyTableRenamePathsError` with the tables and their candidates (see
[Stops](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md)).

## 3. Apply the plan

The library leaves application to you. You might take a session-level advisory
lock against concurrent migrations, or have a second person approve the plan
first. Set the timeouts at session level before each statement: a transaction
level setting does not work, because a concurrent index build cannot run in a
transaction.

```go
conn, err := db.Conn(ctx) // one connection for the whole plan
if err != nil {
	log.Fatal(err)
}
defer conn.Close()

for _, stmt := range plan.Statements {
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION statement_timeout = %d", stmt.Timeout.Milliseconds())); err != nil {
		log.Fatalf("setting statement timeout: %s", err)
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION lock_timeout = %d", stmt.LockTimeout.Milliseconds())); err != nil {
		log.Fatalf("setting lock timeout: %s", err)
	}
	if _, err := conn.ExecContext(ctx, stmt.ToSQL()); err != nil {
		log.Fatalf("the database may be in a partly migrated state: %s: %s", stmt.DDL, err)
	}
}
```

Check hazards before you apply: refuse any statement whose `Hazards` contains a
type you have not approved.

## Temporary database factories

`tempdb.NewOnInstanceFactory` creates databases on the server your function
connects to. Its options (`WithDbPrefix`, `WithMetadataSchema`,
`WithMetadataTable`, `WithRootDatabase`, `WithCreateTimeout`,
`WithDropTimeout`, `WithLogger`, `WithRandReader`) are described in
[Temporary databases](temporary-databases-what-the-tool-creates-on-your-server-and-how-to-clean-up.md).
Any implementation of `tempdb.Factory` can replace it.
