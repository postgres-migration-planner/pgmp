package diff

import (
	"fmt"
	"maps"
	"slices"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

var (
	migrationHazardPrivilegeGranted = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Granting privileges could allow unauthorized access to data.",
	}
	migrationHazardPrivilegeRevoked = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Revoking privileges could cause queries to fail if not correctly configured.",
	}
)

// privilegeGranteeSQL returns the SQL representation of a privilege grantee. An empty grantee means PUBLIC.
func privilegeGranteeSQL(grantee string) string {
	if grantee == "" {
		return "PUBLIC"
	}
	return schema.EscapeIdentifier(grantee)
}

type privilegeSQLVertexGenerator struct {
	objType   string
	objName   schema.SchemaQualifiedName
	sqlTarget string
}

// tablePrivilegeObjType is the vertex id prefix of a privilege on a relation.
const tablePrivilegeObjType = "privilege"

func newPrivilegeSQLVertexGenerator(tableName schema.SchemaQualifiedName) sqlVertexGenerator[schema.TablePrivilege, privilegeDiff] {
	return newPrivilegeSQLVertexGeneratorForObject(tablePrivilegeObjType, tableName, tableName.GetFQEscapedName())
}

func newPrivilegeSQLVertexGeneratorForObject(
	objType string,
	objName schema.SchemaQualifiedName,
	sqlTarget string,
) sqlVertexGenerator[schema.Privilege, privilegeDiff] {
	return legacyToNewSqlVertexGenerator[schema.Privilege, privilegeDiff](&privilegeSQLVertexGenerator{
		objType:   objType,
		objName:   objName,
		sqlTarget: sqlTarget,
	})
}

func newFunctionPrivilegeSQLVertexGenerator(functionName schema.SchemaQualifiedName) sqlVertexGenerator[schema.Privilege, privilegeDiff] {
	return newPrivilegeSQLVertexGeneratorForObject(
		"function_privilege",
		functionName,
		fmt.Sprintf("FUNCTION %s", functionName.GetFQEscapedName()),
	)
}

func newProcedurePrivilegeSQLVertexGenerator(procedureName schema.SchemaQualifiedName) sqlVertexGenerator[schema.Privilege, privilegeDiff] {
	return newPrivilegeSQLVertexGeneratorForObject(
		"procedure_privilege",
		procedureName,
		fmt.Sprintf("PROCEDURE %s", procedureName.GetFQEscapedName()),
	)
}

// typePrivilegeObjType is the vertex id prefix of a privilege on a type or domain.
const typePrivilegeObjType = "type_privilege"

func newTypePrivilegeSQLVertexGenerator(name schema.SchemaQualifiedName, objKind string) sqlVertexGenerator[schema.Privilege, privilegeDiff] {
	return newPrivilegeSQLVertexGeneratorForObject(
		typePrivilegeObjType,
		name,
		fmt.Sprintf("%s %s", objKind, name.GetFQEscapedName()),
	)
}

// generateTypePrivilegeStatements resolves the privilege diff of one type or domain through the
// shared privilege generator.
func generateTypePrivilegeStatements(
	name schema.SchemaQualifiedName,
	objKind string,
	diffs listDiff[schema.Privilege, privilegeDiff],
) ([]Statement, error) {
	generator := newTypePrivilegeSQLVertexGenerator(name, objKind)
	partialGraph, err := generatePartialGraph(generator, diffs)
	if err != nil {
		return nil, fmt.Errorf("resolving type privilege sql: %w", err)
	}
	statements, err := graphStatements(partialGraph)
	if err != nil {
		return nil, fmt.Errorf("ordering type privilege sql: %w", err)
	}
	return statements, nil
}

// classDefaultPrivileges are the privileges PostgreSQL gives PUBLIC on a new object of a class. On the
// other classes it gives none. What it gives the owner is not listed: it is never planned.
var classDefaultPrivileges = map[string][]schema.Privilege{
	"FUNCTIONS": {{Privilege: "EXECUTE"}},
	"TYPES":     {{Privilege: "USAGE"}},
}

// startingPrivileges knows the privileges a new object holds right after CREATE. The plan changes the
// default privileges before it creates any object, so the object starts from the target's.
type startingPrivileges struct {
	rules []schema.DefaultPrivilege
	// applyingRole is the role the plan runs as, and so the one that creates the objects. The rule of
	// another role does not apply to them.
	applyingRole string
}

func newStartingPrivileges(old, new schema.Schema) startingPrivileges {
	return startingPrivileges{
		// The rules outside the filter are not planned, so the ones of the database stay.
		rules:        slices.Concat(new.DefaultPrivileges, old.DefaultPrivilegesOutsideFilter),
		applyingRole: old.ApplyingRole,
	}
}

// createdObject is what decides which default privileges a new object gets.
type createdObject struct {
	// objectType is the class, as ALTER DEFAULT PRIVILEGES names it.
	objectType string
	// schemaName is empty for a schema.
	schemaName string
	// owner is the role the plan hands the object to.
	owner string
}

// at returns the privileges the object starts with. PostgreSQL takes the class default, replaced by
// the database-wide rule of the role, and adds the rule of the schema. The privileges of the owner are
// left out, because the owner is given all of them in the end. missingFromOwner are the ones a rule
// takes from the role that creates the object, and that its new owner therefore lacks.
func (s startingPrivileges) at(object createdObject) (held, missingFromOwner []schema.Privilege) {
	owner := object.owner
	if owner == "" {
		owner = s.applyingRole
	}
	creator := s.applyingRole
	if object.objectType == "SCHEMAS" {
		// CREATE SCHEMA ... AUTHORIZATION uses the rule of the role it names.
		creator = owner
	}

	heldByName := make(map[string]schema.Privilege)
	for _, p := range classDefaultPrivileges[object.objectType] {
		heldByName[p.GetName()] = p
	}
	var grants []schema.Privilege
	for _, rule := range s.rules {
		if rule.TargetRole != creator || rule.ObjectType != object.objectType ||
			(rule.SchemaName != "" && rule.SchemaName != object.schemaName) {
			continue
		}
		p := schema.Privilege{
			Grantee:     rule.Grantee,
			Privilege:   rule.Privilege,
			IsGrantable: rule.Effect == schema.DefaultPrivilegeGrantedWithGrantOption,
		}
		switch {
		case rule.Effect != schema.DefaultPrivilegeTakenAway:
			grants = append(grants, p)
		case rule.Grantee == creator:
			missingFromOwner = append(missingFromOwner, schema.Privilege{Grantee: owner, Privilege: rule.Privilege})
		default:
			delete(heldByName, p.GetName())
		}
	}
	for _, p := range grants {
		if p.Grantee == owner || p.Grantee == creator {
			continue
		}
		// Two rules can grant one privilege; it carries the grant option if either does.
		p.IsGrantable = p.IsGrantable || heldByName[p.GetName()].IsGrantable
		heldByName[p.GetName()] = p
	}
	for _, name := range slices.Sorted(maps.Keys(heldByName)) {
		held = append(held, heldByName[name])
	}
	return held, missingFromOwner
}

// statementsToReach brings a newly created object from the privileges it starts with to the target's: a
// privilege the target does not hold is revoked after the create, and one the object does not start
// with is granted. Hazards are stripped because the object did not exist before, so a revoke cannot
// break a caller already using it.
func (s startingPrivileges) statementsToReach(
	targetPrivileges []schema.Privilege,
	generator sqlVertexGenerator[schema.Privilege, privilegeDiff],
	object createdObject,
) ([]Statement, error) {
	held, missingFromOwner := s.at(object)
	privilegesDiff, err := diffLists(held, targetPrivileges,
		func(old, new schema.Privilege, _, _ int) (privilegeDiff, bool, error) {
			// There is no ALTER for a grant option change: revoke the grant and grant it again.
			return privilegeDiff{oldAndNew[schema.Privilege]{old: old, new: new}},
				old.IsGrantable != new.IsGrantable, nil
		})
	if err != nil {
		return nil, fmt.Errorf("diffing the starting privileges: %w", err)
	}

	var stmts []Statement
	for _, p := range privilegesDiff.deletes {
		deletePartialGraph, err := generator.Delete(p)
		if err != nil {
			return nil, fmt.Errorf("generating revoke statement for privilege %s: %w", p.GetName(), err)
		}
		stmts = append(stmts, stripMigrationHazards(deletePartialGraph.statements()...)...)
	}
	// A target whose owner lacks a privilege is refused (refuseUnmodelledChanges), so here the owner has
	// them all.
	for _, p := range slices.Concat(missingFromOwner, privilegesDiff.adds) {
		addPartialGraph, err := generator.Add(p)
		if err != nil {
			return nil, fmt.Errorf("generating grant statement for privilege %s: %w", p.GetName(), err)
		}
		stmts = append(stmts, stripMigrationHazards(addPartialGraph.statements()...)...)
	}
	return stmts, nil
}

func (psg *privilegeSQLVertexGenerator) Add(p schema.Privilege) ([]Statement, error) {
	ddl := fmt.Sprintf("GRANT %s ON %s TO %s", p.Privilege, psg.sqlTarget, privilegeGranteeSQL(p.Grantee))
	if p.IsGrantable {
		ddl += " WITH GRANT OPTION"
	}

	return []Statement{{
		DDL:            ddl,
		Timeout:        statementTimeoutDefault,
		LockTimeout:    lockTimeoutDefault,
		Hazards:        []MigrationHazard{migrationHazardPrivilegeGranted},
		SkipValidation: true,
	}}, nil
}

func (psg *privilegeSQLVertexGenerator) Delete(p schema.Privilege) ([]Statement, error) {
	ddl := fmt.Sprintf("REVOKE %s ON %s FROM %s", p.Privilege, psg.sqlTarget, privilegeGranteeSQL(p.Grantee))

	return []Statement{{
		DDL:            ddl,
		Timeout:        statementTimeoutDefault,
		LockTimeout:    lockTimeoutDefault,
		Hazards:        []MigrationHazard{migrationHazardPrivilegeRevoked},
		SkipValidation: true,
	}}, nil
}

func (psg *privilegeSQLVertexGenerator) Alter(diff privilegeDiff) ([]Statement, error) {
	// Privileges don't support ALTER - if IsGrantable changes, we need to recreate
	// (handled via requiresRecreation in buildTableDiff)
	// This should not normally be called since only IsGrantable can change and that
	// triggers recreation.
	return nil, nil
}

func (psg *privilegeSQLVertexGenerator) GetSQLVertexId(p schema.Privilege, diffType diffType) sqlVertexId {
	return privilegeSQLVertexId(psg.objType, psg.objName, p, diffType)
}

// privilegeSQLVertexId names the vertex that carries the statements for one
// privilege. A generator that has to order its own statements against a
// privilege on another object builds the same id through this.
func privilegeSQLVertexId(objType string, objName schema.SchemaQualifiedName, p schema.Privilege, d diffType) sqlVertexId {
	return buildSchemaObjVertexId(objType, fmt.Sprintf("%s.%s", objName.GetFQEscapedName(), p.GetName()), d)
}

// tablePrivilegeRevokeVertexId names the vertex that carries the REVOKE of one
// privilege on a table. A table-level REVOKE removes that privilege from every
// column that holds it, so a column grant of the same privilege has to run after
// this vertex.
func tablePrivilegeRevokeVertexId(table schema.SchemaQualifiedName, p schema.Privilege) sqlVertexId {
	return privilegeSQLVertexId(tablePrivilegeObjType, table, p, diffTypeDelete)
}

func (psg *privilegeSQLVertexGenerator) GetAddAlterDependencies(newPriv, _ schema.Privilege) ([]dependency, error) {
	// Ensure delete runs before add/alter (for recreate scenarios)
	return []dependency{
		mustRun(psg.GetSQLVertexId(newPriv, diffTypeDelete)).before(psg.GetSQLVertexId(newPriv, diffTypeAddAlter)),
	}, nil
}

func (psg *privilegeSQLVertexGenerator) GetDeleteDependencies(_ schema.Privilege) ([]dependency, error) {
	return nil, nil
}
