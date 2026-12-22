package diff

import (
	"fmt"
	"slices"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// defaultPrivilegeSQLGenerator generates `ALTER DEFAULT PRIVILEGES ... GRANT/REVOKE` statements. It is
// a plain sqlGenerator: the statements reference roles and schemas rather than the objects inside
// them, so there is nothing to order them against inside the SQL graph.
type defaultPrivilegeSQLGenerator struct{}

// splitDefaultPrivilegeDiffs parts the rules that apply to new schemas, which change before any schema
// is created, from the others, which can name a schema and so change after.
func splitDefaultPrivilegeDiffs(diffs listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff]) (forSchemas, others listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff]) {
	partOf := func(p schema.DefaultPrivilege) *listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff] {
		if p.ObjectType == "SCHEMAS" {
			return &forSchemas
		}
		return &others
	}
	for _, p := range diffs.deletes {
		part := partOf(p)
		part.deletes = append(part.deletes, p)
	}
	for _, p := range diffs.adds {
		part := partOf(p)
		part.adds = append(part.adds, p)
	}
	return forSchemas, others
}

// defaultPrivilegeStatements puts what goes away first, so that a privilege whose grant option changed
// (a revoke plus a grant) ends up granted.
func defaultPrivilegeStatements(diffs listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff]) ([]Statement, error) {
	statements, err := diffs.resolveToSQLGroupedByEffect(&defaultPrivilegeSQLGenerator{})
	if err != nil {
		return nil, err
	}
	return slices.Concat(statements.Deletes, statements.Alters, statements.Adds), nil
}

// extensionsBeforeDefaultPrivileges returns the new extensions to create before the default privileges
// change, so that their objects start without them as in the target. It fails when the database has
// such default privileges already.
func extensionsBeforeDefaultPrivileges(diff schemaDiff) ([]schema.Extension, error) {
	var extensions []schema.Extension
	for _, extension := range diff.extensionDiffs.adds {
		if !extension.PrecedesDefaultPrivileges {
			continue
		}
		for _, rule := range slices.Concat(diff.old.DefaultPrivileges, diff.old.DefaultPrivilegesOutsideFilter) {
			if rule.TargetRole == diff.old.ApplyingRole && rule.ObjectType != "SCHEMAS" &&
				(rule.SchemaName == "" || rule.SchemaName == extension.SchemaName) {
				return nil, fmt.Errorf("creating extension %s: the target creates it before the default privileges "+
					"that apply to its objects, and the current schema has default privileges already. "+
					"Declare them before the extension: %w", extension.EscapedName, ErrNotImplemented)
			}
		}
		extensions = append(extensions, extension)
	}
	return extensions, nil
}

func (d *defaultPrivilegeSQLGenerator) Add(p schema.DefaultPrivilege) ([]Statement, error) {
	if p.Effect == schema.DefaultPrivilegeTakenAway {
		return revokeDefaultPrivilege(p), nil
	}
	return grantDefaultPrivilege(p), nil
}

func (d *defaultPrivilegeSQLGenerator) Delete(p schema.DefaultPrivilege) ([]Statement, error) {
	if p.Effect == schema.DefaultPrivilegeTakenAway {
		return grantDefaultPrivilege(p), nil
	}
	return revokeDefaultPrivilege(p), nil
}

func grantDefaultPrivilege(p schema.DefaultPrivilege) []Statement {
	ddl := fmt.Sprintf("%s GRANT %s ON %s TO %s",
		alterDefaultPrivilegesPrefix(p), p.Privilege, p.ObjectType, escapedGrantee(p.Grantee))
	if p.Effect == schema.DefaultPrivilegeGrantedWithGrantOption {
		ddl += " WITH GRANT OPTION"
	}

	return []Statement{{
		DDL:            ddl,
		Timeout:        statementTimeoutDefault,
		LockTimeout:    lockTimeoutDefault,
		Hazards:        []MigrationHazard{migrationHazardPrivilegeGranted},
		SkipValidation: true,
	}}
}

func revokeDefaultPrivilege(p schema.DefaultPrivilege) []Statement {
	return []Statement{{
		DDL: fmt.Sprintf("%s REVOKE %s ON %s FROM %s",
			alterDefaultPrivilegesPrefix(p), p.Privilege, p.ObjectType, escapedGrantee(p.Grantee)),
		Timeout:        statementTimeoutDefault,
		LockTimeout:    lockTimeoutDefault,
		Hazards:        []MigrationHazard{migrationHazardPrivilegeRevoked},
		SkipValidation: true,
	}}
}

func (d *defaultPrivilegeSQLGenerator) Alter(_ defaultPrivilegeDiff) ([]Statement, error) {
	// Default privileges don't support ALTER — if the grant option changes, the privilege is
	// re-created (handled via requiresRecreation in buildSchemaDiff).
	return nil, nil
}

func alterDefaultPrivilegesPrefix(p schema.DefaultPrivilege) string {
	prefix := fmt.Sprintf("ALTER DEFAULT PRIVILEGES FOR ROLE %s", schema.EscapeIdentifier(p.TargetRole))
	if p.SchemaName != "" {
		prefix += fmt.Sprintf(" IN SCHEMA %s", schema.EscapeIdentifier(p.SchemaName))
	}
	return prefix
}

func escapedGrantee(grantee string) string {
	if grantee == "" {
		return "PUBLIC"
	}
	return schema.EscapeIdentifier(grantee)
}
