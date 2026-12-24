# Row-level security policies: order and changes

A policy's expressions can name functions and relations. PostgreSQL resolves
those names when the policy is created, so the plan must create the policy
after them and drop it before them. The tool keeps one rule: **policies are
ordered by what they name, and nothing is ordered by a policy.**

## Where a policy's statements run

A table's policies are written together, after the table's own statements and
after every function and relation their expressions name. No other statement
waits for them, with one exception: on an existing table, the drops of the
table's columns.

So a table's indexes, constraints and triggers, and a routine whose
`BEGIN ATOMIC` body reads the table, are ordered by the table and not by its
policies.

## A changed policy is changed whole

A policy that changes is changed in one step:

- by one `ALTER POLICY`, or
- when `ALTER POLICY` cannot express the change (its command, or whether it is
  permissive or restrictive), by `DROP POLICY` immediately followed by
  `CREATE POLICY`.

On an existing table this runs after the columns the new expression reads are
added and before the columns only the old expression reads are dropped. A
policy that stops reading a dropped column is therefore altered, not
re-created.

## Around a function or a relation that is re-created

A policy re-created around a function the plan drops and creates again is
dropped before that function and created by the same step.

A policy that reads a view, a materialized view or a table the plan drops and
creates again, before the plan and after it, is treated the same way, whether
or not its own definition changes: it is dropped before the relation is
dropped and created by the same step, after the relation exists again.

## Enabling and forcing row-level security

`ENABLE ROW LEVEL SECURITY` and `FORCE ROW LEVEL SECURITY` on an existing table
run after every policy the policy step creates.

## Exception: a column whose type changes

A re-created policy whose old expression reads a column whose type the plan
changes is dropped among the table's statements, before the type change
(PostgreSQL refuses the change while the policy exists). It is created by the
policy step afterwards.

## Hazards

Adding, removing or altering a policy carries an `AUTHZ_UPDATE` hazard: adding
a permissive policy or removing a restrictive one can open access, and the
reverse can make queries fail. Enabling, disabling, forcing and un-forcing
row-level security carry it too. See
[Hazards](migration-hazards-what-each-type-means-and-when-a-plan-carries-it.md).
