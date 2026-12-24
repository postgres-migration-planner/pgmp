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

## Making a plain column a generated one, and back

PostgreSQL has no statement that makes a plain column a generated one. The
column is dropped and added again, with the new expression for every row. The
values that it held are lost, so this is a
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md)
with the one option `drop-and-create`. The column becomes the last one of the
table.

What reads the column is dropped before that and created again after it:
indexes, constraints, foreign keys, extended statistics, triggers, the table's
own policies, views, materialized views and functions with a `BEGIN ATOMIC`
body, with their grants, comments and other state. So are the grants on the
column itself. A policy of another table that reads the column is not, and
neither is a procedure with a `BEGIN ATOMIC` body: PostgreSQL then refuses the
drop and the plan fails validation.

A stored generated column becomes a plain one with `ALTER COLUMN … DROP
EXPRESSION`. The values stay, and so does everything that reads the column. It
is refused on PostgreSQL 14, where the column would go on depending on the
functions and types of the expression: dropping one of them later would drop the
column, with its values and without an error.
PostgreSQL has no such statement for a virtual column, whose values are not
stored: it is dropped and added again too, and is the same stop.

## When the plan is refused

Where PostgreSQL cannot do the change in place, the plan is refused and names
the column. The cases are listed in
[Migrations the tool refuses](migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md).
