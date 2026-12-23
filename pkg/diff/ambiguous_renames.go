package diff

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/kr/pretty"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

// Two schemas do not say whether a table or a column was renamed, or dropped while another one was created. For
// each pair that could be a rename the plan begins with a stop. Both of its options lead from the schema before
// the rename to the one after it: the first one renames, and the second one is the plan between the two schemas.
// So the stops follow each other, and the rest of the plan starts from the last schema, whatever was kept.

// possibleRename is a pair of a dropped and an added table, or of columns of a table that stays.
type possibleRename struct {
	table schema.SchemaQualifiedName
	// column is empty for a table.
	column, newName string
	// others are the pairs that exclude this one.
	others []string
}

func (r possibleRename) from() string {
	if r.column == "" {
		return tableObject(r.table)
	}
	return columnObject(r.table, r.column)
}

func (r possibleRename) to() string {
	if r.column == "" {
		return tableObject(schema.SchemaQualifiedName{SchemaName: r.table.SchemaName, EscapedName: schema.EscapeIdentifier(r.newName)})
	}
	return columnObject(r.table, r.newName)
}

// refusedRenames says why a pair has no stop, or only one option: PostgreSQL refuses the rename, for example,
// because a view still has the name.
type refusedRenames struct {
	rename        map[string][]refusedRename
	dropAndCreate map[string]error
}

type refusedRename struct {
	to     string
	reason error
}

func (r refusedRenames) allows(pair possibleRename) bool {
	return !slices.ContainsFunc(r.rename[pair.from()], func(refused refusedRename) bool { return refused.to == pair.to() })
}

// comment adds to the stop of a dropped object that it was not possible to offer a rename.
func (r refusedRenames) comment(statements []Statement) {
	for _, stmt := range statements {
		if stmt.Stop == nil {
			continue
		}
		for _, refused := range r.rename[stmt.Stop.Object] {
			stmt.Stop.Options[0].Comment += fmt.Sprintf(" It could have become %s, but the plan has no option for that: %s", refused.to, refused.reason)
		}
	}
}

// without returns the refused renames with one more: of the pair when the plan failed with the first option of
// every stop, which renames, and of its other option when it failed later.
func (r refusedRenames) without(pair possibleRename, failed renamePlan) refusedRenames {
	r = refusedRenames{rename: maps.Clone(r.rename), dropAndCreate: maps.Clone(r.dropAndCreate)}
	from, reason := pair.from(), shortReason(failed.err)
	if failed.index == 0 {
		r.rename[from] = append(slices.Clone(r.rename[from]), refusedRename{to: pair.to(), reason: reason})
	} else {
		r.dropAndCreate[from] = reason
	}
	return r
}

// renamePlan is a plan and how far it was proved.
type renamePlan struct {
	pairs      []possibleRename
	statements []Statement
	// index is the option of every stop with which the plan failed. All before it reach the target.
	index int
	err   error
}

// generateStatementsWithRenames returns the statements of a plan. When it does not reach the target, a possible
// rename can be the reason: it is taken out of the plan, or loses its other option, and the plan is made again.
func generateStatementsWithRenames(ctx context.Context, current, target schema.Schema, options *planOptions) ([]Statement, error) {
	refused := refusedRenames{rename: make(map[string][]refusedRename), dropAndCreate: make(map[string]error)}
	plan := planWithRenames(ctx, current, target, options, refused)
	for plan.err != nil {
		var suspects []possibleRename
		for _, pair := range plan.pairs {
			if _, hasOneOption := refused.dropAndCreate[pair.from()]; plan.index == 0 || !hasOneOption {
				suspects = append(suspects, pair)
			}
		}
		if len(suspects) == 0 || ctx.Err() != nil {
			return nil, plan.err
		}
		// One of them alone is the reason more often than several are. The last one was planned when an error
		// stopped the plan. Without a single reason, the first that was tried stays out.
		slices.Reverse(suspects)
		failed := plan
		var nextRefused refusedRenames
		for i, pair := range suspects {
			trialRefused := refused.without(pair, failed)
			trial := planWithRenames(ctx, current, target, options, trialRefused)
			isProgress := trial.err == nil || trial.index > failed.index
			if i == 0 || isProgress {
				plan, nextRefused = trial, trialRefused
			}
			if isProgress {
				break
			}
		}
		refused = nextRefused
	}
	refused.comment(plan.statements)
	return plan.statements, nil
}

// shortReason leaves out the plan that the error of a validation prints.
func shortReason(err error) error {
	var invalid *invalidPlanError
	if errors.As(err, &invalid) {
		return invalid.reason
	}
	return err
}

// invalidPlanError is a plan that does not reach the target.
type invalidPlanError struct {
	reason error
	plan   Plan
}

func (e *invalidPlanError) Error() string {
	return fmt.Sprintf("validating migration plan: %s \n%# v", e.reason, pretty.Formatter(e.plan))
}

func (e *invalidPlanError) Unwrap() error { return e.reason }

func validateStatements(ctx context.Context, current, target schema.Schema, statements []Statement, options *planOptions) error {
	if options.tempDbFactory == nil {
		return fmt.Errorf("cannot validate plan without a tempDbFactory: %w", errTempDbFactoryRequired)
	}
	plan := Plan{Statements: statements}
	if err := assertValidPlan(ctx, options.tempDbFactory, current, target, plan, options); err != nil {
		return &invalidPlanError{reason: err, plan: plan}
	}
	return nil
}

// planWithRenames makes a plan with a stop for each possible rename and runs it with every option.
func planWithRenames(ctx context.Context, current, target schema.Schema, options *planOptions, refused refusedRenames) renamePlan {
	pairs, stops, renamed, err := planPossibleRenames(ctx, current, target, options, refused)
	plan := renamePlan{pairs: pairs}
	if err != nil {
		plan.err = fmt.Errorf("planning possible renames: %w", err)
		return plan
	}
	statements, err := generateMigrationStatements(renamed, target, options)
	if err != nil {
		plan.err = fmt.Errorf("generating plan statements: %w", err)
		return plan
	}
	plan.statements = append(stops, statements...)
	for options.validatePlan && plan.index < mostOptions(plan.statements) {
		if plan.err = validateStatements(ctx, current, target, withOption(plan.statements, plan.index), options); plan.err != nil {
			return plan
		}
		plan.index++
	}
	return plan
}

// planPossibleRenames returns the stops of the possible renames and the schema that the rest of the plan starts
// from.
func planPossibleRenames(ctx context.Context, current, target schema.Schema, options *planOptions, refused refusedRenames) ([]possibleRename, []Statement, schema.Schema, error) {
	next, ok, err := findPossibleRename(current, target, refused)
	if err != nil || !ok {
		return nil, nil, current, err
	}
	if options.tempDbFactory == nil {
		return nil, nil, current, fmt.Errorf("%s could have become %s: %w", next.from(), next.to(), errTempDbFactoryRequired)
	}
	var pairs []possibleRename
	var stops []Statement
	err = withTempDb(ctx, options.tempDbFactory, options.logger, func(tempDb *tempdb.Database) error {
		if err := setSchemaForEmptyDatabase(ctx, tempDb, current, options); err != nil {
			return fmt.Errorf("copying the current schema: %w", err)
		}
		for ok {
			pairs = append(pairs, next)
			objects := newRenamedObjects(current, target)
			objects.renamePossible(next)
			objects.followOwners(current)
			renamed, err := objects.renamedSchema(ctx, tempDb, current, options)
			if err != nil {
				return err
			}
			// A created column fills the rows with its default, so both options end with the target's.
			withDefault := withTargetDefault(renamed, target, next)
			setDefault, err := generateMigrationStatements(renamed, withDefault, options)
			if err != nil {
				return err
			}
			setDefault = withOption(setDefault, 0)
			if err := executeStatementsIgnoreTimeouts(ctx, tempDb.ConnPool, setDefault); err != nil {
				return err
			}
			stop := ambiguousRename{
				from: next.from(), to: next.to(), others: next.others,
				rename:     append(objects.statements, setDefault...),
				notPlanned: refused.dropAndCreate[next.from()],
			}
			dropAndCreate, err := generateMigrationStatements(current, withDefault, options)
			if err != nil {
				stop.notPlanned = err
			}
			stop.dropAndCreate = withOption(dropAndCreate, 0)
			stops = append(stops, stopStatement(stop))

			current = withDefault
			if next, ok, err = findPossibleRename(current, target, refused); err != nil {
				return err
			}
		}
		return nil
	})
	return pairs, stops, current, err
}

// findPossibleRename returns the first dropped table or column that could have become an added one. Tables come
// first: the columns of a renamed one are compared after it.
func findPossibleRename(current, target schema.Schema, refused refusedRenames) (possibleRename, bool, error) {
	diff, _, err := buildSchemaDiff(current, target, nil)
	if err != nil {
		return possibleRename{}, false, err
	}
	tables := func(from, to schema.Table) possibleRename {
		return possibleRename{table: from.SchemaQualifiedName, newName: unescapeIdentifier(to.EscapedName)}
	}
	if pair, ok := bestPair(diff.tableDiffs.deletes, diff.tableDiffs.adds, tables, tableSimilarity, refused); ok {
		return pair, true, nil
	}
	for _, d := range diff.tableDiffs.alters {
		columns := func(from, to schema.Column) possibleRename {
			return possibleRename{table: d.new.SchemaQualifiedName, column: from.Name, newName: to.Name}
		}
		if pair, ok := bestPair(d.columnsDiff.deletes, d.columnsDiff.adds, columns, columnSimilarity, refused); ok {
			return pair, true, nil
		}
	}
	return possibleRename{}, false, nil
}

// bestPair returns the first dropped object that is similar to an added one, with the most similar of these.
// A similarity of 0 means that a rename cannot turn one into the other. Its others are the pairs that are not
// possible any more once this one is a rename.
func bestPair[S schema.Object](
	dropped, added []S,
	pairOf func(dropped, added S) possibleRename,
	similarity func(dropped, added S) int,
	refused refusedRenames,
) (possibleRename, bool) {
	similarityOf := func(d, a S) int {
		if !refused.allows(pairOf(d, a)) {
			return 0
		}
		return similarity(d, a)
	}
	var from, to S
	best := 0
	for _, d := range dropped {
		for _, a := range added {
			if s := similarityOf(d, a); s > best {
				from, to, best = d, a, s
			}
		}
		if best > 0 {
			break
		}
	}
	if best == 0 {
		return possibleRename{}, false
	}
	pair := pairOf(from, to)
	for _, d := range dropped {
		for _, a := range added {
			isOther := (d.GetName() == from.GetName()) != (a.GetName() == to.GetName())
			if isOther && similarityOf(d, a) > 0 {
				pair.others = append(pair.others, fmt.Sprintf("%s to %s", d.GetName(), a.GetName()))
			}
		}
	}
	return pair, true
}

// tableSimilarity counts the columns with the same name, and those with the same type once more.
func tableSimilarity(dropped, added schema.Table) int {
	if dropped.SchemaName != added.SchemaName {
		return 0
	}
	similarity := 0
	for _, c := range dropped.Columns {
		i := slices.IndexFunc(added.Columns, func(a schema.Column) bool { return a.Name == c.Name })
		if i < 0 {
			continue
		}
		similarity++
		if !changesColumnType(c, added.Columns[i]) {
			similarity++
		}
	}
	return similarity
}

// columnSimilarity is 0 when the values of the dropped column do not fit the added one as they are.
func columnSimilarity(dropped, added schema.Column) int {
	if dropped.GeneratedColumnType != added.GeneratedColumnType || dropped.GenerationExpression != added.GenerationExpression ||
		!preservesValues(dropped, added) {
		return 0
	}
	similarity := 1
	for _, isSame := range []bool{!changesColumnType(dropped, added), dropped.Default == added.Default, dropped.IsNullable == added.IsNullable} {
		if isSame {
			similarity++
		}
	}
	return similarity
}

// withTargetDefault returns the schema with the default of the renamed column as the target has it, and lets the
// column be null where the target does. A default stays as it is when it needs something that the plan creates
// later, or a sequence, whose next value is a decision of its own.
func withTargetDefault(renamed, target schema.Schema, r possibleRename) schema.Schema {
	if r.column == "" {
		return renamed
	}
	renamed.Tables = slices.Clone(renamed.Tables)
	table := &renamed.Tables[slices.IndexFunc(renamed.Tables, func(t schema.Table) bool { return t.SchemaQualifiedName == r.table })]
	table.Columns = slices.Clone(table.Columns)
	column := &table.Columns[slices.IndexFunc(table.Columns, func(c schema.Column) bool { return c.Name == r.newName })]
	new := buildSchemaObjByNameMap(buildSchemaObjByNameMap(target.Tables)[r.table.GetName()].Columns)[r.newName]

	functions := buildSchemaObjByNameMap(renamed.Functions)
	needsLater := slices.ContainsFunc(new.DefaultDependsOnFunctions, func(f schema.SchemaQualifiedName) bool {
		_, exists := functions[f.GetName()]
		return !exists
	})
	if _, _, drawsNextValue := drawnSequence(new.Default, target.Sequences); needsLater || drawsNextValue ||
		new.HasUserDefinedType || column.GeneratedColumnType != "" || column.Identity != nil {
		return renamed
	}
	column.Default, column.DefaultDependsOnFunctions = new.Default, new.DefaultDependsOnFunctions
	isInPrimaryKey := slices.ContainsFunc(renamed.Indexes, func(i schema.Index) bool {
		return i.IsPk() && i.OwningRelName == r.table && slices.ContainsFunc(i.Columns, func(c schema.IndexColumn) bool { return c.Name == r.newName })
	})
	column.IsNullable = column.IsNullable || (new.IsNullable && !isInPrimaryKey)
	return renamed
}

func (t *renamedObjects) renamePossible(r possibleRename) {
	table := t.relationNamed(r.table)
	if r.column == "" {
		t.rename(table, r.newName)
		return
	}
	t.rename(table.columnNamed(r.column), r.newName)
}
