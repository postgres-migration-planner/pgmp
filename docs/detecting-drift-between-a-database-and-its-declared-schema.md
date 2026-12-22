# Detecting drift between a database and its declared schema

Drift is any difference between a live database and the schema you declared,
including changes made by hand.

## An empty plan means no drift

The tool reads the database as it is and compares it with the declaration. A
plan that is empty means the database matches. Anything else in the plan is
either a change you declared and have not applied, or drift.

Drift is visible for everything the schema model holds, including things people
change by hand in production:

- ownership (`OWNER TO`), privileges and default privileges;
- comments;
- table persistence (logged or unlogged), replica identity, row-level security
  settings and storage parameters;
- whether a materialized view is populated;
- the enabled state of a trigger;
- a check constraint or a foreign key that is `NOT VALID`.

Drift in something the tool reads but has no statement for, such as a column's
storage or a rule, makes `plan` fail with an error that names it.

Run `plan` on a schedule, or in CI against a staging copy, and treat a
non-empty plan as an alert. The exit status of `plan` is zero in both cases;
read the output (`--output-format json` gives an empty `statements` list).

The few things that are not compared at all are listed in
[What a plan does not change](what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md).

## The schema hash: has the database changed since the plan?

Every plan carries `CurrentSchemaHash`, a hash of the schema of the database it
was generated from (`current_schema_hash` in the JSON output). Use it when a
plan is reviewed or stored and applied later: read the hash of the database
again just before applying, and refuse to apply if it differs, because the plan
was made for a database that no longer exists.

In the library:

```go
hash, err := schema.GetSchemaHash(ctx, db) // pkg/schema
if hash != plan.CurrentSchemaHash {
    // the database changed after the plan was generated
}
```

Pass the same `GetSchemaOpt`s (`schema.WithIncludeSchemas`,
`schema.WithExcludeSchemas`) that the plan used.

The hash covers everything the tool reads, including the populated state of
materialized views and what no statement is planned for. It does not cover the role that reads the schema or the
server version, which describe the session and the server and not the schema.

The command line prints the hash but does not compare it: `apply` generates the
plan and runs it in one go.
