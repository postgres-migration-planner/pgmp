# Postgres Migration Planner (PGMP)

[![run_tests](https://github.com/postgres-migration-planner/pgmp/actions/workflows/run-tests.yaml/badge.svg)](https://github.com/postgres-migration-planner/pgmp/actions/workflows/run-tests.yaml)

Documentation: <https://postgres-migration-planner.github.io/>

Postgres Migration Planner plans migrations for PostgreSQL databases. You
declare the schema you want as plain SQL files. PGMP reads your database as it
is, works out the difference and prints the statements that take the database
to your schema. The statements are ordered, carry their own timeouts, and use
the online operations PostgreSQL offers, so a live database keeps serving
traffic wherever that is possible. Where it is not, the plan says so before
anything runs.

It is for teams that keep their schema as SQL in version control and want
migrations written by a tool, reviewed as a plan, and applied with the risks
named.

## An example

The schema lives in a directory of `.sql` files. The database, called `shop`,
was created from an earlier version of it. This is the change, as a diff of
`schema/schema.sql`:

<!-- #region example-schema-change -->
```diff
 CREATE TABLE users (
     id bigint PRIMARY KEY,
-    email text NOT NULL,
-    nickname text
+    email text NOT NULL
 );

+CREATE UNIQUE INDEX users_email_idx ON users (email);
+
 CREATE TABLE orders (
     id bigint PRIMARY KEY,
-    user_id bigint NOT NULL,
+    user_id bigint NOT NULL REFERENCES users (id),
     total numeric(12, 2) NOT NULL
 );
```
<!-- #endregion example-schema-change -->

Ask for the plan:

<!-- #region example-plan-command -->
```sh
pgmp plan --from-dsn "postgres://postgres:postgres@localhost:5432/shop" --to-dir ./schema
```
<!-- #endregion example-plan-command -->

It prints:

<!-- #region example-plan -->
```sql
/*
Statement 1
  - INDEX_BUILD: This might affect database performance. Concurrent index builds require a non-trivial amount of CPU, potentially affecting database performance. They also can take a while but do not lock out writes.
*/
SET SESSION statement_timeout = 1200000;
SET SESSION lock_timeout = 3000;
CREATE UNIQUE INDEX CONCURRENTLY users_email_idx ON public.users USING btree (email);

/*
Statement 2
  - DELETES_DATA: Deletes all values in the column
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "public"."users" DROP COLUMN "nickname";

/*
Statement 3
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "public"."orders" ADD CONSTRAINT "orders_user_id_fkey" FOREIGN KEY (user_id) REFERENCES users(id) NOT VALID;

/*
Statement 4
*/
SET SESSION statement_timeout = 3000;
SET SESSION lock_timeout = 3000;
ALTER TABLE "public"."orders" VALIDATE CONSTRAINT "orders_user_id_fkey";
```
<!-- #endregion example-plan -->

What the plan shows:

- The index is built `CONCURRENTLY`, so writes continue. It is marked
  `INDEX_BUILD` because the build uses CPU and takes time.
- Dropping the column is marked `DELETES_DATA`. Nothing destructive runs unless
  you allow it.
- The foreign key is added `NOT VALID` and validated in a second statement, so
  the table is not locked for a scan.
- Each statement has its own statement and lock timeout.

`pgmp apply` runs the same plan, and refuses it until you allow the hazards:

```
$ pgmp apply --from-dsn "postgres://postgres:postgres@localhost:5432/shop" --to-dir ./schema
...
Error: prohibited hazards found
These hazards must be allowed via the allow-hazards flag, e.g., --allow-hazards DELETES_DATA,INDEX_BUILD
Prohibited hazards in the following statements:
- Statement 1: INDEX_BUILD
- Statement 2: DELETES_DATA
```

## Features

### What it manages

- Schemas, extensions (create, drop, upgrade), enums, composite types and
  domains.
- Tables: columns, defaults, identity columns, generated columns (stored, and
  virtual on PostgreSQL 18), collations, nullability, type changes, logged and
  unlogged tables, replica identity, storage parameters, row-level security
  settings.
- Indexes (ordinary, unique, partial, expression, hash), primary keys and unique
  constraints (also `WITHOUT OVERLAPS`, on PostgreSQL 18), `EXCLUDE`
  constraints, check constraints, foreign keys.
- Extended statistics (`CREATE STATISTICS`), with their statistics target.
- Sequences: standalone, serial and identity, logged and unlogged.
- Functions and procedures (SQL, PL/pgSQL and SQL-standard `BEGIN ATOMIC`
  bodies), triggers (including constraint triggers and their enabled state),
  row-level security policies.
- Views and materialized views, with their indexes and populated state.
- Comments (`COMMENT ON`) on schemas, extensions, tables and their columns,
  views and materialized views and their columns, sequences, indexes, extended
  statistics, primary key, unique, exclusion, check and foreign key constraints,
  enums, composite types and their attributes, domains, functions, procedures,
  triggers and policies.
- Privileges, default privileges and ownership.

### How it keeps the database online

- Indexes are built and dropped `CONCURRENTLY`.
- A changed index is replaced online: the new one is built before the old one
  is dropped, so queries always have an index behind them. New indexes are
  built before old ones are dropped. An old index that the new values of a
  changed column can break is dropped first.
- Primary keys and unique constraints are attached to an index built
  concurrently.
- Check constraints and foreign keys are added `NOT VALID` and validated
  separately.
- `NOT NULL` is added through a temporary check constraint, so the table is not
  locked for a scan.
- Views, functions and procedures are replaced in place when PostgreSQL allows;
  generated column expressions are changed in place.
- Every statement carries a statement timeout and a lock timeout, so a
  statement that cannot get its lock fails fast instead of queueing behind a
  long query. Both can be changed per statement.

See [Online migration techniques and statement timeouts](docs/online-migration-techniques-and-statement-timeouts.md).

### How it keeps a plan safe and correct

- **Hazards.** Twelve hazard types mark every statement that can lock a table,
  lose data, change access or degrade performance. `apply` runs a plan only
  with the hazards you allow. See [Migration hazards](docs/migration-hazards-what-each-type-means-and-when-a-plan-carries-it.md).
- **Validation.** Before a plan is returned, PGMP runs it on a temporary copy
  of your current schema and compares the result with your target. A plan that
  does not reach the target is an error, not a plan. The bodies of the routines
  a plan creates are checked at the same time. See
  [How a plan is validated](docs/how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves.md).
- **Dependency order.** Statements are ordered by what depends on what, so
  tables, types, functions, views and policies are created and dropped in an
  order PostgreSQL accepts.
- **Refusals instead of guesses.** A migration that cannot be done safely is
  refused with an error that names the object. That includes a difference in
  something the tool reads but has no statement for, so an empty plan does not
  hide one. See
  [Migrations the tool refuses](docs/migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md).
- **Plans that converge.** A definition PostgreSQL prints is read back so that
  the object created from it is the same object, and the next plan is empty. See
  [Expressions that parse back](docs/expressions-that-parse-back-into-the-object-they-were-read-from.md).
- **Your own statements.** `--insert-statement` puts a statement of yours into
  the plan; it is marked `IS_USER_GENERATED`.
- **Three output formats.** `sql` (a runnable script), `pretty` (for reading)
  and `json` (for pipelines).

### Privileges and ownership

- `GRANT` and `REVOKE` for tables, views, materialized views, columns, schemas,
  routines, sequences, types and domains, with grant options.
- Schema-scoped default privileges (`ALTER DEFAULT PRIVILEGES … IN SCHEMA`).
- Ownership (`OWNER TO`).
- A new object is compared with what PostgreSQL gives it on creation: the class
  default plus the default privileges of its schema for the role that applies
  the plan. A `REVOKE` you declare over such a grant is part of the plan.

See [Privileges, default privileges and ownership](docs/privileges-default-privileges-and-ownership-what-is-planned-and-what-a-new-object-starts-with.md).

### Functions, views and types with their dependents

- When a function has to be dropped and created again, the views,
  materialized views, SQL-standard function bodies, policies, column defaults,
  triggers and extended statistics that use it are re-created around it, keeping grants, owners and
  comments. A table check constraint, an index, a generated column or a domain
  check that calls it makes the plan refuse, and a procedure that calls it is
  not re-created, so the plan fails validation. A re-created composite type or
  domain brings the functions and procedures that use it, and a re-created view
  or materialized view brings the views and `BEGIN ATOMIC` functions that read
  it.
- Views whose columns stay compatible are replaced in place. A table, view or
  materialized view can become another kind under the same name.
- Materialized views come back populated and with their indexes.
- Table check constraints that call functions, policies that name functions and
  relations, and column defaults that call functions are ordered against what
  they use.

See [Functions, procedures, types and the objects that depend on them](docs/functions-procedures-types-and-the-objects-that-depend-on-them.md),
[Views, materialized views and relations that change kind](docs/views-materialized-views-and-relations-that-change-kind.md),
[Check constraints that call functions](docs/check-constraints-that-call-functions-ordering-and-the-correctness-hazard.md),
[Row-level security policies](docs/row-level-security-policies-how-they-are-ordered-and-changed.md) and
[Generated columns](docs/generated-columns-how-a-changed-expression-is-planned-and-when-it-is-refused.md).

### Drift detection

- A plan is the difference between the database as it is and the schema you
  declared, so a change made by hand (an owner, a grant, a comment, a trigger
  disabled, a materialized view emptied) shows up as a statement. An empty plan
  means the database matches.
- Every plan carries a hash of the schema it was made from. With the library
  you can compare it with the database's current hash before you apply a stored
  plan. The command line does not compare it: `apply` plans and runs in one
  go.

See [Detecting drift](docs/detecting-drift-between-a-database-and-its-declared-schema.md).

## Install

Command line, with the Go toolchain:

<!-- #region install-command -->
```
go install github.com/postgres-migration-planner/pgmp/cmd/pgmp@latest
```
<!-- #endregion install-command -->

From a clone of the repository:

```
go build -o pgmp ./cmd/pgmp
```

Library:

```
go get github.com/postgres-migration-planner/pgmp@latest
```

PGMP needs a PostgreSQL server where it may create temporary databases. See
[Temporary databases](docs/temporary-databases-what-the-tool-creates-on-your-server-and-how-to-clean-up.md).

## Command line

Start a schema directory from an existing database:

```
mkdir -p schema
pgmp dump --dsn "postgres://postgres:postgres@localhost:5432/shop" > schema/schema.sql
```

Edit the files, then look at the plan and apply it:

```
pgmp plan  --from-dsn "postgres://postgres:postgres@localhost:5432/shop" --to-dir schema
pgmp apply --from-dsn "postgres://postgres:postgres@localhost:5432/shop" --to-dir schema --allow-hazards INDEX_BUILD
```

Setting the `PGPASSWORD` environment variable overrides the password in the
connection string and is recommended. Commands: `plan` (alias `diff`), `apply`,
`dump`, `version`. Every flag and output format is in the
[command line reference](docs/command-line-reference-commands-flags-and-output-formats.md).

## Library

```go
target, err := diff.DirSchemaSource([]string{"./schema"})
if err != nil {
	return err
}
plan, err := diff.Generate(ctx, diff.DBSchemaSource(db), target,
	diff.WithTempDbFactory(tempDbFactory),
)
```

You apply the plan yourself, so you can take a lock, ask for approval or store
the plan first. See [Using the Go library](docs/using-the-go-library-to-generate-review-and-apply-plans.md)
for a complete program, and
[pkg.go.dev](https://pkg.go.dev/github.com/postgres-migration-planner/pgmp)
for the reference.

## Supported PostgreSQL versions

PostgreSQL 14, 15, 16, 17 and 18. Every version is tested in CI. Versions 13 and
older are not supported. A few features need a recent version: changing the
expression of a generated column in place needs 17, and virtual generated
columns need 18.

## Limits

- **A difference in what no statement is planned for is refused**: rules,
  aggregates, a check constraint that is `NOT ENFORCED`, a column's storage,
  compression and statistics target, the default of a view's column,
  publications, event triggers, collations, privileges changed on what
  PostgreSQL or an extension ships, and more. The error names each one and says
  what to do. What is the same on both sides is not refused, but a plan cannot
  be validated when a table or view needs, for example, your own collation or
  aggregate.
- **An `EXCLUDE` constraint, or a key `WITHOUT OVERLAPS`, is added under a
  lock**, because PostgreSQL has no online way to add one.
- **Partitioned tables and their partitions are refused.**
- **Renaming** an object is a drop and an add.
- A plan is applied statement by statement, not in one transaction. If a
  statement fails, the earlier ones stay applied.
- **Not compared**: roles, subscriptions, the database's own settings and
  privileges, and the names of `NOT NULL` constraints.
- Some migrations are refused or fail validation; the list is in the documents
  below.

See [Migrations the tool refuses](docs/migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md)
and [What a plan does not change](docs/what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

<!-- #region license-and-origin -->
MIT. See [LICENSE.md](LICENSE.md). Parts of this project derive from
pg-schema-diff by Stripe, Inc., used under the MIT license.

PostgreSQL and Postgres are trademarks of the PostgreSQL Community Association
of Canada. This project is not affiliated with or endorsed by it.
<!-- #endregion license-and-origin -->
