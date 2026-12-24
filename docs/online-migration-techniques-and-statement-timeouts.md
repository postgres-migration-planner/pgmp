# Online migration techniques and statement timeouts

The tool uses the operations PostgreSQL itself provides to change a live
database without a long lock. Not every migration can be made lock-free, and
some need downtime. Where that is the case, a [hazard](migration-hazards-what-each-type-means-and-when-a-plan-carries-it.md)
says so before anything runs. Stateful techniques, like shadow tables, are not
supported.

## Techniques

**Concurrent index builds.** Indexes are created with
`CREATE INDEX CONCURRENTLY` and dropped with `DROP INDEX CONCURRENTLY`, which
do not lock out writes. `--no-concurrent-index-ops` turns this off (the plan
then carries lock hazards).

**Online index replacement.** When an index changes, the old one is renamed to a
temporary name, the new one is built concurrently under the old name, and only
then is the old one dropped. Queries that use the index always have an index
behind them, even while the new one is being built.

**An old index that new values can break goes first.** PostgreSQL rebuilds an
index in the statement that changes the values of a column it reads: a new type,
a new collation or a new generation expression. On rows, the old index can refuse
the new values, and that statement fails. So a dropped or replaced index goes
before the change when:

- it is unique, or belongs to an `EXCLUDE` constraint, and the change can make
  two different values equal (`numeric` to `integer`, a shorter `varchar`, a new
  generation expression);
- its expression or predicate reads the column, and it is not unique or the
  change can make different values equal.

A replaced one is then missing until the new one is built. When it enforced
uniqueness, nothing does so in between, and its drop carries a `CORRECTNESS`
hazard. If the change itself fails, for example by its statement timeout, the
table stays without the index; plan again to continue.

It stays, and is replaced online, when nothing can go wrong:

- the change keeps different values different: a longer `varchar`, `text`, a
  wider integer, `numeric` with at least as many decimals, another collation that
  PostgreSQL ships;
- the index only includes the column (`INCLUDE`), or is not unique and has the
  column as a plain key.

**When the plan cannot tell, a unique index stays.** That is a cast from or to a
type that is not PostgreSQL's own, a collation of your own, or a cast that keeps
values different under an expression, a predicate or an `EXCLUDE` constraint. The
type change then carries a `CORRECTNESS` hazard that names the index. If the
index refuses the new values, the statement fails and changes nothing. Dropping
the index first would let duplicate rows in instead. When you know that values
become equal, drop the index by hand before you plan. A primary key goes first in
any case.

**Prioritized index builds.** Building new indexes comes before dropping old
ones, except an old index that new values can break, and an index that reads a
column the plan drops: it is dropped before the column.

**Primary keys and unique constraints.** The unique index is built
concurrently first. The constraint is then attached to it
(`ADD CONSTRAINT … USING INDEX`), which is quick.

A constraint keeps its deferral (`DEFERRABLE`, `INITIALLY DEFERRED`). PostgreSQL
can alter the deferral in place only for a foreign key, so when it changes, the
index is built again. A unique constraint is replaced online, like an index. A
table cannot have two primary keys, so an old primary key is dropped before the
index of the new one is built: nothing enforces it in between, and the drop
carries a `CORRECTNESS` hazard, as for any other change of a primary key.

**`EXCLUDE` constraints, and keys `WITHOUT OVERLAPS`, have no online way.**
PostgreSQL can neither attach one to an index built before nor add it `NOT
VALID`. `ADD CONSTRAINT` locks the table while the index is built and every row
is checked, and carries an `ACQUIRES_ACCESS_EXCLUSIVE_LOCK` hazard. Its statement
timeout is the usual 3 seconds, so on a large table it fails instead of holding
the lock; raise it with `--statement-timeout-modifier`. A changed constraint is
added under its name before the old one is dropped, so the table is never without
one, unless the old one has to go first: it is a primary key, it reads a column
the plan drops, or new values can break it.

**The replica identity moves before its old index goes.** When it moves to
another index, or its index is replaced, the new index is built first, then
becomes the replica identity, and only then is the old one dropped. The exception
is an index that has to go before the table changes, such as a primary key.

**Online constraints.** Check constraints and foreign keys are added as
`NOT VALID` and then validated (`VALIDATE CONSTRAINT`), which takes a weaker
lock than adding a validated constraint. See
[Check constraints that call functions](check-constraints-that-call-functions-ordering-and-the-correctness-hazard.md)
for the time validation takes.

**Online `NOT NULL`.** Making a column `NOT NULL` normally scans the table
under an access-exclusive lock. The tool adds a temporary
`CHECK (column IS NOT NULL) NOT VALID`, validates it, sets `NOT NULL` (which
PostgreSQL then does without a scan), and drops the temporary check. The
temporary constraint has a generated name that starts with the tool's temporary
prefix. If a valid constraint that says the same already exists, no temporary
one is added.

From PostgreSQL 18 on a `NOT NULL` is a constraint with a name. PostgreSQL makes
the name from the table and the column, and adds a number when the schema has
that name already, so it can depend on the order of the statements. The plan
gives each one the name of the target: a statement says the name where PostgreSQL
might give another one, and a `NOT NULL` that exists under another name is
renamed.

**Enum values.** A value is added with `ALTER TYPE … ADD VALUE`, at the position
the target declares.

**Views and routines.** Replaced in place when PostgreSQL allows
(`CREATE OR REPLACE`); see
[Views](views-materialized-views-and-relations-that-change-kind.md).

**Generated columns.** Changed in place with `SET EXPRESSION`; see
[Generated columns](generated-columns-how-a-changed-expression-is-planned-and-when-it-is-refused.md).

**New tables.** Columns are packed to remove padding (`--data-pack-new-tables`,
on by default), which makes the table smaller. This changes the physical order
of columns in a new table. Changes of column order in existing tables are
ignored.

## Statement and lock timeouts

Every statement carries its own `statement_timeout` and `lock_timeout`, and the
`sql` output and `apply` set them before the statement.

| Statement | Statement timeout | Lock timeout |
|---|---|---|
| Most statements | 3 seconds | 3 seconds |
| Concurrent index build or drop | 20 minutes | 3 seconds |
| Dropping a table | 20 minutes | 3 seconds |
| `ANALYZE` of a column | 20 minutes | 3 seconds |
| `REFRESH MATERIALIZED VIEW` | 20 minutes | 3 seconds |

A short lock timeout means a statement that cannot get its lock fails quickly
instead of queueing behind a long query and blocking everything behind it.

Change them per statement with a pattern (a regular expression matched against
the statement):

```
pgmp plan … \
  --statement-timeout-modifier 'pattern="VALIDATE CONSTRAINT" timeout=20m' \
  --lock-timeout-modifier 'pattern="CREATE TABLE" timeout=10s'
```

If more than one pattern matches, the last one wins.

## Statements of your own

`--insert-statement 'index=1 statement="SELECT pg_sleep(5)" timeout=5s lock_timeout=1s'`
makes a statement of your own the first statement of the plan (the position
counts from 1). It is a
[stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md):
keep its option `run` in the printed plan.
