# Contributing

Bug reports, feature requests and pull requests are welcome. Open an issue
first for anything larger than a small fix, so the approach can be agreed
before the work is done.

## Set-up

1. Install Go (the version in `go.mod`).
2. Install PostgreSQL (14 to 18) so that `postgres` and `initdb` are on your
   `PATH`: the tests start their own server. Or install Docker and use the
   image described below.
3. *(Optional)* Install [golangci-lint](https://github.com/golangci/golangci-lint)
   and [sqlfluff](https://github.com/sqlfluff/sqlfluff) for linting.

## Making a change

1. Fork the repository and clone it.
2. Make the change. Where a change adds a kind of object or a kind of
   migration, add [acceptance tests](internal/migration_acceptance_tests): each
   case has an old schema, a new schema, the hazards expected and, where it
   matters, the exact statements. Behaviour rules belong in [`docs/`](docs).
3. Test it.

   Tests of one package or one acceptance file:

   ```bash
   go test ./pkg/diff/...
   go test ./internal/migration_acceptance_tests/... -run TestIndexTestCases
   ```

   The whole suite, against PostgreSQL 15 in a container (replace `15` with any
   of 14 to 18):

   ```bash
   docker build -t pgmp-test-runner -f ./build/Dockerfile.test --build-arg PG_VERSION=15 .
   docker run pgmp-test-runner
   ```

4. Lint, and regenerate code if you changed `internal/queries/queries.sql`:

   ```bash
   make lint
   make code_gen
   ```

5. Open a pull request.

## Adding support for a new kind of object

1. Add the type to `internal/schema/schema.go`.
2. Add a query to `internal/queries/queries.sql` and run `make sqlc`.
3. Read it in `internal/schema`, with tests.
4. Add the diff in `buildSchemaDiff` (`pkg/diff/sql_generator.go`).
5. Generate its SQL in `pkg/diff`.
6. Take it out of the `GetUnmodelledObjects` query, which names what the model
   does not hold so that a plan refuses to change it. That query is for objects
   without a generator. A property that one `ALTER` statement sets belongs to the
   model of its object and is planned from there; do not add one to the query.
7. Add acceptance tests.
8. Say in `docs/` what it does and what it refuses.
9. Add the object to "What it manages" in the README, and its SQL to the
   "Supported SQL" section. A test runs that SQL on PostgreSQL 18 (plan, apply,
   plan again: the second plan must be empty), so a construct the tool refuses
   or does not converge on cannot be listed there.

## Writing Specifications

The key words MUST, MUST NOT, SHOULD, SHOULD NOT and MAY in this repository's
specifications are to be interpreted as described in BCP 14
([RFC 2119](https://www.rfc-editor.org/rfc/rfc2119),
[RFC 8174](https://www.rfc-editor.org/rfc/rfc8174)) when, and only when, they
appear in all capitals.

- Every normative statement MUST be one bullet using one of those key words.
- A bullet MUST hold one obligation; a sentence with two obligations becomes two
  bullets.
- SHOULD MUST be used only for a genuine preference; a hard rule MUST NOT be
  written as SHOULD.
- An exception MUST be a sub-bullet under the rule it qualifies, naming the
  object and its reason in one clause.
- Rationale MUST be omitted unless it decides an edge case or prevents a
  plausible wrong edit; then it is one sentence starting `Reason:` under the
  rule.
- A definition MUST be one line, `Term — definition.`, at the top of the
  section that uses it.
- An example MUST be code, at most one per construct, and only where the rule
  cannot be read without it.
- A specification MUST NOT carry history, dated quotes or the evolution of a
  decision; the decision is the rule.
- A rule MUST be stated in one document; another document links to it instead
  of restating it.
- A specification MUST state a mechanism, not an inventory of what the code
  declares: no list or table of every scope, role, grant, registered kind,
  job, setting or file of a kind; it says where the code declares the set.
  Reason: the code is the truth, and a copy drifts from it.
  - A single object a rule is about MAY be named in that rule.
  - A list that is itself the decision the code carries out (a door's
    refusal codes, a vocabulary with the meaning of each code) is a rule, not
    an inventory.
- A section heading that other documents link to MUST NOT change without
  updating every link to it in the same change.

## The documentation site

The site is built from `README.md` and `docs/`; those files stay the only
place a fact is written, and they read the same on GitHub. `site/` holds the
configuration of the engine ([VitePress](https://vitepress.dev), stock theme
with one accent colour) and the landing page.

```bash
npm ci --prefix site
npm run build --prefix site
npm run preview --prefix site
```

- A page of `docs/` is in the menu once it is listed in the sidebar of
  `site/.vitepress/config.ts`, under a short title. Files are not renamed and
  have no front matter; the title of a page is its first heading.
- The landing page takes the example, the install line and the footer from the
  README between `<!-- #region name -->` and `<!-- #endregion name -->`. Keep
  the markers when you edit those sections.
- A table is for short values that fit a phone. Sentences, long code and
  lists of options are not table cells: write one heading (or one list item)
  per entry instead, so that each entry is also in "On this page" and has its
  own link. Check every page at 390 px before a change that adds a table: a
  page or an element other than a code block that is wider than the screen is
  a defect. Code blocks may scroll inside themselves.
- Write links between files as relative links to the `.md` file, as GitHub
  needs. A link to a missing page fails the build.
- A push to `main` publishes the built site to
  `postgres-migration-planner/postgres-migration-planner.github.io`, which
  GitHub serves at <https://postgres-migration-planner.github.io/>.
