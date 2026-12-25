# How a plan is validated, and what validation proves

Every plan is checked before it is returned. The tool does not trust its own
statements: it runs them on a scratch copy and looks at the result.

## The steps

1. The tool creates a temporary database on the server (see
   [Temporary databases](temporary-databases-what-the-tool-creates-on-your-server-and-how-to-clean-up.md)).
2. It rebuilds the current schema in that database.
3. It runs every statement of the plan on it, in order. Timeouts of the plan
   are ignored; each statement gets a 10 second limit instead.
4. It reads the schema of the temporary database back and compares it with the
   target schema **as it was read from its source** (the schema files or the
   target database).
5. If anything differs, or any statement fails, no plan is returned. The error
   lists the differences and the plan that failed.

The generator takes no part in the comparison. A difference the generator has
no statement for, or one it loses when it creates an object, fails the plan.

Validation can be switched off (`--disable-plan-validation`, or
`diff.WithDoNotValidatePlan()` in the library). Do this only if you accept
everything listed under "Only validation checks routine bodies" below.

A plan with [stops](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md)
goes through these steps once for each option of the stop that has the most, so
that every option is in one of the runs. Each option of the stop of a table that
disappears holds the rest of the plan, so every path through those stops goes through
these runs. The option that drops and creates a column that could have
been renamed is also run by itself. What a person has to write is filled
with a value that fits.

## What validation does not prove

- That the rows survive. The temporary database has none, so a rename and a drop
  with a create give the same result.
- That the rows satisfy the plan. A constraint, a unique index or a type
  expression can still fail on them.

## What the comparison leaves out

- The order of a table's columns, unless the plan is asked to respect it
  (library option `diff.WithRespectColumnOrder()`).
- How the default of an added column is stored for the rows that existed
  before it.
- Whether an index is valid.
- Privileges. The roles of your database do not exist in the temporary
  database, so `GRANT` and `REVOKE` statements are skipped there and are not
  compared.
- The printed text of a function or a view. Their canonical form is compared,
  because PostgreSQL does not always print a definition the same way twice.
- What no statement is planned for (rules, aggregates, a column's storage and
  the rest of
  [What a plan does not change](what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md)).
  The temporary database is rebuilt without these. A plan that would change one
  is refused before validation starts. When something else in the schema needs
  one, the rebuild fails and names the statement; see
  [When validation cannot run](what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md#when-validation-cannot-run).

## Only validation checks routine bodies

PostgreSQL checks the body of a function or procedure when it is created
(setting `check_function_bodies`). A PL/pgSQL body has the types of its
variables resolved, including `%TYPE` and `%ROWTYPE`. A SQL function with a
string body has its queries analysed. Every relation and type they name must
already exist. PostgreSQL records none of these references where the tool can
order by them, and an order that satisfies all of them does not always exist:
a table whose column default calls a function whose body declares a variable of
that table's row type needs each of them before the other.

So a plan that creates, replaces or re-creates a routine does what `pg_dump`
does:

- it runs `SET check_function_bodies = off` right before the first such
  statement and `RESET check_function_bodies` right after the last one. These
  two statements are part of the plan and are applied with it;
- validation then checks the body of every routine the plan creates, with the
  check on, by calling the validator of its language once the whole plan has
  run. A body that names something the migrated schema does not have fails the
  plan.

This is the only place those bodies are checked. With validation disabled, a
wrong routine body is checked nowhere.

A SQL-standard body (`BEGIN ATOMIC`) is different: PostgreSQL analyses it at
`CREATE` whatever the setting and records what it reads, so the tool orders it
after those objects and no deferred check is needed.

The schema files themselves are run with the check on when the tool reads them,
so a body in your own files that names something missing is reported at that
point.

## Failure example

A target schema file that declares a function with a body that names a missing
table stops at the read:

```
Error: generating plan: getting new schema: running DDL (from schema/functions.sql): ERROR: relation "missing_table" does not exist (SQLSTATE 42P01)
```
