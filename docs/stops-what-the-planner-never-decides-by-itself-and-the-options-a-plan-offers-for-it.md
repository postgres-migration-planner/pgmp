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

Candidate — a new table that a table which disappears could have become: one of the same schema with a column of the same name, or one of the same name with a column of the same name in another schema.

Candidate of a column — a new column of the same table into which a statement can turn the one that disappears.

- A table that disappears while a candidate appears MUST be a stop.
- The stop of a table MUST have an option for each candidate.
  - Where the stops of tables would have more paths than `maxRenamePaths`
    (`pkg/diff/ambiguous_renames.go`), `drop-and-create` is the only option of each of them.
    Reason: each path holds the rest of the plan once more and is validated in a temporary database of its own, and
    their number grows faster than exponentially with the tables that disappear.
- The option for a candidate of the same schema MUST be named `rename-to` and the candidate, as in
  `rename-to "public"."orders"`.
- The option for a candidate in another schema MUST be named `set-schema-to` and the candidate, as in
  `set-schema-to "archive"."orders"`.
  - The rules about a rename below hold for it.
  - It also creates the schema where the plan is to create it.
- The stop of a table MUST have the option `drop-and-create`.
- The planner MUST NOT leave out the option of a candidate because another one is more similar.
  Reason: the planner that picks the pair has picked the option.
- The options of the candidates MUST come in the order of similarity, the most similar first.
  - A pair of tables MUST count as more similar for each column that both have under the same name.
  - A pair of tables MUST count as more similar once more for each such column of the same type.
  - A pair of tables MUST count as more similar for each foreign key that the candidate keeps.
  - A foreign key of the table MUST count as kept where the candidate has one of the same definition.
  - A foreign key of the table that references the table itself MUST count as kept where the candidate has one of
    the same definition that references the candidate.
  - A foreign key of another table that referenced the table MUST count as kept where it references the candidate
    under the same constraint name.
    Reason: a new table of the same columns whose key references another table is not where the rows belong.
- Each option of the stop of a table MUST hold the rest of the plan, made from the schema that the option leaves.
  Reason: a rename moves every foreign key, view, policy and rule that points at the table, so the options do not
  lead to one schema.
- The stop of another table that disappears MUST be inside each option of the first, with the candidates that the
  option leaves free.
- `drop-and-create` MUST drop the table without a stop of its own for the drop.
- A renamed table MUST be compared with the target again, so that a column that was renamed in it has a stop of its
  own.
- A column that disappears while a candidate appears MUST be a stop.
- The stop of a column MUST have an option for each candidate, named `rename-to` and the column, as in
  `rename-to "amount"`.
  - Where the stops of columns that share candidates would have more paths than `maxRenamePaths`,
    `drop-and-create` is the only option of each of them.
    Reason: each path is planned and validated in a temporary database of its own.
- The stop of a column MUST have the option `drop-and-create`.
- Where the new type does not hold every value, the option of the candidate MUST also change the type with an
  expression that a person writes.
- A generated column MUST be a candidate only of one with the same type and expression.
- The candidates of a column MUST come in the order of similarity, where the kept values and the type count most.
- The stop of another column that disappears MUST be inside each option of the first where the two share candidates,
  directly or through other columns, with the candidates that the option leaves free.
- The stops of columns that share no candidate MUST come after one another.
- Every path through the stops of columns that share candidates MUST lead to one schema.
  Reason: the rest of the plan is then there once, after them.
  - That schema has no foreign key, check constraint or index that the target does not have where the paths
    leave them different.
    Reason: PostgreSQL checks them against the rows, and those of a new column can fail where the target does not ask.
- `drop-and-create` MUST drop the column, and compute a stored generated column that read it again, without a stop of
  their own.
- Another step of a path that is a stop MUST be one inside the option.
- A possible rename that does not reach the target MUST NOT be an option.
- The comment of `drop` or `drop-and-create` MUST name every possible rename that is not an option, give the reason
  (a view that still has the new name, or too many paths, for example) and say that the rename can be a change of its
  own.
- A plan that fails with its possible renames of columns MUST be made once more without any of them.
  Reason: what a dropped object takes along can be something that no statement is planned for on a renamed one.
- Where `drop-and-create` does not reach the target, the comment of each option that renames MUST give the reason.
  - Where no option renames, the plan fails with that reason.

A column that is created fills the rows with the default of the target. It keeps
the old default, or none, when the new one draws from a sequence or calls a
function that the same plan creates; the comment of the option says so.

## In the plan

Path — the options that a person keeps, one for each stop on the way, in the order of the plan, where a stop inside a kept option comes before the stops after that option.

```sql
-- pgmp:stop 1 column "public"."orders"."total"
DO $pgmp$ BEGIN RAISE EXCEPTION USING MESSAGE = 'decide about column "public"."orders"."total": …'; END $pgmp$;
-- pgmp:option rename-to "amount"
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
- Every path MUST be part of the validation.

A stop is resolved by editing the printed plan: keep the statements of one option
and remove the failing statement and the other options. A stop inside the kept option
is resolved the same way; one inside a removed option goes with it. The planner has no
command that reads the edited plan.

```sql
-- pgmp:stop 1 table "public"."a"
DO $pgmp$ BEGIN RAISE EXCEPTION USING MESSAGE = 'decide about table "public"."a": …'; END $pgmp$;
-- pgmp:option rename-to "public"."c"
ALTER TABLE "public"."a" RENAME TO "c";
-- pgmp:stop 2 table "public"."b"
DO $pgmp$ BEGIN RAISE EXCEPTION USING MESSAGE = 'decide about table "public"."b": …'; END $pgmp$;
-- pgmp:option rename-to "public"."d"
ALTER TABLE "public"."b" RENAME TO "d";
-- pgmp:option drop-and-create
-- Loses the data of table "public"."b".
CREATE TABLE "public"."d" ("id" integer);
DROP TABLE "public"."b";
-- pgmp:end 2
-- pgmp:option rename-to "public"."d"
…
-- pgmp:option drop-and-create
…
-- pgmp:end 1
```

- A stop inside an option MUST have the next number of all the stops of the printed plan.
- An option mark MUST belong to the innermost stop whose end mark has not come yet.
- In the `pretty` format a stop inside an option MUST be one tab further in than the option.
- In the `json` format a stop inside an option MUST be a statement of the option's `statements`
  with its own `stop`.
- In an option, a statement MUST count as a stop only where its `StoredData` is a `*Stop`.
  Reason: the statements of an option make no claim about the stored data, as whoever keeps the option decides about
  it.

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
