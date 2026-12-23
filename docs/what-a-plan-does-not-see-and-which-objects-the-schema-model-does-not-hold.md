# What a plan does not change, and what it does not see

A plan has statements for the kinds of objects listed in
[the README](../README.md#what-it-manages). Everything else in a schema falls
into two groups: what the tool reads and refuses to change, and the little it
does not compare.

## Read, and refused when it differs

The tool has no statement for these. It reads them on both sides. When they
differ, the plan is refused, and the error names each of them and says what to
do:

```
the migration changes what no statement is planned for:
- rule "keep_rows" on table "public"."orders": the target has it and the current schema does not. Add it by hand, or leave it out of the target until what it needs exists
- publication "news": its owner, pubinsert is not the same in the current schema and in the target. Change it by hand on one side
```

The error names what differs and never prints a value, because options of
foreign servers and user mappings can hold credentials.

One that is the same on both sides is not refused, but it can still stop a plan
from being validated. See
[When validation cannot run](#when-validation-cannot-run).

**Constraints**

- A check constraint that is `NOT ENFORCED`.
- A `NOT NULL` that is `NOT VALID` or `NO INHERIT`.
- The disabled triggers behind a foreign key or a deferrable constraint
  (`DISABLE TRIGGER ALL`), which stop it from being enforced.
- A comment on a domain's constraint, on a `NOT NULL` constraint and on the
  constraint of a constraint trigger.

**Columns**

- `STORAGE`, `COMPRESSION`, the statistics target (`SET STATISTICS`, also of an
  index expression) and options such as `n_distinct`.
- The default of a view's column.
- Privileges on a view's column.

**Relations**

- Rules (`CREATE RULE`).
- A table's or index's tablespace, the access method of a table, the composite
  type of a typed table (`OF`), storage parameters of a TOAST table.
- The index marked by `CLUSTER ON`.
- Foreign tables.

**Routines, types and operators**

- Aggregates and window functions.
- Base types, range types and shell types.
- Operators, operator classes and operator families; casts; conversions.
- Collations.
- Text search configurations, dictionaries, parsers and templates.

**Other**

- Privileges revoked from an object's own owner.
- Privileges changed on what PostgreSQL ships in `pg_catalog`, such as `REVOKE
  EXECUTE ON FUNCTION pg_catalog.pg_sleep(float8) FROM PUBLIC`. They are compared
  with the ones PostgreSQL gave (`pg_init_privs`).
- Privileges of an extension's objects, whether its script, the default privileges
  or a statement of yours gave them. When a plan creates the extension, the ones
  that its script and the default privileges are sure to give come with it.
- Publications, and the tables and schemas in them.
- Event triggers.
- Foreign-data wrappers, foreign servers and user mappings. Their options can
  hold credentials, so only whether they differ is read.
- Languages, transforms and access methods.
- Extensions installed in `pg_catalog`, except `plpgsql`.
- Security labels, and `DEPENDS ON EXTENSION`.

An object that belongs to an extension is the extension's and is not reported,
except for its privileges.

### When a plan reaches one of these through another object

- **Dropping.** What belongs to a table, column, view or other object goes with
  it, so dropping the object is planned as usual. A publication loses a dropped
  table this way too.
- **Re-creating.** An object the plan drops and creates again starts without
  them. A view whose column has a default, for instance, would lose it, so the
  plan is refused. The same goes for the storage and compression of a column
  whose type changes, because PostgreSQL resets both.
- **Dropping what one of them uses.** PostgreSQL refuses to drop a function an
  aggregate uses, or a column a rule reads. So does the plan.
- **Creating.** A property of an object the plan creates, such as the storage of
  a column of a new table or the place of a new table in a publication, cannot
  be set before the plan runs. Leave it out of the target, apply the plan, then
  set it by hand and put it back in the target. The next plan is empty.

### The first plan, from an empty database

A schema with a publication, an event trigger or anything else of the list above
is planned from an empty database in two steps:

1. Add by hand what needs nothing of the schema, such as an empty publication.
   Leave the rest out of the target.
2. Apply the plan. Then add the rest by hand, put it back in the target and plan
   again. The plan is empty when nothing is missing.

### When validation cannot run

Validation rebuilds the current schema without the objects listed above. It
fails, whatever the plan changes, when something the tool does manage needs one
of them:

- a column that uses a range type, a base type or a collation of your own;
- a view, function, index or constraint that uses an aggregate, operator, type
  or text search configuration of your own;
- a typed table (`CREATE TABLE … OF`);
- a trigger on a foreign table.

Such a schema can be planned only with validation switched off
(`--disable-plan-validation`), and not at all while a table or a column could
have been renamed, because the options are worked out on a temporary database. The bodies of routines are then checked nowhere;
see
[How a plan is validated](how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves.md).

### Limiting what is read

`--exclude-schema` leaves out what belongs to a schema. Publications, event
triggers, casts, languages, foreign servers and privileges on what PostgreSQL
ships belong to no schema; they are left out when the plan is limited with
`--include-schema`.

## Not compared

Neither the plan nor its validation reports a difference in these:

- Roles and tablespaces. They belong to the server. Grants, default privileges
  and ownership statements name roles that must already exist.
- The database's own settings, privileges, owner and comment.
- Subscriptions, which connect to another server.
- The name of a `NOT NULL` constraint (PostgreSQL 18). PostgreSQL names it
  itself on `SET NOT NULL`, and the plan sets it that way.
- The owner of an extension, which no statement can change.
- Anything in `information_schema` and temporary schemas, and anything in
  `pg_catalog` but privileges and extensions. PostgreSQL does not record the
  privileges it gives in `information_schema`, so a change there cannot be told
  apart.

Partitioned tables and their partitions are read, but a plan against a schema
that contains one is refused (see
[Migrations the tool refuses](migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation.md)).

## Planned, but not warned about

- Adding a column whose default is volatile (for example `clock_timestamp()`)
  rewrites the table. The plan cannot tell a volatile default from a constant
  one and carries no hazard for it. Only a stored generated column carries the
  rewrite hazard on add.
- Extended statistics are empty until the table is analyzed. The plan does not
  run `ANALYZE` for new ones.
- A plan is applied statement by statement, outside one transaction (a
  concurrent index build cannot run in one). If a statement fails, the earlier
  ones stay applied; plan again to see what is left.
- The command line does not hold an advisory lock. Two runs against one
  database at the same time are the caller's to prevent.
