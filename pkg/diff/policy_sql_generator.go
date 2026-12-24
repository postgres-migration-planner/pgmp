package diff

import (
	"errors"
	"fmt"
	"strings"

	"github.com/google/go-cmp/cmp"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

var (
	migrationHazardRLSEnabled = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Enabling RLS on a table could cause queries to fail if not correctly configured.",
	}
	migrationHazardRLSDisabled = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Disabling RLS on a table could allow unauthorized access to data.",
	}
	migrationHazardRLSForced = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Forcing RLS on a table could cause queries to fail if not correctly configured.",
	}
	migrationHazardRLSUnforced = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Disabling forcing RLS on a table could allow unauthorized access to data.",
	}

	migrationHazardPermissivePolicyAdded = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Adding a permissive policy could allow unauthorized access to data.",
	}
	migrationHazardPermissivePolicyRemoved = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Removing a permissive policy could cause queries to fail if not correctly configured.",
	}

	migrationHazardRestrictivePolicyAdded = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Adding a restrictive policy could cause queries to fail if not correctly configured.",
	}
	migrationHazardRestrictivePolicyRemoved = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Removing a restrictive policy could allow unauthorized access to data.",
	}

	migrationHazardPolicyAltered = MigrationHazard{
		Type:    MigrationHazardTypeAuthzUpdate,
		Message: "Altering a policy could cause queries to fail if not correctly configured or allow unauthorized access to data.",
	}
)

// When building/altering RLS policies, we must maintain the following order:
// 1. Create/alter table such that all necessary columns exist
// 2. Create/alter policies
// 3. Enable RLS -- This MUST be done last
//
// If not done in this order, we may create an outtage for a user's queries where RLS rejects their queries because
// the policy allowing them hasn't been created yet. The same is true for disabling RLS, but in the reverse order. RLS
// must be disabled before policies are dropped.
//
// Another quirk of policies: Policies on partitions must be dropped before the base table is altered, otherwise
// the SQL could fail because, e.g., the policy references a column that no longer exists.

func enableRLSForTable(t schema.Table) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s ENABLE ROW LEVEL SECURITY", alterTablePrefix(t.SchemaQualifiedName)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardRLSEnabled},
	})
}

func disableRLSForTable(t schema.Table) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s DISABLE ROW LEVEL SECURITY", alterTablePrefix(t.SchemaQualifiedName)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardRLSDisabled},
	})
}

func forceRLSForTable(t schema.Table) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s FORCE ROW LEVEL SECURITY", alterTablePrefix(t.SchemaQualifiedName)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardRLSForced},
	})

}

func unforceRLSForTable(t schema.Table) Statement {
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("%s NO FORCE ROW LEVEL SECURITY", alterTablePrefix(t.SchemaQualifiedName)),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardRLSUnforced},
	})
}

// escapeRoleNames escapes role names for use in SQL policy statements.
// PUBLIC is a SQL keyword (not an identifier) and must not be quoted.
func escapeRoleNames(roles []string) []string {
	escaped := make([]string, len(roles))
	for i, role := range roles {
		if role == "PUBLIC" {
			escaped[i] = role
		} else {
			escaped[i] = schema.EscapeIdentifier(role)
		}
	}
	return escaped
}

type policyDiff struct {
	oldAndNew[schema.Policy]
}

// buildPolicyDiffs diffs a table's policies. A policy whose change ALTER POLICY cannot express —
// its command, or whether it is permissive — is re-created, and so is one that reads a recreated column.
func buildPolicyDiffs(table schema.SchemaQualifiedName, old, new []schema.Policy, recreated []schema.Column) (listDiff[schema.Policy, policyDiff], error) {
	sql := policySQL{table: table}
	return diffLists(old, new, func(old, new schema.Policy, _, _ int) (_ policyDiff, requiresRecreate bool, _ error) {
		diff := policyDiff{
			oldAndNew: oldAndNew[schema.Policy]{
				old: old, new: new,
			},
		}
		if readsAnyColumn(old.Columns, recreated) {
			return diff, true, nil
		}

		if _, err := sql.alter(diff); err != nil {
			if errors.Is(err, ErrNotImplemented) {
				// If we can't generate the alter SQL, we'll have to recreate the policy.
				return diff, true, nil
			}
			return policyDiff{}, false, fmt.Errorf("generating alter SQL: %w", err)
		}

		return diff, false, nil
	})
}

// policySQL renders the statements that create, drop and alter the policies of one table. Where
// those statements run is decided by the vertices that emit them: tablePoliciesSQLVertexGenerator
// for creates and changes, dropPoliciesPartialGraph for the drops among the table's own statements,
// and the release of a function's dependents (see functionDependentsRebind).
type policySQL struct {
	table schema.SchemaQualifiedName
}

func (s policySQL) create(p schema.Policy) ([]Statement, error) {
	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("CREATE POLICY %s ON %s", p.EscapedName, s.table.GetFQEscapedName()))

	typeModifier := "RESTRICTIVE"
	if p.IsPermissive {
		typeModifier = "PERMISSIVE"
	}
	sb.WriteString(fmt.Sprintf("\n\tAS %s", typeModifier))

	cmdSQL, err := policyCharToSQL(p.Cmd)
	if err != nil {
		return nil, err
	}
	sb.WriteString(fmt.Sprintf("\n\tFOR %s", cmdSQL))

	sb.WriteString(fmt.Sprintf("\n\tTO %s", strings.Join(escapeRoleNames(p.AppliesTo), ", ")))

	if p.UsingExpression != "" {
		sb.WriteString(fmt.Sprintf("\n\tUSING (%s)", p.UsingExpression))
	}
	if p.CheckExpression != "" {
		sb.WriteString(fmt.Sprintf("\n\tWITH CHECK (%s)", p.CheckExpression))
	}

	hazard := migrationHazardRestrictivePolicyAdded
	if p.IsPermissive {
		hazard = migrationHazardPermissivePolicyAdded
	}

	stmts := []Statement{keepsStoredData(Statement{
		DDL:         sb.String(),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{hazard},
	})}
	stmts = append(stmts, commentDDLForAdd(commentTargetPolicy(p.EscapedName, s.table), p.Description)...)
	return stmts, nil
}

func policyCharToSQL(c schema.PolicyCmd) (string, error) {
	switch c {
	case schema.SelectPolicyCmd:
		return "SELECT", nil
	case schema.InsertPolicyCmd:
		return "INSERT", nil
	case schema.UpdatePolicyCmd:
		return "UPDATE", nil
	case schema.DeletePolicyCmd:
		return "DELETE", nil
	case schema.AllPolicyCmd:
		return "ALL", nil
	default:
		return "", fmt.Errorf("unknown policy command: %v", c)
	}
}

func (s policySQL) drop(p schema.Policy) Statement {
	hazard := migrationHazardRestrictivePolicyRemoved
	if p.IsPermissive {
		hazard = migrationHazardPermissivePolicyRemoved
	}
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("DROP POLICY %s ON %s", p.EscapedName, s.table.GetFQEscapedName()),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{hazard},
	})
}

// alter returns the ALTER POLICY and COMMENT ON POLICY statements that change diff.old into
// diff.new, or ErrNotImplemented when ALTER POLICY cannot express the change.
func (s policySQL) alter(diff policyDiff) ([]Statement, error) {
	oldCopy := diff.old
	// Mask Description: a comment-only diff is altered via an explicit COMMENT statement
	// emitted at the end. Without masking it would trip the unsupported-diff check below.
	oldCopy.Description = diff.new.Description

	// alterPolicyParts represents the set of strings to include in the ALTER POLICY ... ON TABLE ... statement
	var alterPolicyParts []string

	if !cmp.Equal(oldCopy.AppliesTo, diff.new.AppliesTo) {
		alterPolicyParts = append(alterPolicyParts, fmt.Sprintf("TO %s", strings.Join(escapeRoleNames(diff.new.AppliesTo), ", ")))
		oldCopy.AppliesTo = diff.new.AppliesTo
	}

	if oldCopy.UsingExpression != diff.new.UsingExpression && diff.new.UsingExpression != "" {
		// Weirdly, you can't actually drop a "USING EXPRESSION" clause from an ALL policy even though you
		// can have an ALL policy with only a check expression.
		alterPolicyParts = append(alterPolicyParts, fmt.Sprintf("USING (%s)", diff.new.UsingExpression))
		oldCopy.UsingExpression = diff.new.UsingExpression
	}

	if oldCopy.CheckExpression != diff.new.CheckExpression && diff.new.CheckExpression != "" {
		// Same quirk as above with ALL policies.
		alterPolicyParts = append(alterPolicyParts, fmt.Sprintf("WITH CHECK (%s)", diff.new.CheckExpression))
		oldCopy.CheckExpression = diff.new.CheckExpression
	}
	oldCopy.Columns = diff.new.Columns

	if d := cmp.Diff(oldCopy, diff.new); d != "" {
		return nil, fmt.Errorf("unsupported diff %s: %w", d, ErrNotImplemented)
	}

	commentStmts := commentDDLForAlter(commentTargetPolicy(diff.new.EscapedName, s.table), diff.old.Description, diff.new.Description)

	if len(alterPolicyParts) == 0 {
		// No structural diff — return the comment-only diff (possibly empty).
		return commentStmts, nil
	}

	sb := strings.Builder{}
	sb.WriteString(fmt.Sprintf("ALTER POLICY %s ON %s\n\t", diff.new.EscapedName, s.table.GetFQEscapedName()))
	sb.WriteString(strings.Join(alterPolicyParts, "\n\t"))

	stmts := []Statement{keepsStoredData(Statement{
		DDL:         sb.String(),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
		Hazards:     []MigrationHazard{migrationHazardPolicyAltered},
	})}
	stmts = append(stmts, commentStmts...)
	return stmts, nil
}

func buildPolicyVertexId(owningTable schema.SchemaQualifiedName, policyEscapedName string, diffType diffType) sqlVertexId {
	return buildSchemaObjVertexId("policy", fmt.Sprintf("%s.%s", owningTable.GetFQEscapedName(), policyEscapedName), diffType)
}

// policyReplacement is one policy of a table the plan keeps that the plan changes, as one value:
// altered in place (policyAlter), or dropped and created again (policyRecreate). Its statements
// come out together, in the table's policy vertex, so the table is never without the policy for
// longer than the change itself.
type policyReplacement interface {
	newPolicy() schema.Policy
	statements(sql policySQL) ([]Statement, error)
}

// policyAlter changes a policy in place: ALTER POLICY and COMMENT ON POLICY.
type policyAlter struct {
	diff policyDiff
}

func (r policyAlter) newPolicy() schema.Policy {
	return r.diff.new
}

func (r policyAlter) statements(sql policySQL) ([]Statement, error) {
	return sql.alter(r.diff)
}

// policyRecreate replaces a policy ALTER POLICY cannot change: its DROP POLICY, then at once its
// CREATE POLICY.
type policyRecreate struct {
	old, new schema.Policy
}

func (r policyRecreate) newPolicy() schema.Policy {
	return r.new
}

func (r policyRecreate) statements(sql policySQL) ([]Statement, error) {
	create, err := sql.create(r.new)
	if err != nil {
		return nil, err
	}
	return append([]Statement{sql.drop(r.old)}, create...), nil
}

// tablePolicyChanges is what the plan does to the policies of a table it keeps.
type tablePolicyChanges struct {
	// dropped are dropped among the table's own statements, before its columns change: the
	// policies the new schema no longer declares, and a re-created policy whose old expression reads
	// a column whose type the plan changes or that it drops and adds again. PostgreSQL refuses both
	// while a policy reads the column, so that policy cannot be replaced whole after the table's statements: its
	// drop precedes them and its create (in created) follows them.
	dropped []schema.Policy
	// created are created in the table's policy vertex: the policies the old schema does not
	// declare, and the re-created policies whose drop is in dropped.
	created []schema.Policy
	// replaced are the changed policies replaced whole in the table's policy vertex.
	replaced []policyReplacement
}

func buildTablePolicyChanges(diff tableDiff) tablePolicyChanges {
	typeChangedColumns := typeChangedColumnNames(diff)
	recreated := recreatedColumns(diff.columnsDiff.alters)
	readsTypeChangedColumn := func(p schema.Policy) bool {
		for _, column := range p.Columns {
			if typeChangedColumns[column] {
				return true
			}
		}
		return readsAnyColumn(p.Columns, recreated)
	}

	deletedByName := buildSchemaObjByNameMap(diff.policiesDiff.deletes)
	addedByName := buildSchemaObjByNameMap(diff.policiesDiff.adds)

	var changes tablePolicyChanges
	for _, policy := range diff.policiesDiff.deletes {
		if _, recreated := addedByName[policy.GetName()]; recreated && !readsTypeChangedColumn(policy) {
			continue
		}
		changes.dropped = append(changes.dropped, policy)
	}
	for _, policy := range diff.policiesDiff.adds {
		old, recreated := deletedByName[policy.GetName()]
		if !recreated || readsTypeChangedColumn(old) {
			changes.created = append(changes.created, policy)
			continue
		}
		changes.replaced = append(changes.replaced, policyRecreate{old: old, new: policy})
	}
	for _, alter := range diff.policiesDiff.alters {
		changes.replaced = append(changes.replaced, policyAlter{diff: alter})
	}
	return changes
}

// dropPoliciesPartialGraph returns the drops of a kept table's policies that run among the
// table's own statements (tablePolicyChanges.dropped). Each runs before the alteration of every
// column its expression reads: PostgreSQL refuses to change the type of a column a policy reads.
func dropPoliciesPartialGraph(table schema.SchemaQualifiedName, dropped []schema.Policy) partialSQLGraph {
	sql := policySQL{table: table}
	var graph partialSQLGraph
	for _, policy := range dropped {
		vertexId := buildPolicyVertexId(table, policy.EscapedName, diffTypeDelete)
		graph.vertices = append(graph.vertices, sqlVertex{
			id:         vertexId,
			priority:   sqlPriorityLater,
			statements: []Statement{sql.drop(policy)},
		})
		for _, column := range policy.Columns {
			graph.dependencies = append(graph.dependencies, mustRun(vertexId).before(buildColumnVertexId(column, diffTypeAddAlter)))
		}
	}
	return graph
}

// tablePoliciesSQLVertexGenerator emits, as one vertex per table, the policy statements that run
// after the table's own statements: the creates, the replacements of changed policies, and then
// enabling and forcing RLS. The vertex runs after the table's statements and after every function
// and relation the policies it writes name; on a table the plan keeps, it runs before the table's
// column drops (see buildTableContractVertexId). Nothing else in a schema depends on a policy.
//
// A policy expression can call a function whose SQL-standard body reads the policy's table. The
// real order is table → function → policy, which is acyclic, but a policy emitted inside the
// table's vertex makes it table → function (the policy calls it) and function → table (its body
// reads the table), which the topological sort rejects as a cycle. Everything ordered after the
// table — its indexes, foreign keys, triggers, the routines that read it — would likewise be held
// behind what the policy names.
//
// A policy's change is one value (policyReplacement), emitted whole here: between the table's
// statements, which add and alter the columns the new expression reads, and the table's column
// drops, which remove the columns only the old expression reads.
type tablePoliciesSQLVertexGenerator struct {
	// droppedRelationsByName are the relations the plan drops (see droppedRelationNames).
	droppedRelationsByName map[string]bool
}

func newTablePoliciesSQLVertexGenerator(droppedRelationsByName map[string]bool) *tablePoliciesSQLVertexGenerator {
	return &tablePoliciesSQLVertexGenerator{droppedRelationsByName: droppedRelationsByName}
}

// AddAll returns the policy vertex of every table the plan creates that has policies. RLS is
// enabled in the table's own vertex, before its policies exist, which is harmless on a table that
// has just been created.
func (g *tablePoliciesSQLVertexGenerator) AddAll(tables []schema.Table) (partialSQLGraph, error) {
	var graph partialSQLGraph
	for _, table := range tables {
		sql := policySQL{table: table.SchemaQualifiedName}
		var stmts []Statement
		for _, policy := range table.Policies {
			createStmts, err := sql.create(policy)
			if err != nil {
				return partialSQLGraph{}, fmt.Errorf("generating add policy statements for policy %s: %w", policy.EscapedName, err)
			}
			// Remove hazards from statements since the table is brand new
			stmts = append(stmts, stripMigrationHazards(createStmts...)...)
		}
		graph = concatPartialGraphs(graph, g.vertex(table, table.Policies, stmts))
	}
	return graph, nil
}

// AlterAll returns, for every table the plan keeps, the vertex that creates its new policies,
// replaces its changed ones and then enables and forces RLS, so that RLS never applies before the
// policies that admit the table's readers exist. It also orders the vertex that drops or changes
// each policy before the drop of every relation the old expression reads and the new one does not.
func (g *tablePoliciesSQLVertexGenerator) AlterAll(diffs []tableDiff) (partialSQLGraph, error) {
	var graph partialSQLGraph
	for _, diff := range diffs {
		tableName := diff.new.SchemaQualifiedName
		sql := policySQL{table: tableName}
		changes := buildTablePolicyChanges(diff)

		var stmts []Statement
		var written []schema.Policy
		for _, policy := range changes.created {
			createStmts, err := sql.create(policy)
			if err != nil {
				return partialSQLGraph{}, fmt.Errorf("generating add policy statements for policy %s: %w", policy.EscapedName, err)
			}
			stmts = append(stmts, createStmts...)
			written = append(written, policy)
		}
		replacedByName := make(map[string]bool)
		for _, replacement := range changes.replaced {
			replaceStmts, err := replacement.statements(sql)
			if err != nil {
				return partialSQLGraph{}, fmt.Errorf("generating statements for policy %s: %w", replacement.newPolicy().EscapedName, err)
			}
			if len(replaceStmts) == 0 {
				continue
			}
			stmts = append(stmts, replaceStmts...)
			written = append(written, replacement.newPolicy())
			replacedByName[replacement.newPolicy().GetName()] = true
		}
		if diff.new.RLSEnabled && !diff.old.RLSEnabled {
			stmts = append(stmts, enableRLSForTable(diff.new))
		}
		if diff.new.RLSForced && !diff.old.RLSForced {
			stmts = append(stmts, forceRLSForTable(diff.new))
		}

		if len(stmts) > 0 {
			graph = concatPartialGraphs(graph, g.vertex(diff.new, written, stmts))
			graph.dependencies = append(graph.dependencies,
				mustRun(buildTablePoliciesVertexId(tableName)).before(buildTableContractVertexId(tableName)))
		}

		// A replaced policy changes in the policy vertex. Every other changed policy is dropped before
		// the table's column drops: by the table's own vertex, or by the release of a function it calls
		// (see detachFunctionDependents), which runs before the table's vertex.
		newPoliciesByName := buildSchemaObjByNameMap(diff.new.Policies)
		for _, oldPolicy := range diff.old.Policies {
			var newPolicy *schema.Policy
			if p, kept := newPoliciesByName[oldPolicy.GetName()]; kept {
				if cmp.Equal(oldPolicy, p) {
					continue
				}
				newPolicy = &p
			}
			changedBy := buildTableVertexId(tableName, diffTypeAddAlter)
			if replacedByName[oldPolicy.GetName()] {
				changedBy = buildTablePoliciesVertexId(tableName)
			}
			graph.dependencies = append(graph.dependencies, g.stoppedReadingDependencies(changedBy, oldPolicy, newPolicy)...)
		}
	}
	return graph, nil
}

// vertex builds the policy vertex of table: after the table's own statements, and after every
// function the written policies call and every other relation they read, all of which PostgreSQL
// resolves at CREATE / ALTER POLICY time.
func (g *tablePoliciesSQLVertexGenerator) vertex(table schema.Table, written []schema.Policy, stmts []Statement) partialSQLGraph {
	if len(stmts) == 0 {
		return partialSQLGraph{}
	}
	vertexId := buildTablePoliciesVertexId(table.SchemaQualifiedName)
	deps := []dependency{
		mustRun(vertexId).after(buildTableVertexId(table.SchemaQualifiedName, diffTypeAddAlter)),
	}
	for _, policy := range written {
		for _, depFunction := range policy.DependsOnFunctions {
			deps = append(deps, mustRun(vertexId).after(buildFunctionVertexId(depFunction, diffTypeAddAlter)))
		}
		for _, depRelation := range policy.DependsOnRelations {
			if depRelation.GetName() == table.GetName() {
				continue
			}
			deps = append(deps, mustRun(vertexId).after(buildRelationVertexId(depRelation, diffTypeAddAlter)))
		}
	}
	return partialSQLGraph{
		vertices: []sqlVertex{{
			id:         vertexId,
			priority:   sqlPrioritySooner,
			statements: stmts,
		}},
		dependencies: deps,
	}
}

// stoppedReadingDependencies orders the vertex that carries a policy's DROP or ALTER before the
// drop of every relation the plan drops that the old expression reads and the new one (nil when
// the policy is dropped) does not. PostgreSQL records the relations a policy expression reads as
// dependencies of the policy and refuses to drop one while the old expression still reads it. A
// relation the policy keeps reading is left out: the policy still needs it afterwards. A policy
// that keeps reading a relation the plan drops and creates again never reaches here: it is
// released before the drop and created again after the create (see detachFunctionDependents).
func (g *tablePoliciesSQLVertexGenerator) stoppedReadingDependencies(vertexId sqlVertexId, oldPolicy schema.Policy, newPolicy *schema.Policy) []dependency {
	stillRead := make(map[string]bool)
	if newPolicy != nil {
		for _, rel := range newPolicy.DependsOnRelations {
			stillRead[rel.GetName()] = true
		}
	}
	var deps []dependency
	for _, rel := range oldPolicy.DependsOnRelations {
		if stillRead[rel.GetName()] || !g.droppedRelationsByName[rel.GetName()] {
			continue
		}
		deps = append(deps, mustRun(vertexId).before(buildRelationVertexId(rel, diffTypeDelete)))
	}
	return deps
}

func buildTablePoliciesVertexId(tableName schema.SchemaQualifiedName) sqlVertexId {
	return buildSchemaObjVertexId("table_policies", tableName.GetFQEscapedName(), diffTypeAddAlter)
}
