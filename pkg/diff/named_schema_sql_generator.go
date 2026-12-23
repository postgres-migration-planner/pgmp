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
	stmts := []Statement{keepsStoredData(Statement{
		DDL:         buildCreateSchemaDDL(s),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}
	stmts = append(stmts, commentDDLForAdd(commentTargetSchema(s.Name), s.Description)...)

	privilegeStmts, err := n.startingPrivileges.statementsToReach(schemaPrivilegesOfOthers(s),
		legacyToNewSqlVertexGenerator[schema.Privilege, privilegeDiff](newSchemaPrivilegeSQLGenerator(s.Name)),
		createdObject{objectType: "SCHEMAS", owner: s.Owner})
	if err != nil {
		return nil, fmt.Errorf("generating schema privilege statements: %w", err)
	}
	return append(stmts, privilegeStmts...), nil
}

func newSchemaPrivilegeSQLGenerator(schemaName string) *privilegeSQLVertexGenerator {
	name := schema.SchemaQualifiedName{EscapedName: schema.EscapeIdentifier(schemaName)}
	return &privilegeSQLVertexGenerator{objType: "schema_privilege", objName: name, sqlTarget: "SCHEMA " + name.EscapedName}
}

func buildCreateSchemaDDL(s schema.NamedSchema) string {
	ddl := fmt.Sprintf("CREATE SCHEMA %s", schema.EscapeIdentifier(s.Name))
	if s.Owner != "" {
		ddl += fmt.Sprintf(" AUTHORIZATION %s", schema.EscapeIdentifier(s.Owner))
	}
	return ddl
}

func (n *namedSchemaSQLGenerator) Delete(s schema.NamedSchema) ([]Statement, error) {
	return []Statement{keepsStoredData(Statement{
		DDL:         fmt.Sprintf("DROP SCHEMA %s", schema.EscapeIdentifier(s.Name)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}, nil
}

func (n *namedSchemaSQLGenerator) Alter(diff namedSchemaDiff) ([]Statement, error) {
	privilegeStatements, err := diff.privilegesDiff.resolveToSQLGroupedByEffect(newSchemaPrivilegeSQLGenerator(diff.new.Name))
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
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("ALTER SCHEMA %s OWNER TO %s", schema.EscapeIdentifier(schemaName), schema.EscapeIdentifier(owner)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards: []MigrationHazard{{
			Type:    MigrationHazardTypeAuthzUpdate,
			Message: "Changing schema ownership changes implicit privileges for the old and new owners.",
		}},
	})
}
