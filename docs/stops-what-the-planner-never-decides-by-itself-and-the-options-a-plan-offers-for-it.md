# Stops: what the planner never decides by itself

Two schemas do not say everything. A column that disappears while another one
appears was renamed, or it was dropped and a new one was added. The schemas
look the same in both cases, and the rows do not. Where that is so, the plan
holds a question in place of a statement.

Stop — a step that can lose or distort data, or that has more than one meaning.

Option — one way to go on, with every statement that depends on the choice.

## What the planner takes

- The planner MUST take exactly two schemas: the current one and the target.
- The planner MUST NOT read a version control system, a file of intent or a
  mark in either schema.
- The planner MUST NOT accept a third input that says what a change means.
- The planner MUST turn everything that can lose data or is ambiguous into a
  stop.
- The planner MUST NOT choose an option of a stop by itself.
  Owner's decision, 2026-12-23: <https://github.com/pinqween/database/issues/2558>.

## What is a stop

- The kinds of stop MUST be one closed set of types in the code
  (`pkg/diff/stop.go`).
- The code that writes a statement MUST say what it does to the stored data: it
  keeps it, or it is a stop (`Statement.StoredData`).
- A statement about which nothing is said MUST be a stop.
- A statement inserted with `--insert-statement` MUST be a stop. Reason: the planner
  does not read what it does.
- The claim MUST be about the statement itself. What a function, a trigger or a
  foreign key action does later, when somebody writes a row, is the target's own rule.
- What a materialized view holds MUST NOT count as stored data. Reason: its query
  gives it again.
- A dropped table or column MUST be a stop.
- A dropped sequence or identity MUST be a stop.
  - A sequence that goes with its column or table is part of the stop of that
    one.
- A dropped extension MUST be a stop. Reason: its own tables go with it, and the
  schema model does not hold them.
- An extension that changes its version MUST be a stop. Reason: the update runs a
  script that the planner does not read.
- A stored generated column whose expression changes MUST be a stop. Reason: every
  row gets another value.
- A plain column that becomes a generated one, and a virtual column that becomes a
  plain one, MUST be a stop. Reason: PostgreSQL can only drop the column and add it
  again.
- A change of type MUST be a stop unless the table
  `valuePreservingTypeChanges` (`pkg/diff/value_change.go`) has it.
  - A change of the type of a column that stays generated is
    [refused](migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md)
    instead.
- A column that exists and gets an identity, or a default that draws from
  another sequence, MUST be a stop.
- A new default of a column that exists, or of a domain, MUST be a stop unless every
  function that it calls is known to draw from no sequence
  (`GetDefaultsThatDrawNothing` in `internal/queries/queries.sql`).
  - A default that only draws, from the sequence that the old one only drew from,
    gives the values that the old one would.
- A dropped default of a column MUST be a stop where the default of its domain is not
  known to draw from no sequence. Reason: the column takes that one then.
- A sequence or an identity whose limits, start, increment or cycle change MUST
  be a stop.
- A table or a sequence that becomes unlogged, and an unlogged sequence of a new
  identity of a table that exists, MUST be a stop.
  Reason: PostgreSQL empties it after a crash.

## Renamed, or dropped and created

- A table that disappears while one of the same schema with a column of the same
  name appears MUST be a stop with the options `rename` and `drop-and-create`.
- A table that disappears while one of the same name with a column of the same name
  appears in another schema MUST be such a stop, with the option `set-schema` in
  place of `rename`.
  - The rules about a rename below hold for it.
  - `set-schema` also creates the schema where the plan is to create it.
- A column that disappears while one appears in its table MUST be such a stop too.
  - Where the new type does not hold every value, `rename` also changes the type
    with an expression that a person writes.
  - A generated column fits only one with the same type and expression.
- Both options MUST lead to the same schema.
  Reason: the rest of the plan is then right after each.
- A renamed table MUST be compared with the target again, so that a column that
  was renamed in it has a stop of its own.
- Where several dropped objects fit several new ones, the plan has a stop for the
  most similar pairs, and the comments of both its options MUST name the other
  pairs.
  - A pair of tables MUST count as more similar for each column that both have
    under the same name, once more where its type is the same, and for each
    foreign key that the added table keeps.
  - A foreign key MUST count as kept where the added table has one of the same
    definition, or where another table that referenced the dropped table
    references the added one under the same constraint name.
    Reason: a new table of the same columns whose key references another table
    is not where the rows belong.
- Where two renames could be the two crosswise ones, the comments MUST say that
  keeping both can swap the values.
- A possible rename that does not reach the target MUST NOT be an option. The
  comment of `drop` MUST name it, give the reason (a view that still has the new
  name, for example) and say that the rename can be a change of its own.
- A plan that fails with its possible renames MUST be made once more without any of
  them. Reason: a dropped table takes along what no statement is planned for, such
  as a rule, and a renamed one keeps it.
- Where `drop-and-create` does not reach the target, the comment of `rename` MUST
  give the reason.

A column that is created fills the rows with the default of the target. It keeps
the old default, or none, when the new one draws from a sequence or calls a
function that the same plan creates; the comment of the option says so.

## In the plan

```sql
-- pgmp:stop 1 column "public"."orders"."total"
DO $pgmp$ BEGIN RAISE EXCEPTION USING MESSAGE = 'decide about column "public"."orders"."total": …'; END $pgmp$;
-- pgmp:option rename
ALTER TABLE "public"."orders" RENAME COLUMN "total" TO "amount";
-- pgmp:option drop-and-create
-- Loses the data of column "public"."orders"."total".
ALTER TABLE "public"."orders" ADD COLUMN "amount" numeric(12,2) NOT NULL;
ALTER TABLE "public"."orders" DROP COLUMN "total";
-- pgmp:end 1
```

- A stop MUST begin with a statement that fails when it is run.
- An option MUST be complete: a plan with one option of each stop and without the
  failing statements reaches the target.
  - A part in angle brackets, `<expression>` or `<next value>`, is for a person
    to write.
- An option that loses data MUST say so in a comment.
- Every option MUST be part of the
  [validation](how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves.md).

A stop is resolved by editing the printed plan: keep the statements of one option
and remove the failing statement and the other options. The planner has no command
that reads the edited plan.

- A printed plan MUST be made and applied in one landing, with no other change of the
  schema in between. Reason: the printed statements do not check that the database
  still has the schema that they were made from.
- Whoever applies it SHOULD compare the schema of the database with the target
  before and after.

`psql` goes on after a statement that fails. Run a printed plan with
`ON_ERROR_STOP`, so that a stop which was left in it stops the rest.

## Applying

- A stop MUST be a [hazard](migration-hazards-what-each-type-means-and-when-a-plan-carries-it.md)
  of the type `NEEDS_DECISION`.
- `pgmp apply` MUST refuse a plan with a stop before its first statement.
- `--allow-hazards` MUST NOT allow a stop.
  - `DELETES_DATA` and `NEEDS_DECISION` as its value are an error.
    Reason: one word would consent to every loss of a plan at once.

## Next values

- `after-existing-values` MUST go on past the values that the rows of the
  column have when the statement runs.
- `stated-next-value` MUST fail when a row has reached the number.
  - Where nothing says which rows hold the values of a sequence, as with a
    default that computes with it, no row is compared.
- `keep-next-value` leaves the next value of a sequence that changes as it is. It
  is an option only while the new limits hold the old start value.
