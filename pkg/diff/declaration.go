package diff

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// declaration is one line of a declaration file: a rename, or the consent to a loss of values.
type declaration interface {
	fmt.Stringer
	// declare takes the step on the objects as the declarations before it left them. It fails when they are
	// not what the line says.
	declare(transition *declaredTransition) error
	// verify fails when the whole transition, with every declaration in it, does not need the line.
	verify(needs *transitionNeeds) error
}

// declarationForm is one way to write a declaration. The syntax is what an error shows and what a line is
// read with: <expression> is the rest of the line, any other <name> is an SQL identifier.
type declarationForm struct {
	syntax string
	line   *regexp.Regexp
	build  func(line declarationLine, values []string) declaration
}

var declarationForms = []declarationForm{
	newDeclarationForm("rename column <schema>.<table>.<old> to <new>", newRenameColumn),
	newDeclarationForm("rename table <schema>.<old> to <new>", newRenameTable),
	newDeclarationForm("delete data <schema>.<table or sequence> discarded", newDeleteRelationData),
	newDeclarationForm("delete data <schema>.<table>.<column> discarded", newDeleteColumnData),
	newDeclarationForm("delete data <schema>.<table>.<column> moved to <schema>.<table>.<column>", newMoveColumnData),
	newDeclarationForm("retype column <schema>.<table>.<column> using <expression>", newRetypeColumn),
}

var (
	declarationPlaceholder = regexp.MustCompile(`<[^>]+>`)
	declarationIdentifier  = `("(?:[^"]|"")+"|[\pL_][\pL\pN_$]*)`
)

func newDeclarationForm(syntax string, build func(declarationLine, []string) declaration) declarationForm {
	pattern := declarationPlaceholder.ReplaceAllStringFunc(syntax, func(placeholder string) string {
		if placeholder == "<expression>" {
			return "(.+)"
		}
		return "\x00"
	})
	pattern = strings.ReplaceAll(pattern, ".\x00", `\.`+"\x00")
	pattern = strings.ReplaceAll(pattern, " ", `\s+`)
	pattern = strings.ReplaceAll(pattern, "\x00", declarationIdentifier)
	return declarationForm{syntax: syntax, line: regexp.MustCompile(`(?i)^` + pattern + `$`), build: build}
}

// parseDeclarations reads a declaration file: one declaration per line, in the order the changes were
// merged. An empty line and a line that starts with -- say nothing.
func parseDeclarations(file string) ([]declaration, error) {
	var declarations []declaration
	for i, text := range strings.Split(file, "\n") {
		text = strings.TrimSpace(text)
		if text == "" || strings.HasPrefix(text, "--") {
			continue
		}
		parsed, err := parseDeclaration(declarationLine{number: i + 1, text: text})
		if err != nil {
			return nil, err
		}
		declarations = append(declarations, parsed)
	}
	return declarations, nil
}

func parseDeclaration(line declarationLine) (declaration, error) {
	var syntaxes []string
	for _, form := range declarationForms {
		if values := form.line.FindStringSubmatch(line.text); values != nil {
			return form.build(line, values[1:]), nil
		}
		syntaxes = append(syntaxes, form.syntax)
	}
	return nil, fmt.Errorf("%s is none of the forms:\n- %s", line, strings.Join(syntaxes, "\n- "))
}

type declarationLine struct {
	number int
	text   string
}

func (l declarationLine) String() string {
	return fmt.Sprintf("declaration %q on line %d", l.text, l.number)
}

func (l declarationLine) stale(format string, args ...any) error {
	return fmt.Errorf("%s is stale: %s", l, fmt.Sprintf(format, args...))
}

// unescapeIdentifier returns the name an SQL identifier stands for: PostgreSQL reads an unquoted one in
// lower case.
func unescapeIdentifier(identifier string) string {
	if strings.HasPrefix(identifier, `"`) {
		return strings.ReplaceAll(identifier[1:len(identifier)-1], `""`, `"`)
	}
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, identifier)
}

func relationName(schemaName, name string) schema.SchemaQualifiedName {
	return schema.SchemaQualifiedName{
		SchemaName:  unescapeIdentifier(schemaName),
		EscapedName: schema.EscapeIdentifier(unescapeIdentifier(name)),
	}
}

type renameColumn struct {
	declarationLine
	table    schema.SchemaQualifiedName
	old, new string
	column   *declaredColumn
}

func newRenameColumn(line declarationLine, values []string) declaration {
	return &renameColumn{
		declarationLine: line,
		table:           relationName(values[0], values[1]),
		old:             unescapeIdentifier(values[2]),
		new:             unescapeIdentifier(values[3]),
	}
}

func (r *renameColumn) declare(transition *declaredTransition) error {
	column, err := transition.column(r.declarationLine, r.table, r.old)
	if err != nil {
		return err
	}
	if taken := column.relation.columnNamed(r.new); taken != nil {
		if !taken.isDeleted {
			return r.stale("the table already has a column %s", schema.EscapeIdentifier(r.new))
		}
		if err := transition.setAside(taken); err != nil {
			return err
		}
	}
	r.column = column
	transition.rename(column, r.new)
	return nil
}

func (r *renameColumn) verify(needs *transitionNeeds) error {
	column := r.column
	if column.isDeleted || column.relation.isDeleted {
		return nil
	}
	target, ok := needs.targetTables[column.relation.current.GetName()]
	if !ok {
		return r.stale("the target has no table %s", column.relation.current.GetFQEscapedName())
	}
	if _, ok := buildSchemaObjByNameMap(target.Columns)[column.current]; !ok {
		return r.stale("the target has no column %s", schema.FQEscapedColumnName(target.SchemaQualifiedName, column.current))
	}
	if column.relation.columnNamed(column.original) != nil {
		return nil // Another declaration gives the old name to another column.
	}
	if _, ok := buildSchemaObjByNameMap(target.Columns)[column.original]; ok {
		return r.stale("the target still has the column %s", schema.FQEscapedColumnName(target.SchemaQualifiedName, column.original))
	}
	return nil
}

type renameTable struct {
	declarationLine
	old, new schema.SchemaQualifiedName
	table    *declaredRelation
}

func newRenameTable(line declarationLine, values []string) declaration {
	return &renameTable{
		declarationLine: line,
		old:             relationName(values[0], values[1]),
		new:             relationName(values[0], values[2]),
	}
}

func (r *renameTable) declare(transition *declaredTransition) error {
	table, err := transition.table(r.declarationLine, r.old)
	if err != nil {
		return err
	}
	if taken := transition.relationNamed(r.new); taken != nil {
		if !taken.isDeleted {
			return r.stale("the database already has %s", r.new.GetFQEscapedName())
		}
		if err := transition.setAside(taken); err != nil {
			return err
		}
	}
	r.table = table
	transition.rename(table, unescapeIdentifier(r.new.EscapedName))
	return nil
}

func (r *renameTable) verify(needs *transitionNeeds) error {
	if r.table.isDeleted {
		return nil
	}
	if _, ok := needs.targetTables[r.table.current.GetName()]; !ok {
		return r.stale("the target has no table %s", r.table.current.GetFQEscapedName())
	}
	if needs.transition.relationNamed(r.table.original) != nil {
		return nil // Another declaration gives the old name to another table.
	}
	if _, ok := needs.targetTables[r.table.original.GetName()]; ok {
		return r.stale("the target still has the table %s", r.table.original.GetFQEscapedName())
	}
	return nil
}

// deleteRelationData is about all the rows of a table, or about the next value of a sequence.
type deleteRelationData struct {
	declarationLine
	name     schema.SchemaQualifiedName
	relation *declaredRelation
}

func newDeleteRelationData(line declarationLine, values []string) declaration {
	return &deleteRelationData{declarationLine: line, name: relationName(values[0], values[1])}
}

func (d *deleteRelationData) declare(transition *declaredTransition) error {
	relation, err := transition.relation(d.declarationLine, d.name)
	if err != nil {
		return err
	}
	d.relation = relation
	// A relation that becomes unlogged stays, and its rows are lost only after a crash.
	relation.isDeleted = !transition.staysUnlogged(d.name)
	return nil
}

func (d *deleteRelationData) verify(needs *transitionNeeds) error {
	if !needs.takeLoss(lostObject{relation: d.relation.current.GetName()}, lossOfDroppedObject, lossAfterCrash) {
		return d.stale("the plan neither drops %s nor makes it unlogged", d.name.GetFQEscapedName())
	}
	return nil
}

type deleteColumnData struct {
	declarationLine
	table, movedToTable schema.SchemaQualifiedName
	name                string
	// movedTo is the column that holds the values now. Empty for values that are discarded.
	movedTo string
	column  *declaredColumn
}

func newDeleteColumnData(line declarationLine, values []string) declaration {
	return &deleteColumnData{
		declarationLine: line,
		table:           relationName(values[0], values[1]),
		name:            unescapeIdentifier(values[2]),
	}
}

func newMoveColumnData(line declarationLine, values []string) declaration {
	return &deleteColumnData{
		declarationLine: line,
		table:           relationName(values[0], values[1]),
		name:            unescapeIdentifier(values[2]),
		movedToTable:    relationName(values[3], values[4]),
		movedTo:         unescapeIdentifier(values[5]),
	}
}

func (d *deleteColumnData) declare(transition *declaredTransition) error {
	column, err := transition.column(d.declarationLine, d.table, d.name)
	if err != nil {
		return err
	}
	if d.movedTo != "" {
		if d.movedToTable != d.table {
			return fmt.Errorf("%s names a column of another table, and nothing says which row of %s holds the value of which row of %s",
				d, d.movedToTable.GetFQEscapedName(), d.table.GetFQEscapedName())
		}
		movedTo, err := transition.column(d.declarationLine, d.movedToTable, d.movedTo)
		if err != nil {
			return err
		}
		if movedTo == column {
			return fmt.Errorf("%s moves a column to itself", d)
		}
		column.movedTo = movedTo
	}
	d.column = column
	column.isDeleted = true
	return nil
}

func (d *deleteColumnData) verify(needs *transitionNeeds) error {
	if d.column.relation.isDeleted {
		return nil
	}
	if !needs.takeLoss(d.column.lostObject(), lossOfDroppedObject) {
		return d.stale("the plan does not drop %s", schema.FQEscapedColumnName(d.table, d.name))
	}
	return nil
}

type retypeColumn struct {
	declarationLine
	table            schema.SchemaQualifiedName
	name, expression string
	column           *declaredColumn
}

func newRetypeColumn(line declarationLine, values []string) declaration {
	return &retypeColumn{
		declarationLine: line,
		table:           relationName(values[0], values[1]),
		name:            unescapeIdentifier(values[2]),
		expression:      values[3],
	}
}

func (r *retypeColumn) declare(transition *declaredTransition) error {
	column, err := transition.column(r.declarationLine, r.table, r.name)
	if err != nil {
		return err
	}
	if column.typeExpression != "" {
		return fmt.Errorf("%s is the second one for its column: one plan changes a type once, so write both as one expression", r)
	}
	r.column = column
	transition.retype(column, r)
	return nil
}

func (r *retypeColumn) verify(needs *transitionNeeds) error {
	if r.column.isDeleted || r.column.relation.isDeleted {
		return nil
	}
	if !needs.takeLoss(r.column.lostObject(), lossOfOldType) {
		return r.stale("the plan does not change the type of %s in a way that can change its values",
			schema.FQEscapedColumnName(r.table, r.name))
	}
	return nil
}
