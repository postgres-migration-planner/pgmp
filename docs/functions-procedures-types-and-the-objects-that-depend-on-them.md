# Functions, procedures, types and the objects that depend on them

PostgreSQL will not drop or change a function, a type or a view while
something else uses it. The tool reads those dependencies from the catalog and
plans the whole chain: it creates things in an order that works, and
re-creates dependents around a change that cannot be made in place.

## Functions and procedures

- **In place when possible.** A changed body, or an added or changed parameter
  default, is `CREATE OR REPLACE`.
- **Dropped and created again when PostgreSQL requires it.** A changed result
  type, a renamed `OUT` parameter, or a parameter that lost its default.
  The new function keeps its grants, comment and owner.
- **SQL-standard bodies (`BEGIN ATOMIC`).** PostgreSQL records what the body
  reads. The function is created after those objects, and is dropped and
  created again around a change to a column it reads (a changed type, a dropped
  column) or to a view or materialized view it reads that is re-created.
- **A stored expression of a table's row type.** Since the releases of
  2026-11-12 (14.25, 15.20, 16.16, 17.12, 18.7) PostgreSQL refuses to add a column
  that gives the rows a value (a default, an identity, a generated column), or to
  change the type or the generation expression of any column, while a
  SQL-standard body or a parameter default holds an expression of the table's row
  type, such as a parameter that the body uses. On such a server the function is
  dropped and created again around the change. A procedure is not, and the plan
  fails validation.
- **Canonical comparison.** Two functions are the same function when their
  definitions are the same after PostgreSQL has printed them back, so the plan
  reports no change between two databases that hold the same function.
- **Bodies the tool cannot follow.** PostgreSQL does not record what the body
  of a PL/pgSQL function or of a procedure reads. Creating or replacing a
  function in a language other than SQL, or a procedure, carries a
  `HAS_UNTRACKABLE_DEPENDENCIES` hazard: the tool cannot promise the functions
  it calls are ordered before it. Their bodies are checked by validation; see
  [How a plan is validated](how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves.md).

## What is re-created around a dropped function

When a function has to be dropped and created again, these objects that call
it are re-created around it, with their grants, owners, comments and other
state: views, materialized views, SQL-standard function bodies, policies,
column defaults, triggers and extended statistics. Four kinds are not, and the plan is refused
instead; see
[Migrations the tool refuses](migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md).

## Composite types and domains

- A composite type is created before the functions, procedures, tables and
  other composite types that use it, and dropped after them. Its attributes may
  be other composite types, arrays of them, domains, or the row type of a
  table or a view.
- A table uses a type when PostgreSQL records it (`pg_depend`) for one of the
  table's columns, constraints, column defaults, generation expressions,
  indexes, policies or triggers. No other table is ordered against the type.
- Attributes added at the end of a composite type are added in place
  (`ALTER TYPE … ADD ATTRIBUTE`), whatever uses the type. They are `NULL` in the
  values that a table holds.
- Any other change of the attributes re-creates the type and, with it, the
  functions and procedures that use it. It is refused for a type used by a table
  column.
- A domain is created after the domains its base type and its check
  constraints name, and dropped before them. A check names a domain when
  PostgreSQL records it for that constraint, as a `::regtype` constant does. It is
  created after the sequences its default and its check constraints name
  (`nextval('s')`), and dropped before them. A
  domain whose base type or collation changes is dropped and created again,
  and carries a `HAS_UNTRACKABLE_DEPENDENCIES` hazard.
- A table is created after the functions its column defaults call.

## Column order in a new table, and in an added column

Columns added to an existing table are added in the target's physical order,
except that a generated column is added after the columns it reads. Column
order changes in existing tables are ignored by default.

## Ordering limits

See [Migrations the tool refuses](migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md)
for the cases where the order cannot be built.
