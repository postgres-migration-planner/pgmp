# Privileges, default privileges and ownership

The tool plans `GRANT`, `REVOKE` and `OWNER TO`, so the access rules of a
database are part of its declared schema and drift in them shows up in a plan.

## What is covered

- **Privileges** on tables, views, materialized views, columns, schemas,
  routines (functions and procedures), sequences, types (enums, composite types)
  and domains, with and without `WITH GRANT OPTION`.
- **Default privileges**: `ALTER DEFAULT PRIVILEGES … IN SCHEMA …` for tables,
  sequences, functions and types.
- **Ownership** of schemas, tables, views, materialized views, sequences,
  functions, procedures, enums, composite types, domains and extended
  statistics. A different owner in the target is planned
  as `OWNER TO`, and a new object is given its declared owner.

On an object that already exists, every grant, revoke and ownership change
carries the `AUTHZ_UPDATE` hazard, so `apply` refuses it until you allow it.
On an object the same plan creates, the statements that give it its declared
privileges and owner carry no hazard.

## Roles must already exist

The tool never creates roles. A privilege or an owner that names a missing role
fails when the plan is applied. Validation skips privilege statements because
the roles of your server do not exist in the temporary database; see
[How a plan is validated](how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves.md).

## What a new object starts with

A new object does not start without privileges. PostgreSQL gives it the class
default (for example `EXECUTE` on a function and `USAGE` on a type go to
`PUBLIC`), plus whatever the default privileges of its schema grant to the role
that creates it.

The tool compares the target's privileges with that starting state. So:

- a `REVOKE` that the target declares over such a grant is part of the plan;
- a rule scoped with `FOR ROLE` to another role does not apply, because the
  objects are created by the role that applies the plan;
- the owner's implicit privileges are not planned;
- a privilege the starting state already gives is not granted again.

## Sequences

A sequence's privileges are planned for standalone sequences, serial-owned
sequences and identity-owned sequences. The definition of an identity-owned
sequence stays with its column: the table's declaration creates and drops it,
and only its privileges and whether it is logged are planned separately.

## Column privileges

A privilege on a single column is planned separately from a table privilege.

## Limits

- Database-wide default privileges (without `IN SCHEMA`), privileges on a
  view's column and privileges revoked from an object's own owner are read but
  not planned: a plan that would have to change them is refused (see
  [What a plan does not change](what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md)).
- What a new object starts with is worked out from the class default and the
  default privileges of its schema. A database-wide rule that takes the class
  default away, or grants more, is not taken into account.
