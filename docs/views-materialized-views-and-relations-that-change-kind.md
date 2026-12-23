# Views, materialized views and relations that change kind

## Views

- **Replaced in place.** A changed view definition is `CREATE OR REPLACE VIEW`
  when the output columns stay the same or are only extended. The view stays
  readable throughout.
- **Re-created when the columns change.** A removed, reordered or retyped
  column forces `DROP VIEW` and `CREATE VIEW`. The views that read it are
  re-created too. A re-created view comes back with its grants, comment,
  options and owner.
- **Ordered by what the definition reads.** The replacement runs after the
  relations and functions its new definition reads and before the ones only its
  old definition reads are dropped. When the rest of the plan makes that order
  impossible (an old relation dropped before a new one can be altered), the
  views on the cycle are re-created instead, and the statements are ordered
  again. The plan is correct either way.
- A changed option (`security_barrier`, `check_option`) re-creates the view.

## Materialized views

- A new or re-created materialized view that is populated in the target comes
  back populated, with its indexes. Plan validation checks the populated state.
- The populated state (`pg_class.relispopulated`) is part of the schema and of
  the schema hash used for [drift detection](detecting-drift-between-a-database-and-its-declared-schema.md):
  a view that was populated and has become empty is drift, not an unchanged
  schema.
- A plan that adds or re-creates a populated materialized view runs
  `REFRESH MATERIALIZED VIEW` as the role that applies the plan, before the
  view's owner changes. That role must be able to read every relation the
  view's query reads. If it cannot, the plan fails at the refresh with
  PostgreSQL's `permission denied for table …`. The refresh has a 20 minute
  statement timeout.
- Storage options and tablespace are read; a changed storage option re-creates
  the materialized view. Indexes of a materialized view are added, changed and
  dropped online like table indexes.
- A function whose SQL-standard body reads a re-created materialized view or
  view is re-created or replaced around it; see
  [Functions, procedures, types and the objects that depend on them](functions-procedures-types-and-the-objects-that-depend-on-them.md).

## A relation that becomes another kind under its old name

A table, a view or a materialized view can become another of the three under
the same name. The old relation is dropped first, and the views and
`BEGIN ATOMIC` functions that keep reading the name are re-created around it.

Dropping a table this way is a [stop](stops-what-the-planner-never-decides-by-itself-and-the-options-a-plan-offers-for-it.md),
like any other drop of a table. Its rows are not moved into the new relation.
