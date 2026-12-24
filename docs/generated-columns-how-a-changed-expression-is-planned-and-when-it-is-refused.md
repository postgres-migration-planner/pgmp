# Generated columns

The schema model holds generated columns: `GENERATED ALWAYS AS … STORED`, and
`VIRTUAL` on PostgreSQL 18. They are planned and validated like other columns.

## Adding one

Adding a stored generated column computes the expression for every existing
row, so it rewrites the table and carries an `ACQUIRES_ACCESS_EXCLUSIVE_LOCK`
hazard. A virtual column is computed on read; adding it rewrites nothing. A
generated column is added after the columns it reads, whatever their position
in the target.

## Changing the expression, in place

A changed expression is planned as `ALTER COLUMN … SET EXPRESSION`, in this
order:

1. A check constraint that needs the old values is dropped first.
2. The expression is changed.
3. A `NOT NULL` or a check constraint that needs the new values follows.
4. For a stored column, its statistics are collected again (`ANALYZE`, hazard
   `IMPACTS_DATABASE_PERFORMANCE`), because the change removes them.

For a stored column the change is a
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md),
because every row gets another value.

`SET EXPRESSION` needs PostgreSQL 17 or later. The change of a stored column
carries `ACQUIRES_ACCESS_EXCLUSIVE_LOCK`: the table is rewritten while it is
locked. The change of a virtual `NOT NULL` column carries it too, because
PostgreSQL reads every row to check the new expression. A nullable virtual
column changes without a hazard.

A dropped or replaced index that is unique, or whose expression or predicate
reads the column, is dropped before the change; see "An old index that new values
can break goes first" in
[Online migration techniques](online-migration-techniques-and-statement-timeouts.md#techniques).

## When the plan is refused

Where PostgreSQL cannot do the change in place, the plan is refused and names
the column. The cases are listed in
[Migrations the tool refuses](migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md).
