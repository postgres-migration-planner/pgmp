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

func (d *defaultPrivilegeSQLGenerator) Add(p schema.DefaultPrivilege) ([]Statement, error) {
	if err := refuseTakingFromOwnRole(p); err != nil {
		return nil, err
	}
	if p.Effect == schema.DefaultPrivilegeTakenAway {
		return revokeDefaultPrivilege(p), nil
	}
	return grantDefaultPrivilege(p), nil
}

func (d *defaultPrivilegeSQLGenerator) Delete(p schema.DefaultPrivilege) ([]Statement, error) {
	if err := refuseTakingFromOwnRole(p); err != nil {
		return nil, err
	}
	if p.Effect == schema.DefaultPrivilegeTakenAway {
		return grantDefaultPrivilege(p), nil
	}
	return revokeDefaultPrivilege(p), nil
}

// refuseTakingFromOwnRole fails for a rule that takes a privilege from the role whose objects it applies
// to. The privileges of an object's owner are not planned, so neither is what takes them away.
func refuseTakingFromOwnRole(p schema.DefaultPrivilege) error {
	if p.Effect != schema.DefaultPrivilegeTakenAway || p.Grantee != p.TargetRole {
		return nil
	}
	return fmt.Errorf("the default privileges of role %s on %s take %s from the role itself, which no statement is planned for. "+
		"Take them off both sides, or revoke the privilege from the owner of each object by hand: %w",
		schema.EscapeIdentifier(p.TargetRole), p.ObjectType, p.Privilege, ErrNotImplemented)
}

func grantDefaultPrivilege(p schema.DefaultPrivilege) []Statement {
	ddl := fmt.Sprintf("%s GRANT %s ON %s TO %s",
		alterDefaultPrivilegesPrefix(p), p.Privilege, p.ObjectType, escapedGrantee(p.Grantee))
	if p.Effect == schema.DefaultPrivilegeGrantedWithGrantOption {
		ddl += " WITH GRANT OPTION"
	}

	return []Statement{keepsStoredData(Statement{
		DDL:            ddl,
		Timeout:        statementTimeoutDefault,
		LockTimeout:    lockTimeoutDefault,
		Hazards:        []MigrationHazard{migrationHazardPrivilegeGranted},
		SkipValidation: true,
	})}
}

func revokeDefaultPrivilege(p schema.DefaultPrivilege) []Statement {
	return []Statement{keepsStoredData(Statement{
		DDL: fmt.Sprintf("%s REVOKE %s ON %s FROM %s",
			alterDefaultPrivilegesPrefix(p), p.Privilege, p.ObjectType, escapedGrantee(p.Grantee)),
		Timeout:        statementTimeoutDefault,
		LockTimeout:    lockTimeoutDefault,
		Hazards:        []MigrationHazard{migrationHazardPrivilegeRevoked},
		SkipValidation: true,
	})}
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
