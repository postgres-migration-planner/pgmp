# Privileges, default privileges and ownership

The tool plans `GRANT`, `REVOKE` and `OWNER TO`, so the access rules of a
database are part of its declared schema and drift in them shows up in a plan.

## What is covered

- **Privileges** on tables, views, materialized views, columns, schemas,
  routines (functions and procedures), sequences, types (enums, composite types)
  and domains, with and without `WITH GRANT OPTION`.
- **Default privileges**: `ALTER DEFAULT PRIVILEGES`, of a schema
  (`IN SCHEMA …`) and database-wide, for tables, sequences, functions and types,
  and database-wide for schemas and large objects.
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

A new object does not start without privileges. PostgreSQL works them out from
the rules of the role that creates it:

1. The database-wide rule for its class, and where there is none, the class
   default: `EXECUTE` on a function and `USAGE` on a type go to `PUBLIC`. A
   database-wide rule replaces the class default, so it can take that away.
2. Plus what the default privileges of its schema grant. They only add: a
   `REVOKE … IN SCHEMA` does not take away what the database-wide rule or the
   class default gives, and PostgreSQL stores nothing for it.

The plan changes the default privileges before it creates anything they apply
to, so a new object starts from the ones of the target. The tool compares the
target's privileges with that starting state. So:

- a `REVOKE` that the target declares over such a grant is part of the plan, and
  so is a `GRANT` of what a database-wide rule takes away;
- a rule scoped with `FOR ROLE` to another role does not apply, because the
  objects are created by the role that applies the plan. A schema is the
  exception: PostgreSQL uses the rule of the role that will own it;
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

- Privileges on a view's column and privileges revoked from an object's own owner
  are read but not planned: a plan that would have to change them is refused (see
  [What a plan does not change](what-a-plan-does-not-see-and-which-objects-the-schema-model-does-not-hold.md)).
- A database-wide rule that takes a privilege from its own role
  (`ALTER DEFAULT PRIVILEGES REVOKE TRUNCATE ON TABLES FROM` the role that runs
  it) is refused when the plan would change it or create an object under it.
- Default privileges do not reach objects that exist. The privileges of the
  tables, functions and other objects of your schemas are planned one by one,
  but those of an extension's objects are not: when both sides have the extension
  and the privileges of its objects differ, the plan is refused and names them.
- Declare default privileges before the extensions whose objects they apply to. A
  plan creates an extension after the default privileges, so when the target has
  them the other way round and its objects differ for it, the plan is refused and
  names the extension.
- The script of an extension can grant and revoke privileges itself. PostgreSQL
  does not record whether the script or the default privileges gave one. When the
  target's objects do not have what the default privileges give, the plan that
  would create the extension is refused, also when the default privileges are
  declared first. Create such an extension by hand, then plan again.
- When a plan is limited with `--include-schema`, the database-wide default
  privileges are left as they are, and new objects start from the ones the
  database has. The privileges of an extension's objects are not planned, so such a
  plan refuses a new extension, and names it, when the database-wide default
  privileges of the role that runs it are not the ones of the target.
