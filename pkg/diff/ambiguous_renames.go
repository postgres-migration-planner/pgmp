package diff

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/kr/pretty"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

// Two schemas do not say whether a table or a column was renamed, or dropped while another one was created. A
// table that moves to another schema under its name is the same question, and a rename means that too here.
//
// A table that disappears is a stop with an option for each new table that it could have become and one that drops
// it. Renaming a table moves everything that points at it, so the options lead to different schemas: each one
// carries the rest of the plan from the schema that it leaves, with the stops of the other tables that disappear
// inside it. A column that disappears is the same stop where it has several candidates, or where another column of
// its table could have become its candidate too.
//
// A column whose only candidate no other column could have become is a stop whose two options lead from the schema
// before the rename to the one after it: the first one renames, and the second one is the plan between the two
// schemas. So such stops follow each other, and the rest of the plan starts from the last schema, whatever was kept.

// possibleRename is a pair of a dropped and an added table, or of columns of a table that stays.
type possibleRename struct {
	table schema.SchemaQualifiedName
	// newTable is the added table. It is the same one as table for a column.
	newTable schema.SchemaQualifiedName
	// column and newColumn are empty for a table.
	column, newColumn string
	// keepsType is whether a rename alone is enough.
	keepsType bool
}

func (r possibleRename) from() string {
	if r.column == "" {
		return tableObject(r.table)
	}
	return columnObject(r.table, r.column)
}

func (r possibleRename) to() string {
	if r.column == "" {
		return tableObject(r.newTable)
	}
	return columnObject(r.newTable, r.newColumn)
}

// isMove reports whether the pair is a table that goes to another schema.
func (r possibleRename) isMove() bool {
	return r.table.SchemaName != r.newTable.SchemaName
}

// optionName names the option that renames the table or the column, or moves the table, with the name that it gets
// there.
func (r possibleRename) optionName() string {
	switch {
	case r.isMove():
		return optionSetSchemaTo + " " + r.newTable.GetFQEscapedName()
	case r.column != "":
		return optionRenameTo + " " + schema.FQEscapedColumnName(r.newTable, r.newColumn)
	default:
		return optionRenameTo + " " + r.newTable.GetFQEscapedName()
	}
}

// refusedRename is a pair that has no option to be renamed: PostgreSQL refuses it, for example, because a view
// still has the name.
type refusedRename struct {
	pair   possibleRename
	reason error
}

func (r *refusedRename) Error() string {
	return fmt.Sprintf("renaming %s to %s: %s", r.pair.from(), r.pair.to(), r.reason)
}

func (r *refusedRename) Unwrap() error { return r.reason }

// comment says, after a sentence, what the object could have become and why the plan has no option for that.
func (r *refusedRename) comment() string {
	return fmt.Sprintf(" It could have become %s, but the plan has no option for that: %s. "+
		"To keep the data, make the rename a change of its own, and the rest of this one the next.", r.pair.to(), r.reason)
}

type refusedRenames []*refusedRename

func (r refusedRenames) allows(pair possibleRename) bool {
	return !slices.ContainsFunc(r, func(refused *refusedRename) bool {
		return refused.pair.from() == pair.from() && refused.pair.to() == pair.to()
	})
}

// with returns the refusals and another one, without changing the ones that the caller holds.
func (r refusedRenames) with(refused *refusedRename) refusedRenames {
	return append(slices.Clip(r), refused)
}

// comment adds to the stop of a dropped object that it was not possible to offer a rename.
func (r refusedRenames) comment(statements []Statement) {
	for _, stmt := range statements {
		stop, ok := stmt.StoredData.(*Stop)
		if !ok {
			continue
		}
		for _, refused := range r {
			if refused.pair.from() == stop.Object {
				stop.Options[0].Comment += refused.comment()
			}
		}
	}
}

// generateStatementsWithRenames returns the statements of a plan. A pair whose rename fails has no option to be
// renamed.
func generateStatementsWithRenames(ctx context.Context, current, target schema.Schema, options *planOptions) ([]Statement, error) {
	group, err := findPossibleRenames(current, target, nil, nil)
	if err != nil {
		return nil, err
	}
	if group.isOfTables() && countPaths(group.pairs, maxTableRenamePaths+1) > maxTableRenamePaths {
		return nil, newTooManyTableRenamePathsError(group.pairs)
	}
	planner := renamePlanner{current: current, target: target, options: options}
	return planner.plan(ctx, nil, current, nil, nil)
}

// maxTableRenamePaths is the most paths through the stops of vanished tables that a plan validates. Each path is
// validated in a temporary database of its own, and their number grows faster than exponentially with the tables.
const maxTableRenamePaths = 64

// maxColumnRenamePaths is the most paths through the stops of vanished columns whose options carry the rest of the
// plan that a plan validates, for the same reason.
const maxColumnRenamePaths = 64

// countPaths counts the paths through the stops of the vanished objects of the pairs: each object is renamed to a
// candidate that no other one took, or dropped. It stops counting past atMost.
func countPaths(pairs []possibleRename, atMost int) int {
	var vanished []string
	for _, pair := range pairs {
		if !slices.Contains(vanished, pair.from()) {
			vanished = append(vanished, pair.from())
		}
	}
	taken := make(map[string]bool)
	var count func(i int) int
	count = func(i int) int {
		if i == len(vanished) {
			return 1
		}
		paths := count(i + 1)
		for _, pair := range pairs {
			if paths >= atMost {
				break
			}
			if pair.from() != vanished[i] || taken[pair.to()] {
				continue
			}
			taken[pair.to()] = true
			paths += count(i + 1)
			taken[pair.to()] = false
		}
		return min(paths, atMost)
	}
	return count(0)
}

// TooManyTableRenamePathsError refuses a plan whose stops of vanished tables would have more paths than the
// planner validates. Landing some of the renames in a change of their own leaves fewer.
type TooManyTableRenamePathsError struct {
	// VanishedTables are the tables that disappear, as the objects of their stops name them, e.g.
	// `table "public"."orders"`, in the order of the stops.
	VanishedTables []string
	// Candidates are the new tables that each vanished table could have become, by the name in VanishedTables.
	Candidates map[string][]string
}

func newTooManyTableRenamePathsError(pairs []possibleRename) *TooManyTableRenamePathsError {
	vanished, candidates := candidatesOf(pairs)
	return &TooManyTableRenamePathsError{VanishedTables: vanished, Candidates: candidates}
}

func (e *TooManyTableRenamePathsError) Error() string {
	return tooManyPathsMessage("tables", maxTableRenamePaths, e.VanishedTables, e.Candidates)
}

// TooManyColumnRenamePathsError refuses a plan whose stops of vanished columns would have more paths than the
// planner validates. Landing some of the renames in a change of their own leaves fewer.
type TooManyColumnRenamePathsError struct {
	// VanishedColumns are the columns that disappear, as the objects of their stops name them, e.g.
	// `column "public"."orders"."total"`, in the order of the stops.
	VanishedColumns []string
	// Candidates are the new columns that each vanished column could have become, by the name in VanishedColumns.
	Candidates map[string][]string
}

func newTooManyColumnRenamePathsError(pairs []possibleRename) *TooManyColumnRenamePathsError {
	vanished, candidates := candidatesOf(pairs)
	return &TooManyColumnRenamePathsError{VanishedColumns: vanished, Candidates: candidates}
}

func (e *TooManyColumnRenamePathsError) Error() string {
	return tooManyPathsMessage("columns", maxColumnRenamePaths, e.VanishedColumns, e.Candidates)
}

// candidatesOf returns the objects that disappear in the order of the pairs, with what each could have become.
func candidatesOf(pairs []possibleRename) ([]string, map[string][]string) {
	var vanished []string
	candidates := make(map[string][]string)
	for _, pair := range pairs {
		if _, ok := candidates[pair.from()]; !ok {
			vanished = append(vanished, pair.from())
		}
		candidates[pair.from()] = append(candidates[pair.from()], pair.to())
	}
	return vanished, candidates
}

func tooManyPathsMessage(kind string, most int, vanished []string, candidates map[string][]string) string {
	var each []string
	for _, from := range vanished {
		each = append(each, fmt.Sprintf("%s could have become %s", from, strings.Join(candidates[from], " or ")))
	}
	return fmt.Sprintf("the stops of the %[1]s that disappear would have more than %[2]d paths, and each path is validated "+
		"in a temporary database of its own: %[3]s. Land some of these renames in a change of their own, so that fewer "+
		"%[1]s disappear in one change", kind, most, strings.Join(each, "; "))
}

// isTooManyPaths reports whether the error refuses the whole plan for its number of paths, rather than one option.
func isTooManyPaths(err error) bool {
	var tables *TooManyTableRenamePathsError
	var columns *TooManyColumnRenamePathsError
	return errors.As(err, &tables) || errors.As(err, &columns)
}

// renamePlanner plans from the current schema to the target with a stop for each rename that could be.
type renamePlanner struct {
	current, target schema.Schema
	options         *planOptions
}

// plan returns the statements that lead to the target from the schema that the statements before leave. declined
// are the tables and columns that disappear, as possibleRename.from names them, whose option to be dropped was kept.
func (p renamePlanner) plan(ctx context.Context, before []Statement, from schema.Schema, declined []string, refused refusedRenames) ([]Statement, error) {
	group, err := findPossibleRenames(from, p.target, refused, declined)
	if err != nil {
		return nil, err
	}
	pairs := group.pairs
	if group.isOfColumns() {
		pairs = group.branching()
		if countPaths(pairs, maxColumnRenamePaths+1) > maxColumnRenamePaths {
			return nil, newTooManyColumnRenamePathsError(pairs)
		}
	}
	if len(pairs) == 0 {
		return p.planColumns(ctx, before, from, declined, refused)
	}
	if p.options.tempDbFactory == nil {
		return nil, fmt.Errorf("%s could have become %s: %w", pairs[0].from(), pairs[0].to(), errTempDbFactoryRequired)
	}
	stop := vanishedObject{vanished: pairs[0].from()}
	for _, pair := range pairs {
		if pair.from() != stop.vanished {
			continue
		}
		option, err := p.rename(ctx, before, from, pair, declined, refused)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if isTooManyPaths(err) {
			return nil, err
		}
		if err != nil {
			refusal := &refusedRename{pair: pair, reason: shortReason(err)}
			refused = refused.with(refusal)
			stop.refused = append(stop.refused, refusal)
			continue
		}
		stop.renames = append(stop.renames, option)
	}
	if len(stop.renames) == 0 {
		// It is dropped as any other table or column, and the comment of the drop says why it has no rename.
		return p.plan(ctx, before, from, declined, refused)
	}
	stop.dropAndCreate, err = p.plan(ctx, before, from, append(slices.Clip(declined), stop.vanished), refused)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if isTooManyPaths(err) {
		return nil, err
	}
	if err != nil {
		stop.notPlanned = shortReason(err)
	}
	return []Statement{stopFor(stop)}, nil
}

// rename returns the option that renames the table or the column: the rename, and the rest of the plan from the
// schema that it leaves.
func (p renamePlanner) rename(ctx context.Context, before []Statement, from schema.Schema, pair possibleRename, declined []string, refused refusedRenames) (renameOption, error) {
	var done renaming
	err := p.withCopy(ctx, before, func(tempDb *tempdb.Database) error {
		var err error
		done, err = runRename(ctx, tempDb, pair, from, p.target, p.options)
		return err
	})
	if err != nil {
		return renameOption{}, err
	}
	// The copies of the rest run the rename as it ran here, with a value in place of a part that a person writes.
	rest, err := p.plan(ctx, slices.Concat(before, withHolesFilled(done.statements)), done.renamed, declined, refused)
	if err != nil {
		return renameOption{}, err
	}
	return renameOption{pair: pair, statements: slices.Concat(done.statements, rest), changesValues: done.column.changesValues}, nil
}

// withCopy runs fn in a temporary database that holds the current schema as the statements before leave it.
func (p renamePlanner) withCopy(ctx context.Context, before []Statement, fn func(*tempdb.Database) error) error {
	return withTempDb(ctx, p.options.tempDbFactory, p.options.logger, func(tempDb *tempdb.Database) error {
		if err := setSchemaForEmptyDatabase(ctx, tempDb, p.current, p.options); err != nil {
			return fmt.Errorf("copying the current schema: %w", err)
		}
		if err := executeStatementsIgnoreTimeouts(ctx, tempDb.ConnPool, before); err != nil {
			return fmt.Errorf("renaming in the copy of the current schema: %w", err)
		}
		return fn(tempDb)
	})
}

// planColumns returns the stops of the columns that could be renamed and the rest of the plan. A table that was
// declined is dropped without a stop of its own: the option that was kept drops it.
func (p renamePlanner) planColumns(ctx context.Context, before []Statement, from schema.Schema, declined []string, refused refusedRenames) ([]Statement, error) {
	for {
		pairs, stops, renamed, err := p.planColumnRenames(ctx, before, from, declined, refused)
		var failed *refusedRename
		if errors.As(err, &failed) && ctx.Err() == nil {
			refused = refused.with(failed)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("planning possible renames: %w", err)
		}
		statements, err := p.planFrom(ctx, before, renamed, stops)
		if err != nil && len(pairs) > 0 && ctx.Err() == nil {
			// What a dropped object takes along can be something that no statement is planned for on a renamed one.
			for _, pair := range pairs {
				refused = refused.with(&refusedRename{pair: pair, reason: shortReason(err)})
			}
			statements, err = p.planFrom(ctx, before, from, nil)
		}
		if err != nil {
			return nil, err
		}
		refused.comment(statements)
		return keepDrops(statements, declined), nil
	}
}

// keepDrops puts the drop of each declined table and column in place of its stop.
func keepDrops(statements []Statement, declined []string) []Statement {
	var kept []Statement
	for _, stmt := range statements {
		stop, ok := stmt.StoredData.(*Stop)
		if ok && len(stop.Options) == 1 && stop.Options[0].Name == optionDrop && slices.Contains(declined, stop.Object) {
			kept = append(kept, stop.Options[0].Statements...)
			continue
		}
		kept = append(kept, stmt)
	}
	return kept
}

// planFrom adds to the stops the statements that lead from the schema that they leave to the target, and runs the
// plan with every option after the statements before.
func (p renamePlanner) planFrom(ctx context.Context, before []Statement, renamed schema.Schema, stops []Statement) ([]Statement, error) {
	rest, err := generateMigrationStatements(renamed, p.target, p.options)
	if err != nil {
		return nil, fmt.Errorf("generating plan statements: %w", err)
	}
	statements := append(stops, rest...)
	if p.options.validatePlan {
		for i := range mostOptions(statements) {
			if err := validateStatements(ctx, p.current, p.target, slices.Concat(before, withOption(statements, i)), p.options); err != nil {
				return nil, err
			}
		}
	}
	return statements, nil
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

// planColumnRenames returns the stops of the columns that could be renamed and the schema that the rest of the plan
// starts from. No other column could have become the candidate of a column, and it has no other one. The error of a
// pair that cannot be renamed is a *refusedRename.
func (p renamePlanner) planColumnRenames(ctx context.Context, before []Statement, current schema.Schema, declined []string, refused refusedRenames) ([]possibleRename, []Statement, schema.Schema, error) {
	group, err := findPossibleRenames(current, p.target, refused, declined)
	if err != nil || !group.isOfColumns() {
		return nil, nil, current, err
	}
	if p.options.tempDbFactory == nil {
		return nil, nil, current, fmt.Errorf("%s could have become %s: %w", group.pairs[0].from(), group.pairs[0].to(), errTempDbFactoryRequired)
	}
	var pairs []possibleRename
	var stops []Statement
	err = p.withCopy(ctx, before, func(tempDb *tempdb.Database) error {
		for _, next := range group.pairs {
			stop, renamed, err := planPossibleRename(ctx, tempDb, next, current, p.target, p.options)
			if err != nil {
				return &refusedRename{pair: next, reason: err}
			}
			stops = append(stops, stopFor(stop))
			pairs = append(pairs, next)
			current = renamed
		}
		return nil
	})
	return pairs, stops, current, err
}

// renaming is a rename that ran in a temporary database.
type renaming struct {
	// statements rename, and give a renamed column the type and the default of the target.
	statements []Statement
	// renamed is the schema after them.
	renamed schema.Schema
	column  targetColumn
	// alterColumn leads from the schema of the rename alone to renamed.
	alterColumn []Statement
}

// runRename runs the rename in the temporary database, which holds the current schema, and returns the schema
// after it.
func runRename(ctx context.Context, tempDb *tempdb.Database, pair possibleRename, current, target schema.Schema, options *planOptions) (renaming, error) {
	withNewSchema := withNamedSchemaOf(current, target, pair.newTable.SchemaName)
	createSchema, err := generateMigrationStatements(current, withNewSchema, options)
	if err != nil {
		return renaming{}, err
	}
	if err := executeStatementsIgnoreTimeouts(ctx, tempDb.ConnPool, createSchema); err != nil {
		return renaming{}, err
	}
	objects := newRenamedObjects(withNewSchema, target)
	objects.renamePossible(pair, withNewSchema)
	objects.followOwners(withNewSchema)
	renamed, err := objects.renamedSchema(ctx, tempDb, withNewSchema, options)
	if err != nil {
		return renaming{}, err
	}
	// A created column has the type of the target and fills the rows with its default, so a renamed one gets
	// both in the same option.
	column := withTargetColumn(renamed, target, pair)
	alterColumn, err := generateMigrationStatements(renamed, column.schema, options)
	if err != nil {
		return renaming{}, err
	}
	if len(alterColumn) > 0 {
		if err := executeStatementsIgnoreTimeouts(ctx, tempDb.ConnPool, withOption(alterColumn, 0)); err != nil {
			return renaming{}, err
		}
		// What reads the column can have changed with it.
		if renamed, err = rereadSchema(ctx, tempDb, column.schema, options); err != nil {
			return renaming{}, err
		}
	}
	return renaming{
		statements:  slices.Concat(createSchema, objects.statements, firstOptions(alterColumn)),
		renamed:     renamed,
		column:      column,
		alterColumn: alterColumn,
	}, nil
}

// planPossibleRename runs the rename of a column in the temporary database, which holds the current schema, and
// returns its stop with the schema that both options lead to.
func planPossibleRename(ctx context.Context, tempDb *tempdb.Database, pair possibleRename, current, target schema.Schema, options *planOptions) (ambiguousRename, schema.Schema, error) {
	done, err := runRename(ctx, tempDb, pair, current, target, options)
	if err != nil {
		return ambiguousRename{}, schema.Schema{}, err
	}
	stop := ambiguousRename{
		pair:          pair,
		rename:        done.statements,
		changesValues: done.column.changesValues,
		keepsDefault:  done.column.keepsDefault,
	}
	dropAndCreate, err := generateMigrationStatements(current, done.renamed, options)
	stop.dropAndCreate = withOption(dropAndCreate, 0)
	if err == nil && options.validatePlan {
		err = validateStatements(ctx, current, done.renamed, stop.dropAndCreate, options)
	}
	if err != nil {
		stop.notPlanned = shortReason(err)
	}
	return stop, done.renamed, nil
}

// renameGroup is every pair of the dropped and the added tables, or of the columns of the tables that stay, that
// could be a rename. Of the tables, and of the columns of each table, the most similar pair is the first.
type renameGroup struct {
	pairs []possibleRename
}

func (g renameGroup) isOfTables() bool {
	return len(g.pairs) > 0 && g.pairs[0].column == ""
}

func (g renameGroup) isOfColumns() bool {
	return len(g.pairs) > 0 && g.pairs[0].column != ""
}

// branching returns the pairs of which another pair has the same dropped or the same added object: the rename of
// one of them leaves another schema than the rename of another one.
func (g renameGroup) branching() []possibleRename {
	return slices.DeleteFunc(slices.Clone(g.pairs), func(pair possibleRename) bool {
		return !slices.ContainsFunc(g.pairs, func(other possibleRename) bool {
			return other != pair && (other.from() == pair.from() || other.to() == pair.to())
		})
	})
}

// findPossibleRenames returns the dropped and added tables, or columns of the tables that stay, that could be
// renames. Tables come first: the columns of a renamed one are compared after it. A declined table or column is
// dropped.
func findPossibleRenames(current, target schema.Schema, refused refusedRenames, declined []string) (renameGroup, error) {
	diff, _, err := buildSchemaDiff(current, target, nil)
	if err != nil {
		return renameGroup{}, err
	}
	isDeclined := func(pair possibleRename) bool { return slices.Contains(declined, pair.from()) }
	tables := func(from, to schema.Table) possibleRename {
		return possibleRename{table: from.SchemaQualifiedName, newTable: to.SchemaQualifiedName, keepsType: true}
	}
	pairs := slices.DeleteFunc(possiblePairs(diff.tableDiffs.deletes, diff.tableDiffs.adds, tables, tableSimilarity(current, target), refused), isDeclined)
	if len(pairs) > 0 {
		return renameGroup{pairs: pairs}, nil
	}
	for _, d := range diff.tableDiffs.alters {
		columns := func(from, to schema.Column) possibleRename {
			return possibleRename{
				table: d.new.SchemaQualifiedName, newTable: d.new.SchemaQualifiedName,
				column: from.Name, newColumn: to.Name, keepsType: !changesColumnType(from, to),
			}
		}
		pairs = append(pairs, slices.DeleteFunc(possiblePairs(d.columnsDiff.deletes, d.columnsDiff.adds, columns, columnSimilarity, refused), isDeclined)...)
	}
	return renameGroup{pairs: pairs}, nil
}

// possiblePairs returns the dropped and added objects of which a rename can turn one into the other. The most
// similar pair is the first; a similarity of 0 means that it cannot.
func possiblePairs[S schema.Object](
	dropped, added []S,
	pairOf func(dropped, added S) possibleRename,
	similarity func(dropped, added S) int,
	refused refusedRenames,
) []possibleRename {
	var pairs []possibleRename
	similarities := make(map[possibleRename]int)
	for _, d := range dropped {
		for _, a := range added {
			if pair := pairOf(d, a); similarity(d, a) > 0 && refused.allows(pair) {
				pairs = append(pairs, pair)
				similarities[pair] = similarity(d, a)
			}
		}
	}
	slices.SortStableFunc(pairs, func(a, b possibleRename) int { return similarities[b] - similarities[a] })
	return pairs
}

// tableSimilarity counts the columns with the same name, and those with the same type once more. A table that has
// both another name and another schema is another table. Of a table that shares a column, it counts the foreign keys
// that the added table keeps as well: one of its own with the same definition, and one of another table that
// referenced the dropped table and references the added one under the same name.
func tableSimilarity(current, target schema.Schema) func(dropped, added schema.Table) int {
	return func(dropped, added schema.Table) int {
		if dropped.SchemaName != added.SchemaName && dropped.EscapedName != added.EscapedName {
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
		if similarity == 0 {
			return 0
		}
		for _, old := range current.ForeignKeyConstraints {
			if slices.ContainsFunc(target.ForeignKeyConstraints, func(kept schema.ForeignKeyConstraint) bool {
				return keepsForeignKey(dropped.SchemaQualifiedName, added.SchemaQualifiedName, old, kept)
			}) {
				similarity++
			}
		}
		return similarity
	}
}

// keepsForeignKey reports whether the foreign key of the target is the one of the current schema, when the dropped
// table became the added one. A key of the dropped table that references it references the added one then.
func keepsForeignKey(dropped, added schema.SchemaQualifiedName, old, kept schema.ForeignKeyConstraint) bool {
	switch {
	case old.OwningTable == dropped && old.ForeignTable == dropped:
		return kept.OwningTable == added && kept.ForeignTable == added &&
			withoutReferencedTable(kept.ConstraintDef) == withoutReferencedTable(old.ConstraintDef)
	case old.OwningTable == dropped:
		return kept.OwningTable == added && kept.ConstraintDef == old.ConstraintDef
	case old.ForeignTable == dropped:
		return kept.OwningTable == old.OwningTable && kept.EscapedName == old.EscapedName && kept.ForeignTable == added
	default:
		return false
	}
}

// withoutReferencedTable leaves out of the definition of a foreign key the name of the table that it references,
// as PostgreSQL prints it after REFERENCES: identifiers, quoted or not, joined by dots.
func withoutReferencedTable(definition string) string {
	head, rest, ok := strings.Cut(definition, " REFERENCES ")
	if !ok {
		return definition
	}
	for {
		rest = afterIdentifier(rest)
		if !strings.HasPrefix(rest, ".") {
			return head + " REFERENCES " + rest
		}
		rest = rest[1:]
	}
}

// afterIdentifier returns the text after the identifier that it starts with, quoted or not.
func afterIdentifier(text string) string {
	if !strings.HasPrefix(text, `"`) {
		if i := strings.IndexAny(text, ".("); i >= 0 {
			return text[i:]
		}
		return ""
	}
	for i := 1; i < len(text); i++ {
		if text[i] != '"' {
			continue
		}
		if strings.HasPrefix(text[i+1:], `"`) {
			i++ // A quote inside a quoted identifier is doubled.
			continue
		}
		return text[i+1:]
	}
	return ""
}

// columnSimilarity is 0 when no statement turns the dropped column into the added one. The type counts most.
func columnSimilarity(dropped, added schema.Column) int {
	isGenerated := dropped.GeneratedColumnType != "" || added.GeneratedColumnType != ""
	if isGenerated && (dropped.GeneratedColumnType != added.GeneratedColumnType ||
		dropped.GenerationExpression != added.GenerationExpression || changesColumnType(dropped, added)) {
		return 0
	}
	similarity := 1
	if preservesValues(dropped, added) {
		similarity += 4
	}
	if !changesColumnType(dropped, added) {
		similarity += 4
	}
	if dropped.Default == added.Default {
		similarity++
	}
	if dropped.IsNullable == added.IsNullable {
		similarity++
	}
	return similarity
}

// withNamedSchemaOf returns the schema with the named one as the target has it, when it does not exist yet.
func withNamedSchemaOf(current, target schema.Schema, name string) schema.Schema {
	hasName := func(s schema.NamedSchema) bool { return s.Name == name }
	if i := slices.IndexFunc(target.NamedSchemas, hasName); i >= 0 && !slices.ContainsFunc(current.NamedSchemas, hasName) {
		current.NamedSchemas = append(slices.Clone(current.NamedSchemas), target.NamedSchemas[i])
	}
	return current
}

// targetColumn is a schema whose renamed column is closer to the target's.
type targetColumn struct {
	schema schema.Schema
	// changesValues is whether the type changes in a way that does not keep every value.
	changesValues bool
	// keepsDefault is whether the column does not get the default of the target.
	keepsDefault bool
}

// withTargetColumn returns the schema with the type and the default of the renamed column as the target has them,
// and lets the column be null where the target does. A default stays as it is when it needs something that the plan
// creates later, or a sequence, whose next value is a stop of its own.
func withTargetColumn(renamed, target schema.Schema, r possibleRename) targetColumn {
	result := targetColumn{schema: renamed}
	if r.column == "" {
		return result
	}
	result.schema.Tables = slices.Clone(renamed.Tables)
	table := &result.schema.Tables[slices.IndexFunc(renamed.Tables, func(t schema.Table) bool { return t.SchemaQualifiedName == r.table })]
	table.Columns = slices.Clone(table.Columns)
	column := &table.Columns[slices.IndexFunc(table.Columns, func(c schema.Column) bool { return c.Name == r.newColumn })]
	new := buildSchemaObjByNameMap(buildSchemaObjByNameMap(target.Tables)[r.table.GetName()].Columns)[r.newColumn]
	if column.GeneratedColumnType != "" {
		return result
	}

	result.changesValues = !preservesValues(*column, new)
	column.Type, column.Collation = new.Type, new.Collation
	column.HasUserDefinedType, column.Size = new.HasUserDefinedType, new.Size

	functions := buildSchemaObjByNameMap(renamed.Functions)
	needsLater := slices.ContainsFunc(new.DefaultDependsOnFunctions, func(f schema.SchemaQualifiedName) bool {
		_, exists := functions[f.GetName()]
		return !exists
	})
	switch {
	case column.Identity != nil:
		result.keepsDefault = new.Default != ""
	case needsLater || (new.Default != "" && !new.DefaultDrawsNothing) || new.HasUserDefinedType:
		result.keepsDefault = new.Default != column.Default
		if result.changesValues {
			// The old one is a value of the old type.
			column.Default, column.DefaultDependsOnFunctions, column.DefaultDrawsNothing = "", nil, false
		}
	default:
		column.Default, column.DefaultDependsOnFunctions, column.DefaultDrawsNothing = new.Default, new.DefaultDependsOnFunctions, new.DefaultDrawsNothing
	}

	isInPrimaryKey := slices.ContainsFunc(renamed.Indexes, func(i schema.Index) bool {
		return i.IsPk() && i.OwningRelName == r.table && slices.ContainsFunc(i.Columns, func(c schema.IndexColumn) bool { return c.Name == r.newColumn })
	})
	column.IsNullable = column.IsNullable || (new.IsNullable && !isInPrimaryKey && column.Identity == nil)
	return result
}

func (t *renamedObjects) renamePossible(r possibleRename, current schema.Schema) {
	table := t.relationNamed(r.table)
	switch {
	case r.isMove():
		t.move(table, r.newTable.SchemaName, current)
	case r.column == "":
		t.rename(table, unescapeIdentifier(r.newTable.EscapedName))
	default:
		t.rename(table.columnNamed(r.column), r.newColumn)
	}
}
