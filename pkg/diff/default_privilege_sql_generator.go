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

// splitDefaultPrivilegeDiffs parts the database-wide rules from those of a schema: they apply to new
// schemas too, so they change before any schema is created, and those of a schema after.
func splitDefaultPrivilegeDiffs(diffs listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff]) (databaseWide, ofSchemas listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff]) {
	partOf := func(p schema.DefaultPrivilege) *listDiff[schema.DefaultPrivilege, defaultPrivilegeDiff] {
		if p.SchemaName == "" {
			return &databaseWide
		}
		return &ofSchemas
	}
	for _, p := range diffs.deletes {
		part := partOf(p)
		part.deletes = append(part.deletes, p)
	}
	for _, p := range diffs.adds {
		part := partOf(p)
		part.adds = append(part.adds, p)
	}
	return databaseWide, ofSchemas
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
