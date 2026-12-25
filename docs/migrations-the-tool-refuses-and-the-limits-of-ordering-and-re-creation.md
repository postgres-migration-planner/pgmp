# Migrations the tool refuses, and the limits of ordering and re-creation

Where a migration cannot be planned safely, the tool stops with an error that
names the object, instead of producing a plan that fails later or loses data.
This page lists those cases.

## Refused: no plan is produced

**A change to something no statement is planned for.** The tool reads objects
and properties it cannot create or change, such as rules, aggregates and a
column's storage. A plan that would have to change one, or would lose one on
the way, is refused and names each of them. What they are, when that happens and
what to do then:
[What a plan does not change](what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md).

**A check constraint that is `NOT ENFORCED`** (PostgreSQL 18), added, removed
or changed to or from enforced. A foreign key that is `NOT ENFORCED` is
planned.

**Partitioned tables and their partitions.** A plan against a schema that
contains a partitioned table or one of its partitions fails with
`partitioned tables are not supported`. The tool has no partition support.

**Renaming anything but a table or a column.** The tool identifies the old and
new version of an object by name. A table or a column that could have been
renamed, or a table that could have moved to another schema, is a [stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md).
Any other renamed object is a drop and an add. The indexes and sequences of a
renamed table or column that the target has under another name are renamed with
it.

**A function the plan drops, called by something the tool does not re-create.**
A function is dropped when its signature changes, or when it has to be
re-created (a changed result type or a removed parameter default, for
instance). PostgreSQL refuses to drop a function while anything calls it. These
objects are re-created around it, with their grants, owners, comments and other
state: views, materialized views, SQL-standard function bodies, policies, column
defaults, triggers and extended statistics. These four are deliberately not:

- a table check constraint,
- a generated column,
- an index (an expression or a predicate that calls the function),
- a domain's check constraint.

Re-adding a constraint validates every row of its table (a domain's, of every
table that uses the domain). Re-creating a generated column rewrites its table.
Rebuilding an index takes as long as the table is large and leaves queries
without it in between. So the plan fails, naming the function and the object. A
check constraint that the plan drops, or changes to stop calling the function,
does not block it.

**A generated column that cannot be changed in place.** A changed expression is
planned with `ALTER COLUMN … SET EXPRESSION` (see
[Generated columns](generated-columns-how-a-changed-expression-is-planned-and-when-it-is-refused.md)).
The plan is refused, naming the column, when PostgreSQL cannot do that:

- on PostgreSQL 16 and earlier;
- for a virtual column of a table that has a check constraint before the plan;
- for a virtual column of a table that a publication names (`FOR TABLE`; `FOR
  ALL TABLES` and `FOR TABLES IN SCHEMA` do not prevent it);
- when the column's type changes;
- when the column changes between stored and virtual.

A plain column that becomes a generated one, and the other way round, is
[planned](generated-columns-how-a-changed-expression-is-planned-and-when-it-is-refused.md#making-a-plain-column-a-generated-one-and-back).

**An identity column whose sequence has a name of its own** (`SEQUENCE NAME`).
The plan does not name the sequence, so validation fails.

**Changes to a composite type used by a table column,** other than attributes
that are dropped and attributes added at its end, which
[are changed in place](functions-procedures-types-and-the-objects-that-depend-on-them.md#composite-types-and-domains).
Re-creating the type would mean rewriting every table that uses it, so an
attribute of such a type that is retyped, moved or inserted between others is
refused. The error names every such type, with its table columns and attributes.
A composite type used only by routines or other types is re-created, and its
dependents with it.

**A dropped attribute of such a type, while something reads it that the plan does
not take away before.** PostgreSQL refuses to drop an attribute that is still
read. The plan names each reader, which is one of these:

- a check constraint, a policy, a column default, a generated column or a
  domain's check constraint, also one that the plan changes or drops, unless its
  table is dropped;
- a procedure with a `BEGIN ATOMIC` body, also one that the plan changes or drops;
- an object that the plan does not change, such as one of a schema that is left
  out;
- an object whose own drop has to wait for a change of the table.

Change or drop the reader in a change of its own first.

**A domain whose base type changes while a table column uses it.** An unused
domain, or one used only by routines, is re-created. One used by a table column
is refused.

**Column order, when it is asked to be respected.** By default the order of the
columns of an existing table is ignored. With the library option
`diff.WithRespectColumnOrder()`, a change in order is an error.

## Planned, but the plan fails validation

These shapes are planned, but PostgreSQL refuses the statement, so validation
fails and no plan is returned:

- **A procedure around a function the plan drops.** A procedure whose
  `BEGIN ATOMIC` body or parameter default calls the function is not
  re-created, so the plan fails at the `DROP FUNCTION`.
- **Removing the default of a procedure's parameter.** The procedure is planned
  as `CREATE OR REPLACE`, which PostgreSQL refuses for this change. (A function
  that loses a parameter default is dropped and created again; a function that
  gains a default, or changes its value, is replaced in place.)
- **Changing the type of the default of a polymorphic function parameter**, for
  instance `x anyelement DEFAULT 1` to `DEFAULT 'a'::text`. The function is
  planned as `CREATE OR REPLACE`, which PostgreSQL refuses.
- **A procedure whose signature or `BEGIN ATOMIC` body names such a relation**
  is not re-created around it; the plan fails at the same `DROP`.
- **A plan that drops a procedure whose signature names a view that becomes a
  table** is refused with a dependency cycle.

## Enum values

An enum gains values with `ALTER TYPE … ADD VALUE`, in place. Removing a value
cannot be done in PostgreSQL, so the enum is dropped and created again. If a
column still uses it, validation fails.
