package diff

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/postgres-migration-planner/pgmp/pkg/tempdb"
)

// renamedSchema returns the current schema as the declared renames leave it. PostgreSQL itself does the
// renames, on a copy of the schema in a temporary database: it follows a name into every view, constraint,
// index, policy and function that it knows to use it.
func (t *declaredTransition) renamedSchema(ctx context.Context, current schema.Schema, options *planOptions) (schema.Schema, error) {
	if !slices.ContainsFunc(t.steps, func(s declaredStep) bool { return s.rename != nil }) {
		return current, nil
	}
	if options.tempDbFactory == nil {
		return schema.Schema{}, fmt.Errorf("cannot plan a rename: %w", errTempDbFactoryRequired)
	}
	var renamed schema.Schema
	err := withTempDb(ctx, options.tempDbFactory, options.logger, func(tempDb *tempdb.Database) error {
		if err := setSchemaForEmptyDatabase(ctx, tempDb, current, options); err != nil {
			return fmt.Errorf("copying the current schema: %w", err)
		}
		copied, err := schemaFromTempDb(ctx, tempDb, options)
		if err != nil {
			return fmt.Errorf("reading the copy of the current schema: %w", err)
		}
		if differences := compareSchemas(clearSkippedPrivileges(copied), clearSkippedPrivileges(current), options); differences != "" {
			return fmt.Errorf("the copy of the current schema differs from it:\n%s", differences)
		}
		routinesBefore, err := routineNamesByOID(ctx, tempDb.ConnPool)
		if err != nil {
			return err
		}
		if err := t.runSteps(ctx, tempDb.ConnPool); err != nil {
			return err
		}
		if renamed, err = schemaFromTempDb(ctx, tempDb, options); err != nil {
			return fmt.Errorf("reading the renamed schema: %w", err)
		}
		indexRenames := t.indexRenames(renamed)
		if len(indexRenames) > 0 {
			var statements []Statement
			for _, r := range indexRenames {
				statement := renameStatement("ALTER INDEX "+r.old.GetName()+" RENAME", r.new.Name)
				statements = append(statements, statement)
				t.steps = append(t.steps, declaredStep{rename: &statement})
			}
			if err := executeStatementsIgnoreTimeouts(ctx, tempDb.ConnPool, statements); err != nil {
				return fmt.Errorf("renaming the indexes: %w", err)
			}
			if renamed, err = schemaFromTempDb(ctx, tempDb, options); err != nil {
				return fmt.Errorf("reading the schema with the renamed indexes: %w", err)
			}
		}
		routinesAfter, err := routineNamesByOID(ctx, tempDb.ConnPool)
		if err != nil {
			return err
		}
		before := newNamesBefore(t, indexRenames, routinesBefore, routinesAfter)
		return before.restoreWhatTheCopyLacks(&renamed, current)
	})
	if err != nil {
		return schema.Schema{}, fmt.Errorf("renaming what the declarations name: %w", err)
	}
	return renamed, nil
}

// typeExpressionCheck is a constraint that holds a type expression during the renames. PostgreSQL prints
// the expression of a constraint with the names its columns have now.
type typeExpressionCheck struct {
	column *declaredColumn
	name   string
}

func (t *declaredTransition) runSteps(ctx context.Context, db *sql.DB) error {
	run := func(ddl string) error {
		return executeStatementsIgnoreTimeouts(ctx, db, []Statement{{DDL: ddl}})
	}
	var checks []typeExpressionCheck
	for i, step := range t.steps {
		if step.rename != nil {
			if err := run(step.rename.DDL); err != nil {
				return err
			}
			continue
		}
		if !slices.ContainsFunc(t.steps[i:], func(s declaredStep) bool { return s.rename != nil }) {
			continue
		}
		name, err := temporaryName(t.randReader)
		if err != nil {
			return err
		}
		if err := run(fmt.Sprintf("%s CHECK ((%s) IS NULL)",
			addConstraintPrefix(step.table, schema.EscapeIdentifier(name)), step.retype.expression)); err != nil {
			return fmt.Errorf("reading the expression of %s: %w", step.retype, err)
		}
		checks = append(checks, typeExpressionCheck{column: step.retype.column, name: name})
	}
	for _, check := range checks {
		var printed string
		if err := db.QueryRowContext(ctx,
			"SELECT pg_catalog.pg_get_expr(conbin, conrelid) FROM pg_catalog.pg_constraint WHERE conname = $1", check.name,
		).Scan(&printed); err != nil {
			return fmt.Errorf("reading a type expression after the renames: %w", err)
		}
		expression, isNullTest := strings.CutSuffix(printed, " IS NULL)")
		if !isNullTest {
			return fmt.Errorf("cannot follow the renames into the type expression of column %s: PostgreSQL prints it as %s",
				schema.EscapeIdentifier(check.column.current), printed)
		}
		check.column.typeExpression = strings.TrimPrefix(expression, "(")
		if err := run(dropConstraintDDL(check.column.relation.current, schema.EscapeIdentifier(check.name))); err != nil {
			return err
		}
	}
	return nil
}

func routineNamesByOID(ctx context.Context, db *sql.DB) (map[int64]string, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT p.oid::BIGINT, p.proname::TEXT, pg_catalog.pg_get_function_identity_arguments(p.oid), n.nspname::TEXT
		FROM pg_catalog.pg_proc AS p
		INNER JOIN pg_catalog.pg_namespace AS n ON p.pronamespace = n.oid`)
	if err != nil {
		return nil, fmt.Errorf("reading the names of the routines: %w", err)
	}
	defer rows.Close()
	names := make(map[int64]string)
	for rows.Next() {
		var oid int64
		var name, identityArguments, schemaName string
		if err := rows.Scan(&oid, &name, &identityArguments, &schemaName); err != nil {
			return nil, fmt.Errorf("reading the names of the routines: %w", err)
		}
		names[oid] = schema.BuildProcName(name, identityArguments, schemaName).GetName()
	}
	return names, rows.Err()
}

type indexRename struct {
	old, new schema.Index
}

// indexRenames returns the indexes of renamed tables and columns that the target has under another name and
// that are otherwise the same. Building them again would leave the table without them for a while.
func (t *declaredTransition) indexRenames(renamed schema.Schema) []indexRename {
	renamedColumns := make(map[lostObject]bool)
	for _, r := range t.relations {
		for _, c := range r.columns {
			renamedColumns[c.lostObject()] = r.isRenamed() || c.original != c.current
		}
	}
	oldNames, targetNames := buildSchemaObjByNameMap(renamed.Indexes), buildSchemaObjByNameMap(t.target.Indexes)
	taken := make(map[string]bool)
	var renames []indexRename
	for _, old := range renamed.Indexes {
		if _, isKept := targetNames[old.GetName()]; isKept || !slices.ContainsFunc(old.Columns, func(c schema.IndexColumn) bool {
			return renamedColumns[lostObject{relation: old.OwningRelName.GetName(), column: c.Name}]
		}) {
			continue
		}
		for _, new := range t.target.Indexes {
			if _, isTaken := oldNames[new.GetName()]; !isTaken && !taken[new.GetName()] && isSameIndexUnderAnotherName(old, new) {
				renames = append(renames, indexRename{old: old, new: new})
				taken[new.GetName()] = true
				break
			}
		}
	}
	return renames
}

var indexNameInDefinition = regexp.MustCompile(`^(CREATE (?:UNIQUE )?INDEX )(?:"(?:[^"]|"")+"|\S+)( ON )`)

func isSameIndexUnderAnotherName(old, new schema.Index) bool {
	withoutName := func(i schema.Index) schema.Index {
		i.Name = ""
		i.GetIndexDefStmt = schema.GetIndexDefStatement(indexNameInDefinition.ReplaceAllString(string(i.GetIndexDefStmt), "$1$2"))
		if i.Constraint != nil {
			constraint := *i.Constraint
			constraint.EscapedConstraintName = ""
			constraint.Description = ""
			i.Constraint = &constraint
		}
		return i
	}
	return cmp.Equal(withoutName(old), withoutName(new), cmpopts.EquateEmpty(),
		cmpopts.IgnoreFields(schema.Index{}, "IsInvalid", "Description"))
}

// namesBefore finds the object of the current schema that an object of the renamed schema was.
type namesBefore struct {
	relations map[string]*declaredRelation
	indexes   map[string]string
	routines  map[string]string
	// rewriteTitle puts the new names into the name of an unmodelled object.
	rewriteTitle *strings.Replacer
}

func newNamesBefore(t *declaredTransition, indexRenames []indexRename, routinesBefore, routinesAfter map[int64]string) namesBefore {
	before := namesBefore{
		relations: make(map[string]*declaredRelation),
		indexes:   make(map[string]string),
		routines:  make(map[string]string),
	}
	// GetUnmodelledObjects writes a title without escaping what is between the quotes.
	title := func(name schema.SchemaQualifiedName) string {
		return fmt.Sprintf(`"%s"."%s"`, name.SchemaName, unescapeIdentifier(name.EscapedName))
	}
	columnTitle := func(name string, table schema.SchemaQualifiedName) string {
		return fmt.Sprintf(`column "%s" of table %s`, name, title(table))
	}
	var columnTitles, titles []string
	for _, r := range t.relations {
		before.relations[r.current.GetName()] = r
		titles = append(titles, title(r.original), title(r.current))
		for _, c := range r.columns {
			columnTitles = append(columnTitles, columnTitle(c.original, r.original), columnTitle(c.current, r.current))
		}
	}
	for _, r := range indexRenames {
		before.indexes[r.new.GetName()] = r.old.GetName()
		titles = append(titles, title(r.old.GetSchemaQualifiedName()), title(r.new.GetSchemaQualifiedName()))
	}
	before.rewriteTitle = strings.NewReplacer(append(columnTitles, titles...)...)
	for oid, name := range routinesAfter {
		before.routines[name] = routinesBefore[oid]
	}
	return before
}

func (b namesBefore) relation(name string) string {
	if r, ok := b.relations[name]; ok {
		return r.original.GetName()
	}
	return name
}

func (b namesBefore) index(name string) string {
	if old, ok := b.indexes[name]; ok {
		return old
	}
	return name
}

func (b namesBefore) routine(name string) string { return b.routines[name] }

func unchangedName(name string) string { return name }

// restoreWhatTheCopyLacks takes from the current schema what its copy in a temporary database does not
// have: the session and the server, privileges, unmodelled objects and whatever else the comparison of two
// schemas leaves out (see schemaComparisonOptions).
func (b namesBefore) restoreWhatTheCopyLacks(renamed *schema.Schema, current schema.Schema) error {
	renamed.ApplyingRole, renamed.ServerVersionNum = current.ApplyingRole, current.ServerVersionNum
	renamed.DefaultPrivileges = current.DefaultPrivileges
	renamed.DefaultPrivilegesOutsideFilter = current.DefaultPrivilegesOutsideFilter
	renamed.UnmodelledObjects = nil
	for _, object := range current.UnmodelledObjects {
		renamed.UnmodelledObjects = append(renamed.UnmodelledObjects, b.renamedUnmodelledObject(object))
	}
	for _, err := range []error{
		restore(renamed.NamedSchemas, current.NamedSchemas, unchangedName, func(to *schema.NamedSchema, from schema.NamedSchema) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.Extensions, current.Extensions, unchangedName, func(to *schema.Extension, from schema.Extension) {
			to.PrecedesDefaultPrivileges = from.PrecedesDefaultPrivileges
		}),
		restore(renamed.Enums, current.Enums, unchangedName, func(to *schema.Enum, from schema.Enum) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.CompositeTypes, current.CompositeTypes, unchangedName, func(to *schema.CompositeType, from schema.CompositeType) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.Domains, current.Domains, unchangedName, func(to *schema.Domain, from schema.Domain) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.Tables, current.Tables, b.relation, func(to *schema.Table, from schema.Table) {
			b.restoreTable(b.relations[to.GetName()], to, from)
		}),
		restore(renamed.Sequences, current.Sequences, b.relation, func(to *schema.Sequence, from schema.Sequence) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.Indexes, current.Indexes, b.index, func(to *schema.Index, from schema.Index) {
			to.IsInvalid = from.IsInvalid
		}),
		restore(renamed.Views, current.Views, unchangedName, func(to *schema.View, from schema.View) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.MaterializedViews, current.MaterializedViews, unchangedName, func(to *schema.MaterializedView, from schema.MaterializedView) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.Functions, current.Functions, b.routine, func(to *schema.Function, from schema.Function) {
			to.Privileges = from.Privileges
		}),
		restore(renamed.Procedures, current.Procedures, b.routine, func(to *schema.Procedure, from schema.Procedure) {
			to.Privileges = from.Privileges
		}),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

func restore[S schema.Object](renamed, current []S, nameBefore func(string) string, copyTo func(to *S, from S)) error {
	currentByName := buildSchemaObjByNameMap(current)
	for i := range renamed {
		from, ok := currentByName[nameBefore(renamed[i].GetName())]
		if !ok {
			return fmt.Errorf("%s is not in the current schema under any name", renamed[i].GetName())
		}
		copyTo(&renamed[i], from)
	}
	return nil
}

func (b namesBefore) restoreTable(names *declaredRelation, to *schema.Table, from schema.Table) {
	to.Privileges = from.Privileges
	to.IsNamedByPublication = from.IsNamedByPublication
	to.ColumnPrivileges = nil
	for _, p := range from.ColumnPrivileges {
		p.ColumnName = names.columnOriginallyNamed(p.ColumnName).current
		to.ColumnPrivileges = append(to.ColumnPrivileges, p)
	}
	fromColumns := buildSchemaObjByNameMap(from.Columns)
	for i := range to.Columns {
		original := names.columnNamed(to.Columns[i].Name).original
		to.Columns[i].HasMissingValOptimization = fromColumns[original].HasMissingValOptimization
	}
}

// renamedUnmodelledObject renames what the object is named after, is part of and uses. A definition that
// spells a name out stays, so the object differs from the target's and the plan is refused.
func (b namesBefore) renamedUnmodelledObject(object schema.UnmodelledObject) schema.UnmodelledObject {
	object.Name = b.rewriteTitle.Replace(object.Name)
	if object.PartOf != nil {
		partOf := b.renamedReference(*object.PartOf)
		object.PartOf = &partOf
	}
	dependsOn := object.DependsOn
	object.DependsOn = nil
	for _, used := range dependsOn {
		object.DependsOn = append(object.DependsOn, b.renamedReference(used))
	}
	return object
}

func (b namesBefore) renamedReference(reference schema.ObjectReference) schema.ObjectReference {
	for _, r := range b.relations {
		if r.original != reference.Name {
			continue
		}
		switch reference.Kind {
		case schema.ObjectReferenceKindColumn, schema.ObjectReferenceKindColumnStorage:
			for _, c := range r.columns {
				if schema.EscapeIdentifier(c.original) == reference.EscapedPart {
					reference.EscapedPart = schema.EscapeIdentifier(c.current)
					break
				}
			}
			reference.Name = r.current
		case schema.ObjectReferenceKindRelation, schema.ObjectReferenceKindConstraint:
			reference.Name = r.current
		}
		return reference
	}
	return reference
}
