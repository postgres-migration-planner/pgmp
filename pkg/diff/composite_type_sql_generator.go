package diff

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/go-cmp/cmp"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

// compositeTypeSQLVertexGenerator handles `CREATE TYPE foo AS (...)` and
// `DROP TYPE foo` for user-defined composite types. It is a SQLVertexGenerator
// (rather than a plain SQLGenerator) so it can carry explicit ordering
// dependencies relative to the consumers of a composite type — namely tables,
// functions, procedures, and triggers, which may reference the type in column
// types, parameter types, or return types.
//
// Attributes added at the end are added in place. Any other change of the attributes
// re-creates the type and what uses it, or is refused when a table does (see
// identifyCompositeTypesToRecreate).
type compositeTypeSQLVertexGenerator struct {
	// newSchema and oldSchema are used to set up dependency edges between a
	// composite type's add/delete vertices and the tables, functions and
	// procedures that use it, from the composite-type dependencies recorded
	// on each object.
	newSchema schema.Schema
	oldSchema schema.Schema

	recreatedCompositeTypes map[string]bool
}

func newCompositeTypeSQLVertexGenerator(oldSchema, newSchema schema.Schema, recreatedCompositeTypes map[string]bool) sqlVertexGenerator[schema.CompositeType, compositeTypeDiff] {
	return &compositeTypeSQLVertexGenerator{
		newSchema:               newSchema,
		oldSchema:               oldSchema,
		recreatedCompositeTypes: recreatedCompositeTypes,
	}
}

func (c *compositeTypeSQLVertexGenerator) Add(ct schema.CompositeType) (partialSQLGraph, error) {
	addVertexId := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeAddAlter)

	stmts := []Statement{keepsStoredData(Statement{
		DDL:         buildCreateCompositeTypeDDL(ct),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})}
	stmts = append(stmts, commentDDLForAdd(commentTargetType(ct.SchemaQualifiedName), ct.Description)...)
	for _, attr := range ct.Attributes {
		stmts = append(stmts, commentDDLForAdd(commentTargetColumn(ct.SchemaQualifiedName, attr.Name), attr.Description)...)
	}
	stmts = append(stmts, ownerDDLForAdd(ownershipTarget("TYPE", ct.SchemaQualifiedName), ct.Owner)...)
	privilegeStmts, err := newStartingPrivileges(c.oldSchema, c.newSchema).statementsToReach(ct.Privileges, newTypePrivilegeSQLVertexGenerator(ct.SchemaQualifiedName, "TYPE"),
		createdObject{objectType: "TYPES", schemaName: ct.SchemaName, owner: ct.Owner})
	if err != nil {
		return partialSQLGraph{}, fmt.Errorf("generating composite type privilege statements: %w", err)
	}
	stmts = append(stmts, privilegeStmts...)

	// The type must exist before every table, function and procedure that PostgreSQL
	// records as depending on it is added or altered, and after every relation whose row
	// type one of its attributes uses. We add the dependencies from every consumer in the
	// new schema; the topo sort will pick the correct order.
	deps := c.consumerDepsForAddAlter(ct)
	deps = append(deps, c.compositeTypeDepsForAddAlter(ct)...)
	// Run after re-create (if recreated). Mirrors the view/mview pattern.
	deps = append(deps, mustRun(addVertexId).after(buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeDelete)))

	return partialSQLGraph{
		vertices: []sqlVertex{{
			id:         addVertexId,
			priority:   sqlPrioritySooner,
			statements: stmts,
		}},
		dependencies: deps,
	}, nil
}

func (c *compositeTypeSQLVertexGenerator) Delete(ct schema.CompositeType) (partialSQLGraph, error) {
	deleteVertexId := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeDelete)

	// The type must be dropped after every consumer (in the OLD schema) is
	// dropped or altered to no longer reference it, and before a relation whose
	// row type one of its attributes used is dropped. Add the dependencies from
	// every consumer's delete and add/alter vertices.
	deps := c.consumerDepsForDelete(ct)
	deps = append(deps, c.compositeTypeDepsForDelete(ct)...)

	return partialSQLGraph{
		vertices: []sqlVertex{{
			id:       deleteVertexId,
			priority: sqlPriorityDropsLast,
			statements: []Statement{keepsStoredData(Statement{
				DDL:         fmt.Sprintf("DROP TYPE %s", ct.GetFQEscapedName()),
				Timeout:     statementTimeoutDefault,
				LockTimeout: lockTimeoutDefault,
			})},
		}},
		dependencies: deps,
	}, nil
}

func (c *compositeTypeSQLVertexGenerator) Alter(d compositeTypeDiff) (partialSQLGraph, error) {
	appended, ok := appendedAttributes(d.old.Attributes, d.new.Attributes)
	if !ok {
		// Such a type is re-created, or refused (see identifyCompositeTypesToRecreate).
		return partialSQLGraph{}, fmt.Errorf("altering composite type attributes: %w", ErrNotImplemented)
	}
	// Comments — on the type or on its attributes — the owner and the privileges have statements of
	// their own and do not require touching the type itself.
	oldCopy := d.old
	oldCopy.Owner = d.new.Owner
	oldCopy.Description = d.new.Description
	oldCopy.Privileges = d.new.Privileges
	oldCopy.Attributes = d.new.Attributes
	// These follow from the attributes.
	oldCopy.DependsOnCompositeTypes = d.new.DependsOnCompositeTypes
	oldCopy.DependsOnRelations = d.new.DependsOnRelations
	oldCopy.DependsOnDomains = d.new.DependsOnDomains
	// Which tables use the type is a fact about the tables, and they have statements of their own.
	oldCopy.IsUsedByTable = d.new.IsUsedByTable
	if diff := cmp.Diff(oldCopy, d.new); diff != "" {
		return partialSQLGraph{}, fmt.Errorf("altering composite type to resolve the following diff %s: %w", diff, ErrNotImplemented)
	}

	id := buildCompositeTypeVertexId(d.new.SchemaQualifiedName, diffTypeAddAlter)
	var stmts []Statement
	var deps []dependency
	if len(appended) > 0 {
		stmts = append(stmts, addAttributesStatement(d.new.SchemaQualifiedName, appended))
		deps = c.appendedAttributeDeps(d.new)
	}
	stmts = append(stmts, commentDDLForAlter(commentTargetType(d.new.SchemaQualifiedName), d.old.Description, d.new.Description)...)
	for i, attr := range d.new.Attributes {
		oldDescription := ""
		if i < len(d.old.Attributes) {
			oldDescription = d.old.Attributes[i].Description
		}
		stmts = append(stmts, commentDDLForAlter(commentTargetColumn(d.new.SchemaQualifiedName, attr.Name), oldDescription, attr.Description)...)
	}
	stmts = append(stmts, ownerDDLForAlter(ownershipTarget("TYPE", d.new.SchemaQualifiedName), d.old.Owner, d.new.Owner)...)
	privilegeStmts, err := generateTypePrivilegeStatements(d.new.SchemaQualifiedName, "TYPE", d.privilegesDiff)
	if err != nil {
		return partialSQLGraph{}, err
	}
	stmts = append(stmts, privilegeStmts...)
	if len(stmts) == 0 {
		return partialSQLGraph{}, nil
	}
	return partialSQLGraph{
		vertices:     []sqlVertex{{id: id, priority: sqlPrioritySooner, statements: stmts}},
		dependencies: deps,
	}, nil
}

// appendedAttributes returns the attributes that new has after the ones of old, and false when that is not all
// that changes. The comments of the others can differ.
func appendedAttributes(old, new []schema.CompositeTypeAttribute) ([]schema.CompositeTypeAttribute, bool) {
	if len(new) < len(old) {
		return nil, false
	}
	kept := new[:len(old)]
	if !slices.Equal(withAttributeDescriptionsOf(old, kept), kept) {
		return nil, false
	}
	return new[len(old):], true
}

// addAttributesStatement adds the attributes in place. The type stays the same one, so nothing that uses it is
// touched, and the attribute is NULL in the values that are stored.
func addAttributesStatement(name schema.SchemaQualifiedName, attributes []schema.CompositeTypeAttribute) Statement {
	var actions []string
	for _, attr := range attributes {
		actions = append(actions, "ADD ATTRIBUTE "+buildAttributeDefinition(attr))
	}
	return keepsStoredData(Statement{
		DDL:         fmt.Sprintf("ALTER TYPE %s %s", name.GetFQEscapedName(), strings.Join(actions, ", ")),
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	})
}

// appendedAttributeDeps orders the added attributes after the types and relations that the plan creates for them,
// and before what uses the type.
func (c *compositeTypeSQLVertexGenerator) appendedAttributeDeps(ct schema.CompositeType) []dependency {
	id := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeAddAlter)

	var deps []dependency
	oldTypes := buildSchemaObjByNameMap(c.oldSchema.CompositeTypes)
	for _, dep := range ct.DependsOnCompositeTypes {
		if _, exists := oldTypes[dep.GetName()]; !exists {
			deps = append(deps, mustRun(id).after(buildCompositeTypeVertexId(dep, diffTypeAddAlter)))
		}
	}
	oldDomains := buildSchemaObjByNameMap(c.oldSchema.Domains)
	for _, dep := range ct.DependsOnDomains {
		if _, exists := oldDomains[dep.GetName()]; !exists {
			deps = append(deps, mustRun(id).after(buildDomainVertexId(dep, diffTypeAddAlter)))
		}
	}
	oldRelations := make(map[string]bool)
	for _, t := range c.oldSchema.Tables {
		oldRelations[t.GetName()] = true
	}
	for _, v := range c.oldSchema.Views {
		oldRelations[v.GetName()] = true
	}
	for _, v := range c.oldSchema.MaterializedViews {
		oldRelations[v.GetName()] = true
	}
	for _, dep := range ct.DependsOnRelations {
		if !oldRelations[dep.GetName()] {
			deps = append(deps, mustRun(id).after(buildRelationVertexId(dep, diffTypeAddAlter)))
		}
	}
	return append(deps, c.beforeConsumers(ct)...)
}

// withAttributeDescriptionsOf returns attrs with each attribute's comment
// replaced by the comment of the attribute at the same position in from. Lists
// of different length come back unchanged: such a diff is not comment-only.
func withAttributeDescriptionsOf(attrs, from []schema.CompositeTypeAttribute) []schema.CompositeTypeAttribute {
	if len(attrs) != len(from) {
		return attrs
	}
	out := make([]schema.CompositeTypeAttribute, len(attrs))
	for i, attr := range attrs {
		attr.Description = from[i].Description
		out[i] = attr
	}
	return out
}

func buildCompositeTypeVertexId(name schema.SchemaQualifiedName, d diffType) sqlVertexId {
	return buildSchemaObjVertexId("composite_type", name.GetFQEscapedName(), d)
}

func buildCreateCompositeTypeDDL(ct schema.CompositeType) string {
	if len(ct.Attributes) == 0 {
		// PostgreSQL does not allow `CREATE TYPE foo AS ()` with zero columns at
		// creation time, but it does allow ALTER TYPE ... DROP ATTRIBUTE down
		// to zero. Such a state is not reachable from a declarative schema
		// (which always describes what it wants from scratch), so emitting an
		// empty parens is fine — apply will fail with a clear PG error if it
		// ever happens.
		return fmt.Sprintf("CREATE TYPE %s AS ()", ct.GetFQEscapedName())
	}
	var attrDefs []string
	for _, a := range ct.Attributes {
		attrDefs = append(attrDefs, "\t"+buildAttributeDefinition(a))
	}
	return fmt.Sprintf("CREATE TYPE %s AS (\n%s\n)", ct.GetFQEscapedName(), strings.Join(attrDefs, ",\n"))
}

func buildAttributeDefinition(a schema.CompositeTypeAttribute) string {
	def := fmt.Sprintf("%s %s", schema.EscapeIdentifier(a.Name), a.Type)
	if !a.Collation.IsEmpty() {
		def += fmt.Sprintf(" COLLATE %s", a.Collation.GetFQEscapedName())
	}
	return def
}

// dependsOnAnyRecreatedType reports whether any of the given composite-type
// references is in the set of types being recreated (their attribute list is
// changing). Used to force-recreate functions and procedures so PostgreSQL
// resolves their argument/return types against the new layout.
func dependsOnAnyRecreatedType(deps []schema.SchemaQualifiedName, recreated map[string]bool) bool {
	for _, d := range deps {
		if recreated[d.GetName()] {
			return true
		}
	}
	return false
}

// consumerDepsForAddAlter returns dependency edges that force the
// composite type's CREATE to run before the CREATE/ALTER of every table,
// function and procedure of the new schema that depends on it, and after
// every relation whose row type one of its attributes uses. Only recorded
// dependencies give an edge: an edge the catalog does not have can close a
// cycle the catalog does not have.
func (c *compositeTypeSQLVertexGenerator) consumerDepsForAddAlter(ct schema.CompositeType) []dependency {
	addVertexId := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeAddAlter)

	deps := c.beforeConsumers(ct)
	for _, relation := range ct.DependsOnRelations {
		deps = append(deps, mustRun(addVertexId).after(buildRelationVertexId(relation, diffTypeAddAlter)))
	}
	return deps
}

func (c *compositeTypeSQLVertexGenerator) beforeConsumers(ct schema.CompositeType) []dependency {
	addVertexId := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeAddAlter)
	ctName := ct.GetName()

	var deps []dependency
	for _, t := range c.newSchema.Tables {
		if !consumerStillDependsOnType(t.DependsOnCompositeTypes, ctName) {
			continue
		}
		deps = append(deps, mustRun(addVertexId).before(buildTableVertexId(t.SchemaQualifiedName, diffTypeAddAlter)))
	}
	for _, v := range c.newSchema.Views {
		if consumerStillDependsOnType(v.DependsOnCompositeTypes, ctName) {
			deps = append(deps, mustRun(addVertexId).before(buildRelationKindVertexId(schema.RelationKindView, v.SchemaQualifiedName, diffTypeAddAlter)))
		}
	}
	for _, mv := range c.newSchema.MaterializedViews {
		if consumerStillDependsOnType(mv.DependsOnCompositeTypes, ctName) {
			deps = append(deps, mustRun(addVertexId).before(buildMaterializedViewVertexId(mv.SchemaQualifiedName, diffTypeAddAlter)))
		}
	}
	for _, f := range c.newSchema.Functions {
		if !consumerStillDependsOnType(f.DependsOnCompositeTypes, ctName) {
			continue
		}
		deps = append(deps, mustRun(addVertexId).before(buildFunctionVertexId(f.SchemaQualifiedName, diffTypeAddAlter)))
	}
	for _, p := range c.newSchema.Procedures {
		if !consumerStillDependsOnType(p.DependsOnCompositeTypes, ctName) {
			continue
		}
		deps = append(deps, mustRun(addVertexId).before(buildProcedureVertexId(p.SchemaQualifiedName, diffTypeAddAlter)))
	}
	return deps
}

func (c *compositeTypeSQLVertexGenerator) compositeTypeDepsForAddAlter(ct schema.CompositeType) []dependency {
	addVertexId := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeAddAlter)

	var deps []dependency
	for _, dep := range ct.DependsOnCompositeTypes {
		deps = append(deps, mustRun(addVertexId).after(buildCompositeTypeVertexId(dep, diffTypeAddAlter)))
	}
	return deps
}

// consumerDepsForDelete returns dependency edges that force the
// composite type's DROP to run after every consumer in the old schema that
// depended on it is dropped or (when the same consumer is altered in place)
// altered to no longer reference the type.
//
// When a consumer (function/procedure) STILL references this type in the
// new schema — i.e. the type is being recreated because its attributes
// changed and the consumer is force-recreated alongside it — we must NOT
// add the `typeDelete > consumerAddAlter` edge: doing so would force the
// consumer to be created BEFORE the type is dropped, which contradicts
// the required order
//
//	consumerDelete < typeDelete < typeAdd < consumerAddAlter
//
// Only consumers that actually referenced the type get an edge: a consumer
// that never referenced it would otherwise combine with the type's ADD->consumer
// edge into a cycle. Tables are refused recreation when a column depends on
// the type (see buildSchemaDiff), so their add/alter edge only serves a table
// that stops using a type being dropped.
func (c *compositeTypeSQLVertexGenerator) consumerDepsForDelete(ct schema.CompositeType) []dependency {
	deleteVertexId := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeDelete)
	ctName := ct.GetName()

	newFunctionsByName := make(map[string]schema.Function, len(c.newSchema.Functions))
	for _, f := range c.newSchema.Functions {
		newFunctionsByName[f.GetName()] = f
	}
	newProceduresByName := make(map[string]schema.Procedure, len(c.newSchema.Procedures))
	for _, p := range c.newSchema.Procedures {
		newProceduresByName[p.GetName()] = p
	}

	var deps []dependency
	for _, t := range c.oldSchema.Tables {
		if !consumerStillDependsOnType(t.DependsOnCompositeTypes, ctName) {
			continue
		}
		deps = append(deps, mustRun(deleteVertexId).after(buildTableVertexId(t.SchemaQualifiedName, diffTypeDelete)))
		deps = append(deps, mustRun(deleteVertexId).after(buildTableVertexId(t.SchemaQualifiedName, diffTypeAddAlter)))
	}
	for _, relation := range ct.DependsOnRelations {
		deps = append(deps, mustRun(deleteVertexId).before(buildRelationVertexId(relation, diffTypeDelete)))
	}
	for _, f := range c.oldSchema.Functions {
		if !consumerStillDependsOnType(f.DependsOnCompositeTypes, ctName) {
			continue
		}
		deps = append(deps, mustRun(deleteVertexId).after(buildFunctionVertexId(f.SchemaQualifiedName, diffTypeDelete)))
		newFunction, hasNewFunction := newFunctionsByName[f.GetName()]
		newDeps := newFunction.DependsOnCompositeTypes
		if hasNewFunction && !consumerStillDependsOnType(newDeps, ctName) && !dependsOnAnyRecreatedType(newDeps, c.recreatedCompositeTypes) {
			deps = append(deps, mustRun(deleteVertexId).after(buildFunctionVertexId(f.SchemaQualifiedName, diffTypeAddAlter)))
		}
	}
	for _, p := range c.oldSchema.Procedures {
		if !consumerStillDependsOnType(p.DependsOnCompositeTypes, ctName) {
			continue
		}
		deps = append(deps, mustRun(deleteVertexId).after(buildProcedureVertexId(p.SchemaQualifiedName, diffTypeDelete)))
		newProcedure, hasNewProcedure := newProceduresByName[p.GetName()]
		newDeps := newProcedure.DependsOnCompositeTypes
		if hasNewProcedure && !consumerStillDependsOnType(newDeps, ctName) && !dependsOnAnyRecreatedType(newDeps, c.recreatedCompositeTypes) {
			deps = append(deps, mustRun(deleteVertexId).after(buildProcedureVertexId(p.SchemaQualifiedName, diffTypeAddAlter)))
		}
	}
	return deps
}

func (c *compositeTypeSQLVertexGenerator) compositeTypeDepsForDelete(ct schema.CompositeType) []dependency {
	deleteVertexId := buildCompositeTypeVertexId(ct.SchemaQualifiedName, diffTypeDelete)

	var deps []dependency
	for _, dep := range ct.DependsOnCompositeTypes {
		deps = append(deps, mustRun(deleteVertexId).before(buildCompositeTypeVertexId(dep, diffTypeDelete)))
	}
	return deps
}

func consumerStillDependsOnType(deps []schema.SchemaQualifiedName, ctName string) bool {
	for _, d := range deps {
		if d.GetName() == ctName {
			return true
		}
	}
	return false
}
