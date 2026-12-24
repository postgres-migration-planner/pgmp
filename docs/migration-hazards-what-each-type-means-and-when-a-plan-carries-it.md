# Migration hazards

A hazard is a warning attached to one statement of a plan. It names a risk the
statement carries that the plan cannot remove. `plan` prints hazards; `apply`
refuses to run a plan that carries a hazard you did not allow.

A hazard-free statement is one the tool has no warning for. That is not a
guarantee: see
[What a plan does not change](what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md)
for a rewrite the plan cannot predict.

## The twelve types

Each type is listed with when the plan carries it.

### Locks

#### `ACQUIRES_ACCESS_EXCLUSIVE_LOCK`

A statement locks out reads and writes for a time that grows with the data:

- a column type change that rewrites the table;
- a change between logged and unlogged;
- adding a stored generated column or changing its expression (or the
  expression of a virtual `NOT NULL` column);
- adding a `NOT NULL` or a check constraint to a domain (every table that uses
  it is scanned);
- adding an `EXCLUDE` constraint, or a primary key or unique constraint
  `WITHOUT OVERLAPS`;
- dropping an index without `CONCURRENTLY`.

#### `ACQUIRES_SHARE_LOCK`

An index is created without `CONCURRENTLY` (`--no-concurrent-index-ops`):
writes to the table wait for the build.

#### `ACQUIRES_SHARE_ROW_EXCLUSIVE_LOCK`

A foreign key has to be added already valid, which locks writes to both
tables. The tool adds a foreign key as `NOT VALID` and validates it wherever
PostgreSQL allows.

### Data and results

#### `NEEDS_DECISION`

The step can lose or distort data, or has more than one meaning. The plan holds a
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md)
with the options, and `apply` does not run it. This type cannot be allowed.

#### `CORRECTNESS`

What the statement does depends on your rows or on what else uses the database,
and the plan cannot check that:

- the drop of a unique index or constraint that has to go before its replacement
  is built, such as a primary key or an index that new values can break: until
  the new one is built, duplicate rows are accepted and `ON CONFLICT` on those
  columns fails;
- a type change under a unique index that the new values might not satisfy: the
  statement then fails and changes nothing (for both, see
  [Online migration techniques](online-migration-techniques-and-statement-timeouts.md#techniques));
- a change of replica identity, which changes what logical replication sends;
- a function replaced under a check constraint that calls it, whose stored rows
  are not rechecked (see
  [Check constraints that call functions](check-constraints-that-call-functions-ordering-and-the-correctness-hazard.md)).

#### `HAS_UNTRACKABLE_DEPENDENCIES`

The tool cannot see everything that uses an object:

- a function in a language other than SQL;
- a procedure;
- a domain that is re-created;
- a sequence with no owner that is dropped;
- an extension that is dropped.

### Indexes and performance

#### `INDEX_BUILD`

A concurrent index build: it uses CPU and takes a while, but does not lock out
writes.

#### `INDEX_DROPPED`

An index is dropped. Queries that used it may slow down. An online replacement
carries it too, on the drop of the old index.

#### `IMPACTS_DATABASE_PERFORMANCE`

- A statement that reads many rows without blocking: the `ANALYZE` that follows
  a column type, collation or stored generated expression change.
- A statement after which queries may be planned worse: dropping extended
  statistics, also when they are created again.

### Access and other changes

#### `AUTHZ_UPDATE`

Access changes:

- a grant or revoke or an owner change on an existing object;
- a policy added, removed or altered;
- row-level security enabled, disabled, forced or un-forced.

#### `UPGRADING_EXTENSION_VERSION`

An extension is upgraded to a newer version. The statement is an option of a
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md).

#### `IS_USER_GENERATED`

The statement was inserted with `--insert-statement`. It is the option of a
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md).

## Allowing hazards

```
pgmp apply … --allow-hazards INDEX_BUILD,AUTHZ_UPDATE
```

The list is case-insensitive and its order does not matter. Without a hazard
in the list, `apply` prints the plan, names the statements that carry
disallowed hazards, and stops before running anything.

## Hazards are data

In the JSON output and in the library every statement carries its hazards as a
list of `{type, message}` pairs, so a pipeline can apply its own policy to a
plan before anything runs.
