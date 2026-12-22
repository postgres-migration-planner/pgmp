# Postgres Migration Planner (PGMP)

Command `pgmp`, Go module `github.com/postgres-migration-planner/pgmp`. What it does, its features, install, command line and library: [README.md](README.md). Behaviour rules (what a plan does, refuses and cannot see): [docs/](docs). Set-up, tests, lint, code generation and the steps for a new kind of object: [CONTRIBUTING.md](CONTRIBUTING.md). Nothing from those files is repeated here.

## Directory Structure

```
cmd/pgmp/               # Command line (Cobra): plan, apply, dump, version
pkg/
├── diff/               # Plan generation and validation (the library interface);
│                       # one *_sql_generator.go per kind of object, sql_generator.go
│                       # holds buildSchemaDiff and the shared generators
├── tempdb/             # Temporary database factory used to validate plans
├── schema/             # Public schema API (schema hash)
├── log/                # Logging interface
└── sqldb/              # Queryable database interface
internal/
├── schema/             # The schema model and how it is read from a database
├── queries/            # sqlc queries that read the schema (edit queries.sql, then make sqlc)
├── graph/              # Dependency graph that orders statements
├── pgdump/             # pg_dump integration (the dump command)
├── pgengine/           # PostgreSQL servers started by the tests
├── pgidentifier/       # Identifier checks and generated identifier parts
├── concurrent/, set/, util/   # Small helpers
└── migration_acceptance_tests/  # One *_cases_test.go per kind of object
docs/                   # Behaviour rules
```

## Acceptance test cases

Each case is an old schema, a new schema and what the plan must be:

```go
acceptanceTestCase{
    name:                "test name",
    oldSchemaDDL:        []string{"CREATE TABLE ..."},
    newSchemaDDL:        []string{"CREATE TABLE ... (modified)"},
    expectedHazardTypes: []diff.MigrationHazardType{...},
    expectedPlanDDL:     []string{"ALTER TABLE ..."},  // optional: assert exact DDL
    expectEmptyPlan:     false,                         // optional: assert no changes
    planOpts:            []diff.PlanOpt{...},           // optional: custom plan options
}
```

Run one file, for example `go test ./internal/migration_acceptance_tests/... -run TestIndexTestCases`.

## Conventions

- Wrap errors with `fmt.Errorf` and `%w`; the error is the last return value.
- Tests use `testify/assert` and `testify/require`, are table-driven, and share PostgreSQL servers through `pgengine`.
