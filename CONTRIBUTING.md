# Contributing

Bug reports, feature requests and pull requests are welcome. Open an issue
first for anything larger than a small fix, so the approach can be agreed
before the work is done.

## Set-up

1. Install Go (the version in `go.mod`).
2. Install PostgreSQL (14 to 18) so that `postgres` and `initdb` are on your
   `PATH`: the tests start their own server. Or install Docker and use the
   image described below.
3. *(Optional)* Install [golangci-lint](https://github.com/golangci/golangci-lint)
   and [sqlfluff](https://github.com/sqlfluff/sqlfluff) for linting.

## Making a change

1. Fork the repository and clone it.
2. Make the change. Where a change adds a kind of object or a kind of
   migration, add [acceptance tests](internal/migration_acceptance_tests): each
   case has an old schema, a new schema, the hazards expected and, where it
   matters, the exact statements. Behaviour rules belong in [`docs/`](docs).
3. Test it.

   Tests of one package or one acceptance file:

   ```bash
   go test ./pkg/diff/...
   go test ./internal/migration_acceptance_tests/... -run TestIndexTestCases
   ```

   The whole suite, against PostgreSQL 15 in a container (replace `15` with any
   of 14 to 18):

   ```bash
   docker build -t pgmp-test-runner -f ./build/Dockerfile.test --build-arg PG_VERSION=15 .
   docker run pgmp-test-runner
   ```

4. Lint, and regenerate code if you changed `internal/queries/queries.sql`:

   ```bash
   make lint
   make code_gen
   ```

5. Open a pull request.

## Adding support for a new kind of object

1. Add the type to `internal/schema/schema.go`.
2. Add a query to `internal/queries/queries.sql` and run `make sqlc`.
3. Read it in `internal/schema`, with tests.
4. Add the diff in `buildSchemaDiff` (`pkg/diff/sql_generator.go`).
5. Generate its SQL in `pkg/diff`.
6. Take it out of the `GetUnmodelledObjects` query, which names what the model
   does not hold so that a plan refuses to change it. A property of an object
   that is still not read belongs there.
7. Add acceptance tests.
8. Say in `docs/` what it does and what it refuses.
