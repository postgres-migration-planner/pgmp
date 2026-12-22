---
layout: home
title: Postgres Migration Planner
titleTemplate: false

hero:
  name: Postgres Migration Planner
  text: Migrations planned from the schema you declare
  tagline: Write the schema as SQL files. PGMP prints the ordered statements that take your database there, online where PostgreSQL allows it, with a timeout on each and the risks named, after checking the plan on a temporary database.
  actions:
    - theme: brand
      text: Get started
      link: /README
    - theme: alt
      text: View on GitHub
      link: https://github.com/postgres-migration-planner/pgmp

features:
  - title: A plan you can read
    details: PGMP reads your database, compares it with your SQL files and prints the statements that close the difference, ordered by what depends on what.
    link: /docs/functions-procedures-types-and-the-objects-that-depend-on-them
    linkText: Dependents
  - title: Online where PostgreSQL allows it
    details: Concurrent index builds, constraints added NOT VALID and validated apart, and a statement and lock timeout on every statement.
    link: /docs/online-migration-techniques-and-statement-timeouts
    linkText: Online techniques
  - title: Risks named before anything runs
    details: Every statement that can lock, lose data, change access or slow the database carries a hazard, and apply runs only the ones you allow.
    link: /docs/migration-hazards-what-each-type-means-and-when-a-plan-carries-it
    linkText: Hazards
  - title: Checked before you see it
    details: The plan is run on a temporary copy of your schema and compared with your target. A plan that does not reach the target is an error.
    link: /docs/how-a-plan-is-validated-against-a-temporary-database-and-what-validation-proves
    linkText: Validation
  - title: Refusals, not guesses
    details: A migration that cannot be done safely stops with an error that names the object, and the limits are written down.
    link: /docs/migrations-the-tool-refuses-and-the-limits-of-ordering-and-re-creation
    linkText: Limits
  - title: Command line and Go library
    details: The same planner as a command with three output formats, or as a package that leaves applying the plan to you.
    link: /docs/using-the-go-library-to-generate-review-and-apply-plans
    linkText: Go library
---

## Install

<!--@include: ../README.md#install-command-->

## A schema change

The schema is a directory of SQL files. This is an edit of `schema/schema.sql`:

<!--@include: ../README.md#example-schema-change-->

## The plan for it

Ask for the plan of a database built from the earlier version. The index build and the dropped column each carry a hazard.

<!--@include: ../README.md#example-plan-command-->

It prints:

<!--@include: ../README.md#example-plan-->

[Read what the plan shows](/README#an-example)
