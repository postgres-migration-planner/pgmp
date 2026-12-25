# Command line reference

The binary is `pgmp`. It has four commands: `plan`, `apply`, `dump` and
`version`.

## Schema sources

A schema comes from a directory of `.sql` files or from a database.

- **Directory** (`--from-dir`, `--to-dir`). The tool reads every `.sql` file
  under the directory, including subdirectories, in lexical order. Each file
  is run as one block in a temporary database. The flag can be repeated; the
  directories are read in the order given. Files in the same directory are
  therefore run in name order: put a table before a statement that needs it.
- **Database** (`--from-dsn`, `--to-dsn`, `--dsn`). A connection string, as
  described in the
  [PostgreSQL documentation](https://www.postgresql.org/docs/current/libpq-connect.html#LIBPQ-CONNSTRING).
  The password may be given by the `PGPASSWORD` environment variable, which
  overrides the one in the string and is the recommended way.
- **Environment** (`--from-empty-dsn`, `--to-empty-dsn`, `--empty-dsn`,
  `--temp-db-empty-dsn`). Connect with an empty connection string, so that the
  standard `PG*` environment variables and defaults decide.

Each side takes exactly one of the directory or the database form.

A plan needs a PostgreSQL server for its temporary databases; see
[Temporary databases](temporary-databases-what-the-tool-creates-on-your-server-and-how-to-clean-up.md).

## `pgmp plan`

Prints the statements that take the `from` schema to the `to` schema. Alias:
`diff`. Does not change any database.

```
pgmp plan --from-dsn "postgres://…/mydb" --to-dir ./schema
pgmp plan --from-dir ./old --to-dir ./new --temp-db-dsn "postgres://…/postgres"
pgmp plan --from-dsn "postgres://…/prod" --to-dsn "postgres://…/staging"
```

### Schemas to compare

#### `--from-dir`, `--from-dsn`, `--from-empty-dsn`

The current schema.

#### `--to-dir`, `--to-dsn`, `--to-empty-dsn`

The target schema.

#### `--temp-db-dsn`, `--temp-db-empty-dsn`

The server for temporary databases. Needed only when neither side is a
database.

### Limiting the schemas

#### `--include-schema`

```
--include-schema NAME
```

Plan only this schema. Repeatable.

#### `--exclude-schema`

```
--exclude-schema NAME
```

Leave this schema out. Repeatable.

### Output and statements

#### `--output-format`

```
--output-format sql|pretty|json
```

How the plan is printed. Default `sql`. See below.

#### `--data-pack-new-tables`

Reorder the columns of new tables to avoid padding. On by default;
`--data-pack-new-tables=false` turns it off.

#### `--no-concurrent-index-ops`

Create and drop indexes without `CONCURRENTLY`. Simpler statements, longer
locks.

### Validation

#### `--disable-plan-validation`

Skip [validation](how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves.md).
Routine bodies are then checked nowhere.

### Timeouts

#### `-t`, `--statement-timeout-modifier`

```
--statement-timeout-modifier 'pattern="REGEX" timeout=DURATION'
```

Set the statement timeout of every statement the regular expression matches.
Repeatable; the last match wins.

#### `-l`, `--lock-timeout-modifier`

```
--lock-timeout-modifier 'pattern="REGEX" timeout=DURATION'
```

The same for the lock timeout.

Durations use Go syntax: `3s`, `5m`, `1h30m`.

### Statements of your own

#### `-s`, `--insert-statement`

```
--insert-statement 'index=N statement="SQL" timeout=D lock_timeout=D'
```

Insert a statement of your own so that it becomes statement N of the printed
plan. N counts from 1, as the statement numbers do; the number of statements
plus one appends; 0 or a larger number is refused with the allowed range.
Repeatable; each one is placed in the plan the earlier ones produced. It is a
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md)
with the option `run`, which carries `IS_USER_GENERATED`, so `apply` does not run
the plan.

### Output formats

- `sql` (default): one script, which can be run when it has no
  [stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md). Each statement is preceded by a comment
  with its number and hazards, and by the `SET SESSION statement_timeout` and
  `SET SESSION lock_timeout` that apply to it. An empty plan prints an empty
  line.
- `pretty`: numbered statements with their timeouts and hazards as comments.
  An empty plan prints `Schema matches expected. No plan generated`.
- `json`: the plan as data: `statements` (each with `ddl`, `timeout_ms`,
  `lock_timeout_ms`, `hazards`, a list of `type` and `message`, and for a stop
  `stop` with its `object` and `options`) and
  `current_schema_hash`. An empty plan has `"statements": null`.

A stop can hold another stop inside an option; how each format writes it is in
[Stops](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md#in-the-plan).

## `pgmp apply`

Plans, shows the plan, and runs it against the database.

```
pgmp apply --from-dsn "postgres://…/mydb" --to-dir ./schema --allow-hazards INDEX_BUILD
```

It takes the flags of `plan`, except that the database to migrate is given only
with `--from-dsn` or `--from-empty-dsn` (it is also the server for temporary
databases), and adds:

### Hazards

#### `--allow-hazards`

```
--allow-hazards TYPE,TYPE
```

The hazards you accept. If the plan carries any other, `apply` prints the plan,
names the statements, and stops before running anything. A
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md)
cannot be allowed.

### Confirmation

#### `--skip-confirm-prompt`

Do not ask for confirmation before running. Without it, `apply` asks.

Statements run one at a time on one connection, each with its own timeouts.
There is no transaction around the plan; if a statement fails, the statements
before it stay applied and the error says so. Run `plan` again to see what is
left. See
[Migration hazards](migration-hazards-what-each-type-means-and-when-a-plan-carries-it.md).

## `pgmp dump`

Prints the schema of a database as SQL, in an order that runs. The result is a
good first schema file for an existing database.

```
mkdir -p schema
pgmp dump --dsn "postgres://…/mydb" > schema/schema.sql
```

Flags: `--dsn` or `--empty-dsn`; `--include-schema`, `--exclude-schema`. The
dump is not validated and uses no `CONCURRENTLY`.

## `pgmp version`

Prints the version the binary was built from.
