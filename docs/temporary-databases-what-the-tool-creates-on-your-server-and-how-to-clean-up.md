# Temporary databases: what the tool creates on your server

The tool needs a scratch database for two jobs: reading the schema out of SQL
files (it runs them and reads the catalog), and validating a plan. It creates
these databases on a PostgreSQL server you point it at, and drops them when it
is done.

## Which server

- If either side of the plan is a database (`--from-dsn`, `--to-dsn`), the
  tool uses that server.
- If both sides are directories, pass `--temp-db-dsn`. Without a server the
  tool stops with an error: it cannot read SQL files without one.
- For `apply` and `dump`, the database you migrate or dump is also the server.

The role you connect as needs the right to `CREATE DATABASE` on that server.
The tool connects to the database named in the connection string to issue the
command (library default: `postgres`).

## What is created

- A database created from `template0`, so it contains no objects of your own.
  Its name is the tool's temporary prefix plus a UUID.
- Inside it, a metadata schema with one table holding the time the database was
  created. The schema is excluded from plans.
- Nothing is created in your own databases.

A plan creates one such database for each side that is a directory, and one
for validation. Each is dropped when its step ends.

Creating and dropping one may take a minute each, which a busy server still
meets. In the library the limits are `tempdb.WithCreateTimeout` and
`tempdb.WithDropTimeout`. A limit holds for that one statement; it is not left
on a connection.

## If one is left behind

A killed process can leave a temporary database behind, and so can a drop that
takes longer than its limit: the error then names the database. They are small. To
clean up, drop every database whose name starts with `pgmp_tmp_`; read its
creation time from the table `pgmp_tmp_metadata.metadata` to apply an age
limit. Databases left by versions before the rename start with
`pgschemadiff_tmp_`, and their metadata schema is that prefix followed by
`metadata`.

The prefix, schema and table names are constants of the `tempdb` package
(`DefaultOnInstanceDbPrefix`, `DefaultOnInstanceMetadataSchema`,
`DefaultOnInstanceMetadataTable`) and can be changed in the library with
`tempdb.WithDbPrefix`, `tempdb.WithMetadataSchema` and `tempdb.WithMetadataTable`.

## Library

`tempdb.NewOnInstanceFactory` builds the factory the plan generator needs
(`diff.WithTempDbFactory`). Another implementation of `tempdb.Factory` may
create the databases anywhere else, for example in a disposable container.
See [Using the Go library](using-the-go-library-to-generate-review-and-apply-plans.md).
