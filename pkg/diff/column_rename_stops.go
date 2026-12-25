package diff

import (
	"context"
	"errors"
	"slices"

	"github.com/google/go-cmp/cmp"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

// The stops of the vanished columns of a table that share candidates are a tree: the stop of the first column has an
// option for each candidate and one that drops it, and the stop of the next column is inside each of them. A path
// through the tree ends with the statements that lead from the schema after its renames to one schema that every path
// reaches. So the rest of the plan is there once, after the tree.

var errTooManyColumnRenamePaths = errors.New("the stops of the columns have too many paths")

// columnRenamePath is a choice for each vanished column of a group.
type columnRenamePath struct {
	// renames are the statements of the kept renames as a temporary database runs them, and renamed is the schema after
	// them.
	renames []Statement
	renamed schema.Schema
	// source holds the vanished column that each new one was, by the name of the new one.
	source map[string]string
	// declined are the columns whose option to be dropped was kept.
	declined []string
	// closing leads from renamed to the schema that every path of the group reaches, unless err says why not.
	closing []Statement
	err     error
}

// columnRenameChoice is the stop of a column in the tree, or the end of a path.
type columnRenameChoice struct {
	path *columnRenamePath

	renames       []columnRenameOption
	dropAndCreate *columnRenameChoice
}

type columnRenameOption struct {
	pair possibleRename
	done renaming
	next *columnRenameChoice
}

// columnGroupPlanner plans the stops of the vanished columns of a table that share candidates.
type columnGroupPlanner struct {
	renamePlanner
	// before leads from the current schema to start.
	before []Statement
	start  schema.Schema
	pairs  []possibleRename
	// tempDb holds start, and the schema that every path reaches once the group is planned.
	tempDb *tempdb.Database
	paths  []*columnRenamePath
}

// plan returns the stop of the group and the schema that every path through it reaches. The pairs that cannot be
// renamed are an error of the type refusedRenames.
func (g *columnGroupPlanner) plan(ctx context.Context) (Statement, schema.Schema, error) {
	if countPaths(g.pairs, maxRenamePaths+1) > maxRenamePaths {
		return Statement{}, schema.Schema{}, g.refuseAll(errTooManyColumnRenamePaths)
	}
	tree, err := g.choices(ctx, columnRenamePath{renamed: g.start, source: make(map[string]string)}, g.pairs, true)
	if err != nil {
		return Statement{}, schema.Schema{}, err
	}
	end, err := g.close(ctx)
	if err != nil {
		return Statement{}, schema.Schema{}, err
	}
	statements, err := g.statements(tree, end)
	if err != nil {
		return Statement{}, schema.Schema{}, g.refuseAll(shortReason(err))
	}
	return statements[0], end, nil
}

func (g *columnGroupPlanner) refuseAll(reason error) error {
	var refused refusedRenames
	for _, pair := range g.pairs {
		refused = refused.with(&refusedRename{pair: pair, reason: reason})
	}
	return refused
}

// refusePath refuses the renames of a path that does not reach the end, so that the group is planned without them.
func (g *columnGroupPlanner) refusePath(path *columnRenamePath) error {
	var refused refusedRenames
	for _, pair := range g.pairs {
		if path.source[pair.newColumn] == pair.column {
			refused = refused.with(&refusedRename{pair: pair, reason: shortReason(path.err)})
		}
	}
	return refused
}

// choices runs the renames of every path. The first path runs in the temporary database of the group.
func (g *columnGroupPlanner) choices(ctx context.Context, path columnRenamePath, left []possibleRename, isFirstPath bool) (*columnRenameChoice, error) {
	if len(left) == 0 {
		g.paths = append(g.paths, &path)
		return &columnRenameChoice{path: &path}, nil
	}
	column := left[0].column
	without := func(isTaken func(possibleRename) bool) []possibleRename {
		return slices.DeleteFunc(slices.Clone(left), func(p possibleRename) bool { return p.column == column || isTaken(p) })
	}
	choice := &columnRenameChoice{}
	for _, pair := range left {
		if pair.column != column {
			continue
		}
		option := columnRenameOption{pair: pair}
		isFirst := isFirstPath && len(choice.renames) == 0
		rename := func(tempDb *tempdb.Database) error {
			var err error
			option.done, err = runRename(ctx, tempDb, pair, path.renamed, g.target, g.options)
			return err
		}
		var err error
		if isFirst {
			err = rename(g.tempDb)
		} else {
			err = g.withCopy(ctx, slices.Concat(g.before, path.renames), rename)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return nil, refusedRenames{{pair: pair, reason: shortReason(err)}}
		}
		next := columnRenamePath{
			renames: slices.Concat(path.renames, withFilledHoles(option.done.statements)), renamed: option.done.renamed,
			source: map[string]string{pair.newColumn: column}, declined: path.declined,
		}
		for new, old := range path.source {
			next.source[new] = old
		}
		option.next, err = g.choices(ctx, next, without(func(p possibleRename) bool { return p.newColumn == pair.newColumn }), isFirst)
		if err != nil {
			return nil, err
		}
		choice.renames = append(choice.renames, option)
	}
	path.declined = append(slices.Clip(path.declined), column)
	var err error
	choice.dropAndCreate, err = g.choices(ctx, path, without(func(possibleRename) bool { return false }), false)
	return choice, err
}

// close plans the end of every path and returns the schema that they reach.
func (g *columnGroupPlanner) close(ctx context.Context) (schema.Schema, error) {
	end := g.end()
	for i, path := range g.paths {
		path.closing, path.err = generateMigrationStatements(path.renamed, end, g.options)
		unchecked := 0
		if i == 0 {
			unchecked = 1
			// The temporary database is where this path left it, and the next group starts from the end of this one.
			if path.err == nil && len(path.closing) > 0 {
				path.err = executeStatementsIgnoreTimeouts(ctx, g.tempDb.ConnPool, withOption(path.closing, 0))
			}
			if path.err == nil {
				end, path.err = rereadSchema(ctx, g.tempDb, end, g.options)
			}
			if path.err != nil {
				return schema.Schema{}, errors.Join(ctx.Err(), g.refusePath(path))
			}
		}
		if path.err == nil && g.options.validatePlan {
			for option := unchecked; option < mostOptions(path.closing); option++ {
				if path.err = validateStatements(ctx, g.start, end, slices.Concat(path.renames, withOption(path.closing, option)), g.options); path.err != nil {
					break
				}
			}
		}
		if ctx.Err() != nil {
			return schema.Schema{}, ctx.Err()
		}
		path.closing = keepOnlyOptions(path.closing, path.followsFromDrops(g.pairs[0].table))
	}
	return end, nil
}

// followsFromDrops reports whether the only option of a stop is a part of an option to drop a column that was kept:
// the drop, and the new expression of a generated column that reads the dropped one.
func (p *columnRenamePath) followsFromDrops(table schema.SchemaQualifiedName) func(object, option string) bool {
	drops, recomputes := make(map[string]bool), make(map[string]bool)
	for _, column := range p.declined {
		drops[columnObject(table, column)] = true
	}
	for _, column := range buildSchemaObjByNameMap(p.renamed.Tables)[table.GetName()].Columns {
		if slices.ContainsFunc(column.GenerationDependsOnColumns, func(read string) bool { return slices.Contains(p.declined, read) }) {
			recomputes[columnObject(table, column.Name)] = true
		}
	}
	return func(object, option string) bool {
		return option == optionDrop && drops[object] || option == optionSetExpression && recomputes[object]
	}
}

// statements returns the stop of a column with everything inside its options, or the end of a path.
func (g *columnGroupPlanner) statements(choice *columnRenameChoice, end schema.Schema) ([]Statement, error) {
	if choice.path != nil {
		return choice.path.closing, choice.path.err
	}
	stop := vanishedObject{vanished: choice.renames[0].pair.from()}
	for _, option := range choice.renames {
		rest, err := g.statements(option.next, end)
		if err != nil {
			stop.refused = append(stop.refused, &refusedRename{pair: option.pair, reason: shortReason(err)})
			continue
		}
		rename := renameOption{pair: option.pair, statements: slices.Concat(option.done.statements, rest)}
		if option.done.column.changesValues {
			rename.comment = "The type changes as well: write the expression that gives each row its new value. The values can change."
		}
		stop.renames = append(stop.renames, rename)
	}
	var err error
	if stop.dropAndCreate, err = g.statements(choice.dropAndCreate, end); err != nil {
		if len(stop.renames) == 0 {
			return nil, err
		}
		stop.notPlanned = shortReason(err)
	}
	stop.createsWithoutDefault = slices.ContainsFunc(choice.renames, func(option columnRenameOption) bool {
		column := columnOf(end, option.pair.table, option.pair.newColumn)
		return column.Default != columnOf(g.target, option.pair.table, option.pair.newColumn).Default
	})
	return []Statement{stopFor(stop)}, nil
}

func columnOf(s schema.Schema, table schema.SchemaQualifiedName, name string) schema.Column {
	return buildSchemaObjByNameMap(buildSchemaObjByNameMap(s.Tables)[table.GetName()].Columns)[name]
}

// end returns the schema that every path of the group reaches: the table has none of the vanished columns and all of
// the new ones, and of what the paths leave differently it has the version of the target where a path leaves that one.
//
// Of the rest, what PostgreSQL checks against the rows is not there: the target does not ask the rows for it, so a path
// could fail on them where the target does not. Neither is an index of its own, as it would be built for nothing.
// Everything else is as the first path leaves it, or as the target has it where the first path leaves it reading a
// vanished column.
func (g *columnGroupPlanner) end() schema.Schema {
	first, table := g.paths[0], g.pairs[0].table
	end := first.renamed
	isVanished, isNew := make(map[string]bool), make(map[string]bool)
	for _, pair := range g.pairs {
		isVanished[pair.column], isNew[pair.newColumn] = true, true
	}
	// left are the vanished columns that the first path drops.
	left := make(map[string]bool)
	for column := range isVanished {
		left[column] = true
	}
	for _, old := range first.source {
		delete(left, old)
	}
	readsLeft := func(name schema.SchemaQualifiedName, columns []string) bool {
		return name == table && slices.ContainsFunc(columns, func(c string) bool { return left[c] })
	}
	anyReadsLeft := func(dependencies []schema.TableDependency) bool {
		return slices.ContainsFunc(dependencies, func(d schema.TableDependency) bool { return readsLeft(d.SchemaQualifiedName, d.Columns) })
	}
	isEqual := func(a, b any) bool { return cmp.Equal(a, b, schemaComparisonOptions(g.options)) }

	end.Indexes = onlyOfTarget(g.paths, g.target, func(s schema.Schema) []schema.Index { return s.Indexes }, isEqual,
		func(a, b schema.Index) bool { return isSameIndexUnderAnotherName(a, b) })
	end.ForeignKeyConstraints = onlyOfTarget(g.paths, g.target, func(s schema.Schema) []schema.ForeignKeyConstraint { return s.ForeignKeyConstraints }, isEqual,
		func(a, b schema.ForeignKeyConstraint) bool {
			return a.ForeignTable == b.ForeignTable && a.ConstraintDef == b.ConstraintDef
		})
	end.ExtendedStatistics = onlyOfTarget(g.paths, g.target, func(s schema.Schema) []schema.ExtendedStatistics { return s.ExtendedStatistics }, isEqual, nil)

	end.Views = ofTargetOrFirst(g.paths, g.target, func(s schema.Schema) []schema.View { return s.Views }, isEqual,
		func(v schema.View) bool { return anyReadsLeft(v.TableDependencies) })
	end.MaterializedViews = ofTargetOrFirst(g.paths, g.target, func(s schema.Schema) []schema.MaterializedView { return s.MaterializedViews }, isEqual,
		func(v schema.MaterializedView) bool { return anyReadsLeft(v.TableDependencies) })
	end.Functions = ofTargetOrFirst(g.paths, g.target, func(s schema.Schema) []schema.Function { return s.Functions }, isEqual,
		func(f schema.Function) bool {
			return slices.ContainsFunc(f.DependsOnRelationColumns, func(d schema.RelationColumnDependency) bool {
				return readsLeft(d.SchemaQualifiedName, []string{d.Column})
			})
		})
	// The schema does not say which columns these read.
	end.Procedures = ofTargetOrFirst(g.paths, g.target, func(s schema.Schema) []schema.Procedure { return s.Procedures }, isEqual,
		func(schema.Procedure) bool { return len(left) > 0 })
	end.Triggers = ofTargetOrFirst(g.paths, g.target, func(s schema.Schema) []schema.Trigger { return s.Triggers }, isEqual,
		func(schema.Trigger) bool { return len(left) > 0 })

	end.Tables = slices.Clone(end.Tables)
	for i := range end.Tables {
		t := &end.Tables[i]
		of := func(s schema.Schema) schema.Table { return buildSchemaObjByNameMap(s.Tables)[t.GetName()] }
		t.CheckConstraints = onlyOfTarget(g.paths, g.target, func(s schema.Schema) []schema.CheckConstraint { return of(s).CheckConstraints }, isEqual,
			func(a, b schema.CheckConstraint) bool {
				return a.Expression == b.Expression && a.IsInheritable == b.IsInheritable
			})
		t.Policies = ofTargetOrFirst(g.paths, g.target, func(s schema.Schema) []schema.Policy { return of(s).Policies }, isEqual,
			func(p schema.Policy) bool { return readsLeft(t.SchemaQualifiedName, p.Columns) })
		if t.SchemaQualifiedName == table {
			g.endColumns(t, &end, isVanished, isNew, left)
		}
	}
	return end
}

// endColumns gives the table of the group its columns with what belongs to them.
func (g *columnGroupPlanner) endColumns(t *schema.Table, end *schema.Schema, isVanished, isNew, left map[string]bool) {
	first := g.paths[0]
	of := func(s schema.Schema) schema.Table { return buildSchemaObjByNameMap(s.Tables)[t.GetName()] }
	targetTable := of(g.target)
	isOfGroup := func(column string) bool { return isVanished[column] || isNew[column] }
	isEqual := func(a, b any) bool { return cmp.Equal(a, b, schemaComparisonOptions(g.options)) }
	withoutGroup := func(s schema.Schema) []schema.Column {
		return slices.DeleteFunc(slices.Clone(of(s).Columns), func(c schema.Column) bool { return isOfGroup(c.Name) })
	}
	// Another column differs only where it is generated from one of the group.
	t.Columns = ofTargetOrFirst(g.paths, g.target, withoutGroup, isEqual, func(c schema.Column) bool {
		return slices.ContainsFunc(c.GenerationDependsOnColumns, func(name string) bool { return left[name] })
	})
	t.ColumnPrivileges = slices.DeleteFunc(slices.Clone(t.ColumnPrivileges), func(p schema.ColumnPrivilege) bool { return isOfGroup(p.ColumnName) })
	end.NotNullConstraints = slices.DeleteFunc(slices.Clone(end.NotNullConstraints), func(c schema.NotNullConstraint) bool {
		return c.Table == t.SchemaQualifiedName && isOfGroup(c.Column)
	})
	end.Sequences = slices.DeleteFunc(slices.Clone(end.Sequences), func(s schema.Sequence) bool {
		return s.Owner != nil && s.Owner.TableName == t.SchemaQualifiedName && isOfGroup(s.Owner.ColumnName) && (s.IsIdentity || left[s.Owner.ColumnName])
	})
	for _, new := range targetTable.Columns {
		if !isNew[new.Name] {
			continue
		}
		path := g.paths[slices.IndexFunc(g.paths, func(p *columnRenamePath) bool { return p.source[new.Name] != "" })]
		pathTable := of(path.renamed)
		column := buildSchemaObjByNameMap(pathTable.Columns)[new.Name]
		if column.Default != new.Default && path != first {
			column.Default, column.DefaultDependsOnFunctions, column.DefaultDrawsNothing = "", nil, false
		}
		if !isEqual(column.Identity, new.Identity) {
			column.Identity = nil // A created column would fill the rows with numbers.
		}
		for _, s := range path.renamed.Sequences {
			if s.IsIdentity && column.Identity != nil && s.Owner != nil && s.Owner.TableName == t.SchemaQualifiedName && s.Owner.ColumnName == new.Name {
				end.Sequences = append(end.Sequences, s)
			}
		}
		isInPrimaryKey := slices.ContainsFunc(end.Indexes, func(i schema.Index) bool {
			return i.IsPk() && i.OwningRelName == t.SchemaQualifiedName && slices.ContainsFunc(i.Columns, func(c schema.IndexColumn) bool {
				return c.Name == new.Name && c.Read == schema.IndexColumnReadKey
			})
		})
		column.IsNullable = column.IsNullable || (new.IsNullable && !isInPrimaryKey && column.Identity == nil)
		if !column.IsNullable {
			for _, c := range path.renamed.NotNullConstraints {
				if c.Table == t.SchemaQualifiedName && c.Column == new.Name {
					end.NotNullConstraints = append(end.NotNullConstraints, c)
				}
			}
		}
		for _, p := range pathTable.ColumnPrivileges {
			if p.ColumnName == new.Name && slices.Contains(targetTable.ColumnPrivileges, p) {
				t.ColumnPrivileges = append(t.ColumnPrivileges, p)
			}
		}
		t.Columns = append(t.Columns, column)
	}
	if t.ReplicaIdentity.IsIndex() && !slices.ContainsFunc(end.Indexes, func(i schema.Index) bool {
		return i.OwningRelName == t.SchemaQualifiedName && schema.ReplicaIdentityUsingIndex(i.Name) == t.ReplicaIdentity
	}) {
		t.ReplicaIdentity = schema.ReplicaIdentityNothing // As PostgreSQL has it without the index.
	}
}

// ofPaths returns the objects that every path leaves the same, the version of the target where the paths differ and one
// of them leaves that one, and otherwise what the function says.
func ofPaths[S schema.Object](
	paths []*columnRenamePath, target schema.Schema, of func(schema.Schema) []S,
	isEqual func(a, b any) bool, isTarget func(ofPath, ofTarget S) bool,
	otherwise func(ofFirst, ofTarget *S) *S,
) []S {
	if isTarget == nil {
		isTarget = func(a, b S) bool { return isEqual(a, b) }
	}
	var byName []map[string]S
	var names []string
	isNamed := make(map[string]bool)
	for _, path := range paths {
		objects := of(path.renamed)
		byName = append(byName, buildSchemaObjByNameMap(objects))
		for _, o := range objects {
			if !isNamed[o.GetName()] {
				names, isNamed[o.GetName()] = append(names, o.GetName()), true
			}
		}
	}
	version := func(objects map[string]S, name string) *S {
		if o, ok := objects[name]; ok {
			return &o
		}
		return nil
	}
	targets := buildSchemaObjByNameMap(of(target))
	var end []S
	for _, name := range names {
		first, wanted := version(byName[0], name), version(targets, name)
		isSame := first != nil
		var kept *S
		for _, objects := range byName {
			v := version(objects, name)
			isSame = isSame && v != nil && isEqual(*first, *v)
			if kept == nil && v != nil && wanted != nil && isTarget(*v, *wanted) {
				kept = v
			}
		}
		switch {
		case isSame:
			kept = first
		case kept == nil:
			kept = otherwise(first, wanted)
		}
		if kept != nil {
			end = append(end, *kept)
		}
	}
	return end
}

func onlyOfTarget[S schema.Object](
	paths []*columnRenamePath, target schema.Schema, of func(schema.Schema) []S, isEqual func(a, b any) bool, isTarget func(ofPath, ofTarget S) bool,
) []S {
	return ofPaths(paths, target, of, isEqual, isTarget, func(_, _ *S) *S { return nil })
}

func ofTargetOrFirst[S schema.Object](
	paths []*columnRenamePath, target schema.Schema, of func(schema.Schema) []S, isEqual func(a, b any) bool, readsLeft func(S) bool,
) []S {
	return ofPaths(paths, target, of, isEqual, nil, func(first, wanted *S) *S {
		if first == nil || readsLeft(*first) {
			return wanted
		}
		return first
	})
}
