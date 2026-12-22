package diff

import (
	"fmt"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// namedSchemaSQLGenerator generates SQL statements for named schemas. It's much easier to make this a SQLGenerator
// rather than SQLVertexGenerator and setup the dependency for each schema entity that may depend on the named schema.
type namedSchemaSQLGenerator struct {
	startingPrivileges startingPrivileges
}

func (n *namedSchemaSQLGenerator) Add(s schema.NamedSchema) ([]Statement, error) {
	stmts := []Statement{{
		DDL:         buildCreateSchemaDDL(s),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}}
	stmts = append(stmts, commentDDLForAdd(commentTargetSchema(s.Name), s.Description)...)

	var privileges []schema.Privilege
	for _, p := range filterSchemaOwnerPrivileges(s.Privileges, s.Owner) {
		privileges = append(privileges, schema.Privilege(p))
	}
	name := schema.SchemaQualifiedName{EscapedName: schema.EscapeIdentifier(s.Name)}
	privilegeStmts, err := n.startingPrivileges.statementsToReach(privileges,
		newPrivilegeSQLVertexGeneratorForObject("schema_privilege", name, "SCHEMA "+name.EscapedName),
		createdObject{objectType: "SCHEMAS", owner: s.Owner})
	if err != nil {
		return nil, fmt.Errorf("generating schema privilege statements: %w", err)
	}
	return append(stmts, privilegeStmts...), nil
}

func buildCreateSchemaDDL(s schema.NamedSchema) string {
	ddl := fmt.Sprintf("CREATE SCHEMA %s", schema.EscapeIdentifier(s.Name))
	if s.Owner != "" {
		ddl += fmt.Sprintf(" AUTHORIZATION %s", schema.EscapeIdentifier(s.Owner))
	}
	return ddl
}

func (n *namedSchemaSQLGenerator) Delete(s schema.NamedSchema) ([]Statement, error) {
	return []Statement{{
		DDL:         fmt.Sprintf("DROP SCHEMA %s", schema.EscapeIdentifier(s.Name)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}}, nil
}

func (n *namedSchemaSQLGenerator) Alter(diff namedSchemaDiff) ([]Statement, error) {
	privilegeGenerator := &schemaPrivilegeSQLGenerator{schemaName: diff.new.Name}
	privilegeStatements, err := diff.privilegesDiff.resolveToSQLGroupedByEffect(privilegeGenerator)
	if err != nil {
		return nil, fmt.Errorf("resolving schema privilege sql: %w", err)
	}

	stmts := commentDDLForAlter(commentTargetSchema(diff.new.Name), diff.old.Description, diff.new.Description)
	stmts = append(stmts, privilegeStatements.Deletes...)
	stmts = append(stmts, privilegeStatements.Alters...)
	if diff.old.Owner != diff.new.Owner && diff.new.Owner != "" {
		stmts = append(stmts, buildAlterSchemaOwnerStatement(diff.new.Name, diff.new.Owner))
	}
	stmts = append(stmts, privilegeStatements.Adds...)
	return stmts, nil
}

func buildAlterSchemaOwnerStatement(schemaName, owner string) Statement {
	return Statement{
		DDL:         fmt.Sprintf("ALTER SCHEMA %s OWNER TO %s", schema.EscapeIdentifier(schemaName), schema.EscapeIdentifier(owner)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards: []MigrationHazard{{
			Type:    MigrationHazardTypeAuthzUpdate,
			Message: "Changing schema ownership changes implicit privileges for the old and new owners.",
		}},
	}
}
