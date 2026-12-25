package schema

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/jackc/pgx/v4"
	"github.com/mitchellh/hashstructure/v2"
	"github.com/postgres-migration-planner/pgmp/internal/concurrent"
	"github.com/postgres-migration-planner/pgmp/internal/queries"
	"golang.org/x/sync/errgroup"
)

type (
	// Object represents a resource in a schema (table, column, index...)
	Object interface {
		// GetName is used to identify the old and new versions of a schema object between the old and new schemas
		// If the name is not present in the old schema objects list, then it is added
		// If the name is not present in the new schemas objects list, then it is removed
		// Otherwise, it has persisted across two schemas and is possibly altered
		//
		// GetName should be qualified with the schema name.
		GetName() string
	}

	// SchemaQualifiedName represents a schema object name scoped within a schema
	SchemaQualifiedName struct {
		SchemaName string
		// EscapedName is the name of the object. It should already be escaped
		// We take an escaped name because there are weird exceptions, like functions, where we can't just
		// surround the name in quotes
		EscapedName string
	}
)

func (o SchemaQualifiedName) GetName() string {
	return o.GetFQEscapedName()
}

// GetSchemaQualifiedName returns the name itself, for the objects that embed it.
func (o SchemaQualifiedName) GetSchemaQualifiedName() SchemaQualifiedName {
	return o
}

// GetFQEscapedName gets the fully-qualified, escaped name of the schema object, including the schema name
func (o SchemaQualifiedName) GetFQEscapedName() string {
	return fmt.Sprintf("%s.%s", EscapeIdentifier(o.SchemaName), o.EscapedName)
}

func (o SchemaQualifiedName) IsEmpty() bool {
	return len(o.SchemaName) == 0
}

// Schema is the schema of the database, not just a single Postgres schema.
type Schema struct {
	// ApplyingRole is the role the session that read the schema connects as (`current_user`). It
	// is the role a plan generated against this schema runs as, so a default privilege scoped to
	// another target role does not apply to the objects the plan creates. It describes the
	// session, not the schema, so it is left out of the schema hash.
	ApplyingRole string `hash:"ignore"`
	// ServerVersionNum is the version of the server the schema was read from (`server_version_num`):
	// it decides which statements a plan may use. It describes the server, not the schema, so it is
	// left out of the schema hash.
	ServerVersionNum  int `hash:"ignore"`
	NamedSchemas      []NamedSchema
	DefaultPrivileges []DefaultPrivilege
	// DefaultPrivilegesOutsideFilter are the database-wide default privileges when the read is limited
	// to given schemas: a plan does not change them, and a new object starts from them all the same.
	DefaultPrivilegesOutsideFilter []DefaultPrivilege `hash:"ignore"`
	Extensions                     []Extension
	Enums                          []Enum
	CompositeTypes                 []CompositeType
	Domains                        []Domain
	Tables                         []Table
	Indexes                        []Index
	ExtendedStatistics             []ExtendedStatistics
	ForeignKeyConstraints          []ForeignKeyConstraint
	NotNullConstraints             []NotNullConstraint
	Sequences                      []Sequence
	Functions                      []Function
	Procedures                     []Procedure
	Triggers                       []Trigger
	Views                          []View
	MaterializedViews              []MaterializedView
	// UnmodelledObjects is everything read from the database that no other field holds.
	UnmodelledObjects []UnmodelledObject
}

// Normalize normalizes the schema (alphabetically sorts tables and columns in tables).
// Useful for hashing and testing.
func (s Schema) Normalize() Schema {
	var normNamedSchemas []NamedSchema
	for _, namedSchema := range sortSchemaObjectsByName(s.NamedSchemas) {
		namedSchema.Privileges = sortSchemaObjectsByName(namedSchema.Privileges)
		normNamedSchemas = append(normNamedSchemas, namedSchema)
	}
	s.NamedSchemas = normNamedSchemas
	s.DefaultPrivileges = sortSchemaObjectsByName(s.DefaultPrivileges)
	s.DefaultPrivilegesOutsideFilter = sortSchemaObjectsByName(s.DefaultPrivilegesOutsideFilter)
	s.Extensions = sortSchemaObjectsByName(s.Extensions)
	for i := range s.Enums {
		s.Enums[i].Privileges = sortSchemaObjectsByName(s.Enums[i].Privileges)
	}
	s.Enums = sortSchemaObjectsByName(s.Enums)

	// Composite type attribute order is meaningful (it determines the layout of every value
	// of that type), so do NOT sort attributes — only sort the types themselves.
	var normCompositeTypes []CompositeType
	for _, compositeType := range sortSchemaObjectsByName(s.CompositeTypes) {
		compositeType.DependsOnCompositeTypes = sortSchemaObjectsByName(compositeType.DependsOnCompositeTypes)
		compositeType.DependsOnDomains = sortSchemaObjectsByName(compositeType.DependsOnDomains)
		compositeType.DependsOnRelations = sortSchemaObjectsByName(compositeType.DependsOnRelations)
		compositeType.Privileges = sortSchemaObjectsByName(compositeType.Privileges)
		normCompositeTypes = append(normCompositeTypes, compositeType)
	}
	s.CompositeTypes = normCompositeTypes
	var normDomains []Domain
	for _, d := range sortSchemaObjectsByName(s.Domains) {
		// Domain constraints are un-ordered in Postgres (they are all evaluated for every
		// value), so sorting them by name is safe and makes the schema deterministic.
		d.Constraints = sortSchemaObjectsByName(d.Constraints)
		d.DependsOnFunctions = sortSchemaObjectsByName(d.DependsOnFunctions)
		d.DependsOnDomains = sortSchemaObjectsByName(d.DependsOnDomains)
		d.DependsOnSequences = sortSchemaObjectsByName(d.DependsOnSequences)
		d.Privileges = sortSchemaObjectsByName(d.Privileges)
		normDomains = append(normDomains, d)
	}
	s.Domains = normDomains

	var normTables []Table
	for _, t := range sortSchemaObjectsByName(s.Tables) {
		normTables = append(normTables, normalizeTable(t))
	}
	s.Tables = normTables

	s.Indexes = sortSchemaObjectsByName(s.Indexes)
	var normExtendedStatistics []ExtendedStatistics
	for _, stats := range sortSchemaObjectsByName(s.ExtendedStatistics) {
		stats.DependsOnFunctions = sortSchemaObjectsByName(stats.DependsOnFunctions)
		normExtendedStatistics = append(normExtendedStatistics, stats)
	}
	s.ExtendedStatistics = normExtendedStatistics
	s.ForeignKeyConstraints = sortSchemaObjectsByName(s.ForeignKeyConstraints)
	s.NotNullConstraints = sortSchemaObjectsByName(s.NotNullConstraints)

	var normSequences []Sequence
	for _, seq := range sortSchemaObjectsByName(s.Sequences) {
		seq.Privileges = sortSchemaObjectsByName(seq.Privileges)
		normSequences = append(normSequences, seq)
	}
	s.Sequences = normSequences

	var normFunctions []Function
	for _, function := range sortSchemaObjectsByName(s.Functions) {
		function.DependsOnFunctions = sortSchemaObjectsByName(function.DependsOnFunctions)
		function.DependsOnCompositeTypes = sortSchemaObjectsByName(function.DependsOnCompositeTypes)
		function.Privileges = sortSchemaObjectsByName(function.Privileges)
		function.DependsOnDomains = sortSchemaObjectsByName(function.DependsOnDomains)
		function.DependsOnRelations = sortSchemaObjectsByName(function.DependsOnRelations)
		function.StoredRowTypes = sortSchemaObjectsByName(function.StoredRowTypes)
		normFunctions = append(normFunctions, function)
	}
	s.Functions = normFunctions

	var normProcedures []Procedure
	for _, procedure := range sortSchemaObjectsByName(s.Procedures) {
		procedure.Privileges = sortSchemaObjectsByName(procedure.Privileges)
		procedure.DependsOnDomains = sortSchemaObjectsByName(procedure.DependsOnDomains)
		procedure.DependsOnRelations = sortSchemaObjectsByName(procedure.DependsOnRelations)
		normProcedures = append(normProcedures, procedure)
	}
	s.Procedures = normProcedures

	s.Triggers = sortSchemaObjectsByName(s.Triggers)

	var normViews []View
	for _, v := range sortSchemaObjectsByName(s.Views) {
		normViews = append(normViews, normalizeView(v))
	}
	s.Views = normViews

	var normMaterializedViews []MaterializedView
	for _, mv := range sortSchemaObjectsByName(s.MaterializedViews) {
		normMaterializedViews = append(normMaterializedViews, normalizeMaterializedView(mv))
	}
	s.MaterializedViews = normMaterializedViews

	s.UnmodelledObjects = sortSchemaObjectsByName(s.UnmodelledObjects)

	return s
}

func normalizeTable(t Table) Table {
	t.DependsOnDomains = sortSchemaObjectsByName(t.DependsOnDomains)
	t.DependsOnCompositeTypes = sortSchemaObjectsByName(t.DependsOnCompositeTypes)
	// Don't normalize columns order. their order is derived from the postgres catalogs
	// (relevant to data packing)
	var normCheckConstraints []CheckConstraint
	for _, checkConstraint := range sortSchemaObjectsByName(t.CheckConstraints) {
		checkConstraint.DependsOnFunctions = sortSchemaObjectsByName(checkConstraint.DependsOnFunctions)
		checkConstraint.KeyColumns = sortByKey(checkConstraint.KeyColumns, func(s string) string {
			return s
		})
		normCheckConstraints = append(normCheckConstraints, checkConstraint)
	}
	t.CheckConstraints = normCheckConstraints

	var normPolicies []Policy
	for _, p := range sortSchemaObjectsByName(t.Policies) {
		p.AppliesTo = sortByKey(p.AppliesTo, func(s string) string {
			return s
		})
		p.Columns = sortByKey(p.Columns, func(s string) string {
			return s
		})
		p.DependsOnFunctions = sortSchemaObjectsByName(p.DependsOnFunctions)
		p.DependsOnRelations = sortSchemaObjectsByName(p.DependsOnRelations)
		normPolicies = append(normPolicies, p)
	}
	t.Policies = normPolicies

	t.Privileges = sortSchemaObjectsByName(t.Privileges)
	t.ColumnPrivileges = sortSchemaObjectsByName(t.ColumnPrivileges)

	return t
}

func normalizeView(v View) View {
	var normTableDeps []TableDependency
	for _, d := range sortSchemaObjectsByName(v.TableDependencies) {
		d.Columns = sortByKey(d.Columns, func(s string) string { return s })
		normTableDeps = append(normTableDeps, d)
	}
	v.TableDependencies = normTableDeps

	v.Privileges = sortSchemaObjectsByName(v.Privileges)
	v.DependsOnFunctions = sortSchemaObjectsByName(v.DependsOnFunctions)
	v.DependsOnCompositeTypes = sortSchemaObjectsByName(v.DependsOnCompositeTypes)

	return v
}

func normalizeMaterializedView(mv MaterializedView) MaterializedView {
	var normTableDeps []TableDependency
	for _, d := range sortSchemaObjectsByName(mv.TableDependencies) {
		d.Columns = sortByKey(d.Columns, func(s string) string { return s })
		normTableDeps = append(normTableDeps, d)
	}
	mv.TableDependencies = normTableDeps
	mv.DependsOnFunctions = sortSchemaObjectsByName(mv.DependsOnFunctions)
	mv.DependsOnCompositeTypes = sortSchemaObjectsByName(mv.DependsOnCompositeTypes)
	mv.Privileges = sortSchemaObjectsByName(mv.Privileges)
	return mv
}

// sortSchemaObjectsByName returns a (copied) sorted list of schema objects.
func sortSchemaObjectsByName[S Object](vals []S) []S {
	return sortByKey(vals, func(v S) string {
		return v.GetName()
	})
}

func sortByKey[S any](vals []S, getValFn func(S) string) []S {
	clonedVals := make([]S, len(vals))
	copy(clonedVals, vals)
	sort.Slice(clonedVals, func(i, j int) bool {
		return getValFn(clonedVals[i]) < getValFn(clonedVals[j])
	})
	return clonedVals
}

func (s Schema) Hash() (string, error) {
	// ApplyingRole and ServerVersionNum are tagged out of the hash: they describe the session and the
	// server, not the schema.
	hashVal, err := hashstructure.Hash(s.Normalize(), hashstructure.FormatV2, nil)
	if err != nil {
		return "", fmt.Errorf("hashing schema: %w", err)
	}
	return fmt.Sprintf("%x", hashVal), nil
}

// ReplicaIdentity is what follows REPLICA IDENTITY in the statement that sets it.
type ReplicaIdentity string

const (
	ReplicaIdentityDefault ReplicaIdentity = "DEFAULT"
	ReplicaIdentityNothing ReplicaIdentity = "NOTHING"
	ReplicaIdentityFull    ReplicaIdentity = "FULL"
)

// ReplicaIdentityUsingIndex is the replica identity that is an index of the table.
func ReplicaIdentityUsingIndex(indexName string) ReplicaIdentity {
	return ReplicaIdentity("USING INDEX " + EscapeIdentifier(indexName))
}

// IsIndex reports whether the replica identity is an index.
func (r ReplicaIdentity) IsIndex() bool {
	return strings.HasPrefix(string(r), "USING INDEX ")
}

// buildReplicaIdentity reads pg_class.relreplident and the index marked as the table's replica identity.
func buildReplicaIdentity(relreplident, indexName string) (ReplicaIdentity, error) {
	switch relreplident {
	case "d":
		return ReplicaIdentityDefault, nil
	case "n":
		return ReplicaIdentityNothing, nil
	case "f":
		return ReplicaIdentityFull, nil
	case "i":
		if indexName == "" {
			// The index was dropped, which PostgreSQL treats as NOTHING.
			return ReplicaIdentityNothing, nil
		}
		return ReplicaIdentityUsingIndex(indexName), nil
	}
	return "", fmt.Errorf("unknown replica identity %q", relreplident)
}

// NamedSchema represents a schema in the database. We call it NamedSchema to distinguish it from the Postgres Database
// schema
type NamedSchema struct {
	Name string
	// Description is the comment attached to the schema (pg_description). Empty means no comment.
	Description string
	// Owner is used for ownership diffs and for filtering the owner's implicit schema privileges.
	Owner      string
	Privileges []SchemaPrivilege
}

func (n NamedSchema) GetName() string {
	return n.Name
}

// SchemaPrivilege represents a privilege granted on a schema.
type SchemaPrivilege struct {
	// Grantee is the role that has the privilege. Empty string means PUBLIC.
	Grantee string
	// Privilege is the type of privilege (USAGE, CREATE)
	Privilege string
	// IsGrantable indicates if the grantee can grant this privilege to others (WITH GRANT OPTION)
	IsGrantable bool
}

func (p SchemaPrivilege) GetName() string {
	grantee := p.Grantee
	if grantee == "" {
		grantee = "PUBLIC"
	}
	return fmt.Sprintf("%s:%s", grantee, p.Privilege)
}

// DefaultPrivilegeEffect is what a default privilege does to the privileges a new object starts with.
type DefaultPrivilegeEffect string

const (
	DefaultPrivilegeGranted                DefaultPrivilegeEffect = "granted"
	DefaultPrivilegeGrantedWithGrantOption DefaultPrivilegeEffect = "granted with grant option"
	// DefaultPrivilegeTakenAway is a privilege PostgreSQL gives by default and a database-wide rule
	// does not, such as EXECUTE of PUBLIC on a function. A rule of a schema cannot take one away.
	DefaultPrivilegeTakenAway DefaultPrivilegeEffect = "taken away"
)

// DefaultPrivilege is one privilege of an `ALTER DEFAULT PRIVILEGES` rule. A rule of a schema adds
// grants. A database-wide rule replaces what PostgreSQL gives by default, and each privilege is one
// difference between the two.
type DefaultPrivilege struct {
	// TargetRole is the role whose newly created objects the rule applies to (`FOR ROLE`).
	TargetRole string
	// SchemaName is the schema the rule is scoped to (`IN SCHEMA`). Empty means database-wide.
	SchemaName string
	// ObjectType is the object class the rule applies to (see defaultACLObjectTypes).
	ObjectType string
	// Grantee is the role that receives the privilege. Empty string means PUBLIC.
	Grantee string
	// Privilege is the type of privilege, e.g. SELECT, USAGE, EXECUTE.
	Privilege string
	Effect    DefaultPrivilegeEffect
}

func (p DefaultPrivilege) GetName() string {
	grantee := p.Grantee
	if grantee == "" {
		grantee = "PUBLIC"
	}
	return fmt.Sprintf("%s:%s:%s:%s:%s", p.TargetRole, p.SchemaName, p.ObjectType, grantee, p.Privilege)
}

// defaultACLObjectTypes maps a `pg_default_acl.defaclobjtype` char to the keyword used by
// `ALTER DEFAULT PRIVILEGES ... ON <object type>`.
var defaultACLObjectTypes = map[string]string{
	"r": "TABLES",
	"S": "SEQUENCES",
	"f": "FUNCTIONS",
	"T": "TYPES",
	"n": "SCHEMAS",
	"L": "LARGE OBJECTS",
}

type Extension struct {
	SchemaQualifiedName
	Version string
	// Description is the comment attached to the extension (pg_description). Empty means no comment.
	Description string
	// PrecedesDefaultPrivileges is whether an object of the extension has what PostgreSQL gives a new one
	// where the default privileges of the database give something else: the extension was created before
	// them, or the privilege was changed by hand.
	PrecedesDefaultPrivileges bool `hash:"ignore"`
}

type Enum struct {
	SchemaQualifiedName
	// Owner is the role that owns the enum type.
	Owner  string
	Labels []string
	// Privileges are the type's ACL rows (pg_type.typacl), including PUBLIC's class-default
	// USAGE. Keeping the default row distinguishes "PUBLIC keeps USAGE" from "PUBLIC's USAGE
	// was revoked", which are different schemas.
	Privileges []Privilege
	// Description is the comment attached to the enum type (pg_description). Empty means no comment.
	Description string
}

// CompositeTypeAttribute represents a single attribute (field) of a composite type.
type CompositeTypeAttribute struct {
	Name string
	// Type is the formatted type, as returned by `pg_catalog.format_type` (e.g. `integer`, `numeric(10,2)`,
	// `text[]`, or another schema-qualified composite type).
	Type      string
	Collation SchemaQualifiedName
	// Description is the comment attached to the attribute (`COMMENT ON COLUMN type.attribute`).
	// Empty means no comment.
	Description string
}

func (a CompositeTypeAttribute) GetName() string {
	return a.Name
}

// CompositeType represents a user-defined composite type (`CREATE TYPE foo AS (a int, b text)`).
// It does NOT include the implicit row types created for tables/views — those have a backing
// pg_class entry of relkind != 'c' and are filtered out by GetCompositeTypes.
type CompositeType struct {
	SchemaQualifiedName
	// Owner is the role that owns the type.
	Owner      string
	Attributes []CompositeTypeAttribute
	// Privileges are the type's ACL rows (pg_type.typacl), including PUBLIC's class-default
	// USAGE. Keeping the default row distinguishes "PUBLIC keeps USAGE" from "PUBLIC's USAGE
	// was revoked", which are different schemas.
	Privileges []Privilege
	// DependsOnCompositeTypes is the list of user-defined composite types referenced
	// by this composite type's attributes, including references through array types.
	DependsOnCompositeTypes []SchemaQualifiedName
	// DependsOnRelations is the list of relations whose row type at least one of this
	// composite type's attributes uses, including through an array type. The type must be
	// created after they exist and dropped before they are dropped.
	DependsOnRelations []RelationDependency
	// Description is the comment attached to the type (pg_description). Empty means no comment.
	Description string
	// DependsOnDomains is the list of domains used as the type of at least one of this
	// composite type's attributes, including references through array types.
	DependsOnDomains []SchemaQualifiedName
	// TableColumns are the table columns that hold values of the type, also inside an array, a domain,
	// a range, another composite type or a row. A type with one is only changed in place: re-creating it
	// would mean rewriting the tables.
	TableColumns []TableColumn `hash:"ignore"`
	// AttributeReaders are the objects that read an attribute of the type. PostgreSQL refuses to drop the
	// attribute while they do.
	AttributeReaders []AttributeReader `hash:"ignore"`
}

// TableColumn names a column of a table.
type TableColumn struct {
	Table  SchemaQualifiedName
	Column string
}

// AttributeReaderKind is the kind of an object that reads an attribute of a composite type.
type AttributeReaderKind string

const (
	AttributeReaderKindFunction         AttributeReaderKind = "function"
	AttributeReaderKindView             AttributeReaderKind = "view"
	AttributeReaderKindMaterializedView AttributeReaderKind = "materialized_view"
	AttributeReaderKindIndex            AttributeReaderKind = "index"
	AttributeReaderKindTrigger          AttributeReaderKind = "trigger"
	AttributeReaderKindStatistics       AttributeReaderKind = "statistics"
	// AttributeReaderKindOther is an object of any other kind, or one that the schema does not hold.
	AttributeReaderKindOther AttributeReaderKind = ""
)

// AttributeReader is an object that reads an attribute of a composite type.
type AttributeReader struct {
	Attribute string
	Kind      AttributeReaderKind
	// Name is empty for AttributeReaderKindOther. A trigger has the schema of its table.
	Name SchemaQualifiedName
	// Table is the table that the object belongs to, if any.
	Table SchemaQualifiedName
	// Description names the object the way PostgreSQL does.
	Description string
}

// DomainConstraint is a CHECK constraint attached to a domain.
type DomainConstraint struct {
	Name string
	// Def is the constraint definition as `pg_get_constraintdef` prints it, e.g.
	// `CHECK ((VALUE > (0)::numeric))` or `CHECK (some_schema.is_valid(VALUE)) NOT VALID`,
	// with every nested OR and AND kept nested (keepNestedChains), so that it creates
	// exactly the constraint it was read from.
	Def string
}

func (c DomainConstraint) GetName() string {
	return c.Name
}

// Domain represents a user-defined domain (`CREATE DOMAIN foo AS numeric CHECK (VALUE > 0)`).
type Domain struct {
	SchemaQualifiedName
	// Owner is the role that owns the domain.
	Owner string
	// BaseType is the underlying type formatted by `pg_catalog.format_type`, including the
	// type modifier, e.g. `numeric(10,2)`.
	BaseType string
	// IsNotNull is the domain-level NOT NULL constraint.
	IsNotNull bool
	// Default is the SQL string of the domain's default value. Empty means no default.
	Default string
	// DefaultDrawsNothing is what it is for a Column.
	DefaultDrawsNothing bool
	// Collation is only set if the domain's collation differs from its base type's collation.
	Collation   SchemaQualifiedName
	Constraints []DomainConstraint
	// DependsOnFunctions is the list of functions referenced by the domain's CHECK
	// expressions and default value. The domain must be created after them and dropped
	// before them.
	DependsOnFunctions []SchemaQualifiedName
	// DependsOnDomains is the list of domains this domain is built on top of (a domain
	// may have another domain as its base type) and the domains its CHECK expressions name
	// (as a `::regtype` constant). The domain must be created after them and dropped before
	// them.
	DependsOnDomains []SchemaQualifiedName
	// DependsOnSequences is the list of sequences the domain's default and its CHECK expressions name.
	// The domain must be created after them and dropped before them.
	DependsOnSequences []SchemaQualifiedName
	// Description is the comment attached to the domain (pg_description). Empty means no comment.
	Description string
	// Privileges are the type's ACL rows (pg_type.typacl), including PUBLIC's class-default
	// USAGE. Keeping the default row distinguishes "PUBLIC keeps USAGE" from "PUBLIC's USAGE
	// was revoked", which are different schemas.
	Privileges []Privilege
}

type Table struct {
	SchemaQualifiedName
	// Owner is the role that owns the table.
	Owner            string
	Columns          []Column
	CheckConstraints []CheckConstraint
	Policies         []Policy
	Privileges       []TablePrivilege
	ColumnPrivileges []ColumnPrivilege
	IsUnlogged       bool
	ReplicaIdentity  ReplicaIdentity
	// IsNamedByPublication is whether a publication names the table, rather than all tables or its schema.
	IsNamedByPublication bool
	RLSEnabled           bool
	RLSForced            bool

	// Options represents key value map of table storage parameters, i.e., pg_class.reloptions.
	// Empty means the table has no storage parameters of its own.
	Options map[string]string

	// IsPartitionedOrPartition is whether the table has partitions or is one. A plan refuses it.
	IsPartitionedOrPartition bool

	// Description is the comment attached to the table (pg_description). Empty means no comment.
	Description string
	// DependsOnDomains is the list of domains used as the type of at least one of the
	// table's columns. The table must be created/altered after those domains exist.
	DependsOnDomains []SchemaQualifiedName
	// DependsOnCompositeTypes is the list of user-defined composite types PostgreSQL
	// records the table as depending on (pg_depend): through a column's type, including
	// through an array type, and through what its constraints, column defaults and
	// generation expressions, indexes, policies and triggers name. The table must be
	// created/altered after those types exist and a type must be dropped after the table
	// stops using it.
	DependsOnCompositeTypes []SchemaQualifiedName
}

// Privilege represents a privilege granted on a schema object.
type Privilege struct {
	// Grantee is the role that has the privilege. Empty string means PUBLIC.
	Grantee string
	// Privilege is the type of privilege (SELECT, EXECUTE, etc.)
	Privilege string
	// IsGrantable indicates if the grantee can grant this privilege to others (WITH GRANT OPTION)
	IsGrantable bool
}

func (p Privilege) GetName() string {
	grantee := p.Grantee
	if grantee == "" {
		grantee = "PUBLIC"
	}
	return fmt.Sprintf("%s:%s", grantee, p.Privilege)
}

// TablePrivilege represents a privilege granted on a table.
type TablePrivilege = Privilege

// ColumnPrivilege represents a privilege granted on a single column of a table.
type ColumnPrivilege struct {
	// ColumnName is the name of the column the privilege is granted on.
	ColumnName string
	// Grantee is the role that has the privilege. Empty string means PUBLIC.
	Grantee string
	// Privilege is the type of privilege (SELECT, INSERT, UPDATE, REFERENCES)
	Privilege string
	// IsGrantable indicates if the grantee can grant this privilege to others (WITH GRANT OPTION)
	IsGrantable bool
}

func (p ColumnPrivilege) GetName() string {
	grantee := p.Grantee
	if grantee == "" {
		grantee = "PUBLIC"
	}
	return fmt.Sprintf("%s:%s:%s", p.ColumnName, grantee, p.Privilege)
}

type ColumnIdentityType string

const (
	ColumnIdentityTypeAlways    ColumnIdentityType = "a"
	ColumnIdentityTypeByDefault ColumnIdentityType = "d"
)

func parseColumnIdentityType(attidentity string) (ColumnIdentityType, error) {
	switch identityType := ColumnIdentityType(attidentity); identityType {
	case ColumnIdentityTypeAlways, ColumnIdentityTypeByDefault:
		return identityType, nil
	default:
		return "", fmt.Errorf("unknown identity type %q", attidentity)
	}
}

type (
	ColumnIdentity struct {
		Type       ColumnIdentityType
		MinValue   int64
		MaxValue   int64
		StartValue int64
		Increment  int64
		CacheSize  int64
		Cycle      bool
	}

	Column struct {
		Name string
		Type string
		// HasUserDefinedType is whether the type is not one PostgreSQL ships: an enum, a domain or a type
		// of an extension, for example.
		HasUserDefinedType bool
		Collation          SchemaQualifiedName
		// If the column has a default value, this will be a SQL string representing that value.
		// Examples:
		//   ''::text
		//   CURRENT_TIMESTAMP
		// If empty, indicates that there is no default value.
		Default string
		// GeneratedColumnType is pg_attribute.attgenerated: empty for an ordinary column,
		// GeneratedColumnTypeStored for a stored generated column, and
		// GeneratedColumnTypeVirtual for a virtual one (PostgreSQL 18+).
		GeneratedColumnType string
		// If the column is a generated column, this will be the generation expression.
		// Examples:
		//   to_tsvector('simple', title || ' ' || coalesce(artist, ''))
		//   (price * 1.1)
		// Only populated if GeneratedColumnType is not empty.
		GenerationExpression string
		// GenerationDependsOnColumns names the other columns of the table the generation
		// expression reads, in their physical order. PostgreSQL refuses to add a generated column
		// before the columns it reads exist. Empty for an ordinary column.
		GenerationDependsOnColumns []string
		IsNullable                 bool
		// HasMissingValOptimization refers to the 'attmissingval' optimization for adding columns with a default.
		HasMissingValOptimization bool
		// Size is the number of bytes required to store the value.
		// It is used for data-packing purposes
		Size     int
		Identity *ColumnIdentity
		// Description is the comment attached to the column (pg_description). Empty means no comment.
		Description string
		// DefaultDependsOnFunctions is the list of functions the column's default, or a generated
		// column's generation expression, calls. PostgreSQL refuses to drop such a function while
		// the default or the generated column exists.
		DefaultDependsOnFunctions []SchemaQualifiedName
		// DefaultDrawsNothing is whether the column has a default and every function that it calls is known to
		// draw from no sequence. False beside a default means that nothing says so.
		DefaultDrawsNothing bool
	}
)

// The values of pg_attribute.attgenerated.
const (
	// GeneratedColumnTypeStored is a generated column whose values are computed and stored when
	// a row is written.
	GeneratedColumnTypeStored = "s"
	// GeneratedColumnTypeVirtual is a generated column whose values are computed when the row is
	// read (PostgreSQL 18 and later).
	GeneratedColumnTypeVirtual = "v"
)

func (c Column) GetName() string {
	return c.Name
}

func (c Column) IsCollated() bool {
	return !c.Collation.IsEmpty()
}

var (
	// idxToConcurrentlyRegex matches the start of the statement. UNIQUE is an optional match
	// because only UNIQUE indices will have the UNIQUE keyword in their pg_get_indexdef statement
	idxToConcurrentlyRegex = regexp.MustCompile("^CREATE (UNIQUE )?INDEX ")
)

// GetIndexDefStatement is the output of pg_getindexdef. It is a `CREATE INDEX` statement that will re-create
// the index. This statement does not contain `CONCURRENTLY`.
// For unique indexes, it does contain `UNIQUE`
type GetIndexDefStatement string

func (i GetIndexDefStatement) ToCreateIndexConcurrently() (string, error) {
	if !idxToConcurrentlyRegex.MatchString(string(i)) {
		return "", fmt.Errorf("%s follows an unexpected structure", i)
	}
	return idxToConcurrentlyRegex.ReplaceAllString(string(i), "${0}CONCURRENTLY "), nil
}

// deferralRegex matches the deferral at the end of the output of pg_get_constraintdef for a primary key or a
// unique constraint. PostgreSQL prints nothing after it, and a column name with these words is inside parentheses.
var deferralRegex = regexp.MustCompile("(?: DEFERRABLE(?: INITIALLY DEFERRED)?)?$")

// Deferral is what the constraint says about being checked later than its statement, with a space before it.
// It is empty for a constraint that cannot be deferred.
func (c IndexConstraint) Deferral() string {
	return deferralRegex.FindString(c.ConstraintDef)
}

type (
	IndexConstraintType string
	RelKind             string

	// IndexConstraint informally represents a constraint that is always 1:1 with an index, i.e.,
	// primary, unique and exclusion constraints. It's easiest to just treat these like a property of the index rather than
	// a separate entity
	IndexConstraint struct {
		Type                  IndexConstraintType
		EscapedConstraintName string
		// ConstraintDef is the output of pg_get_constraintdef, with every nested OR and AND kept
		// nested (keepNestedChains)
		ConstraintDef string
		// CreatesItsIndex is whether PostgreSQL creates the index only with the constraint: it can
		// be neither built before nor attached. That is an EXCLUDE constraint, and a primary key or
		// a unique constraint WITHOUT OVERLAPS.
		CreatesItsIndex bool
		// Description is the comment attached to the constraint (pg_description). Empty means no comment.
		Description string
	}

	Index struct {
		// Name is the name of the index. We don't store the schema because the schema is just the schema of the table.
		// Referencing the name is an anti-pattern because it is not qualified. Use should use GetSchemaQualifiedName instead.
		Name string
		// OwningRelName refers to the owning table or materialized view.
		OwningRelName SchemaQualifiedName
		// OwningRelKind is the relkind of the owning relation.
		OwningRelKind RelKind
		// Columns are the columns the index reads, sorted by name.
		Columns   []IndexColumn
		IsInvalid bool
		IsUnique  bool

		Constraint *IndexConstraint

		// GetIndexDefStmt is the output of pg_get_indexdef, with every nested OR and AND kept
		// nested (keepNestedChains)
		GetIndexDefStmt GetIndexDefStatement

		// Description is the comment attached to the index (pg_description). Empty means no comment.
		// Note: when the index backs a constraint (PRIMARY KEY / UNIQUE), the comment lives on the
		// constraint instead — see IndexConstraint.Description.
		Description string

		// DependsOnFunctions is the list of functions the index's expressions or predicate call.
		// PostgreSQL refuses to drop such a function while the index exists.
		DependsOnFunctions []SchemaQualifiedName
	}
)

const (
	PkIndexConstraintType IndexConstraintType = "p"

	RelKindOrdinaryTable    RelKind = "r"
	RelKindMaterializedView RelKind = "m"
)

func (i Index) GetName() string {
	return i.GetSchemaQualifiedName().GetFQEscapedName()
}

func (i Index) GetSchemaQualifiedName() SchemaQualifiedName {
	return SchemaQualifiedName{
		SchemaName:  i.OwningRelName.SchemaName,
		EscapedName: EscapeIdentifier(i.Name),
	}
}

func (i Index) IsPk() bool {
	return i.Constraint != nil && i.Constraint.Type == PkIndexConstraintType
}

// IndexColumn is a column that an index reads.
type IndexColumn struct {
	Name string
	Read IndexColumnRead
}

// IndexColumnRead is how an index reads a column. A column read in more than one way has the last of them.
type IndexColumnRead string

const (
	// IndexColumnReadIncluded is a column the index only stores (INCLUDE).
	IndexColumnReadIncluded IndexColumnRead = "included"
	// IndexColumnReadKey is a column the index compares.
	IndexColumnReadKey IndexColumnRead = "key"
	// IndexColumnReadExpression is a column that an expression or the predicate of the index names. An
	// expression of the whole row names every column.
	IndexColumnReadExpression IndexColumnRead = "expression"
)

// EnforcesUniqueness reports whether the index refuses rows because of other rows: it is unique, or it
// belongs to an EXCLUDE constraint, whose index PostgreSQL does not mark as unique.
func (i Index) EnforcesUniqueness() bool {
	return i.IsUnique || i.IsCreatedByItsConstraint()
}

// IsCreatedByItsConstraint reports whether PostgreSQL creates the index only with its constraint (see
// IndexConstraint.CreatesItsIndex).
func (i Index) IsCreatedByItsConstraint() bool {
	return i.Constraint != nil && i.Constraint.CreatesItsIndex
}

type CheckConstraint struct {
	Name string
	// KeyColumns are the columns that the constraint applies to
	KeyColumns         []string
	Expression         string
	IsValid            bool
	IsInheritable      bool
	DependsOnFunctions []SchemaQualifiedName
	// Description is the comment attached to the constraint (pg_description). Empty means no comment.
	Description string
}

func (c CheckConstraint) GetName() string {
	return c.Name
}

// NotNullConstraint is the name of the constraint behind the NOT NULL of a table's column. Whether the column
// has one is Column.IsNullable. PostgreSQL has these names from version 18 on.
type NotNullConstraint struct {
	Table  SchemaQualifiedName
	Column string
	// ConstraintName is not escaped. It is unique in its table, not in its schema.
	ConstraintName string
}

// GetName names the column, so that a constraint with another name is still the one of the column.
func (n NotNullConstraint) GetName() string {
	return FQEscapedColumnName(n.Table, n.Column)
}

type ForeignKeyConstraint struct {
	EscapedName   string
	OwningTable   SchemaQualifiedName
	ForeignTable  SchemaQualifiedName
	ConstraintDef string
	IsValid       bool
	// Description is the comment attached to the constraint (pg_description). Empty means no comment.
	Description string
}

func (f ForeignKeyConstraint) GetName() string {
	return f.OwningTable.GetFQEscapedName() + "-" + f.EscapedName
}

type (
	// SequenceOwner represents the owner of a sequence.
	SequenceOwner struct {
		TableName  SchemaQualifiedName
		ColumnName string
	}

	Sequence struct {
		SchemaQualifiedName
		// RoleOwner is the role that owns the sequence. Owner is already used for
		// the sequence's OWNED BY table/column dependency.
		RoleOwner  string
		Owner      *SequenceOwner
		Type       string
		StartValue int64
		Increment  int64
		MaxValue   int64
		MinValue   int64
		CacheSize  int64
		Cycle      bool
		IsUnlogged bool
		// IsIdentity reports that PostgreSQL created the sequence for an identity column. Its
		// lifecycle follows that column: the table's declaration creates and drops it, so only its
		// privileges and its persistence are planned.
		IsIdentity bool
		// Privileges are the sequence's ACL rows (pg_class.relacl), excluding the owner's
		// implicit grants.
		Privileges []Privilege
		// Description is the comment attached to the sequence (pg_description). Empty means no comment.
		Description string
	}
)

// RelationKind is the pg_class.relkind of a relation that another schema object references — by
// row type (a routine's signature) or by reading it (a view or materialized view).
type RelationKind string

const (
	// RelationKindTable is a table. A plan never gets to one that is partitioned.
	RelationKindTable RelationKind = "r"
	// RelationKindView is a view.
	RelationKindView RelationKind = "v"
	// RelationKindMaterializedView is a materialized view.
	RelationKindMaterializedView RelationKind = "m"
)

// RelationDependency is a relation whose row type is referenced by a routine's signature — an
// argument type, the RETURNS type, or a RETURNS TABLE column. PostgreSQL validates those references
// at CREATE time, so the relation (and therefore its row type) must exist first.
type RelationDependency struct {
	SchemaQualifiedName
	Kind RelationKind
}

// RelationColumnDependency is one relation column an object depends on. A SQL-standard body
// (`BEGIN ATOMIC`) resolves its references at CREATE time and PostgreSQL records each one in
// pg_depend with the column's attribute number, so the object has to be dropped before that column
// is altered or dropped, and re-created afterwards.
type RelationColumnDependency struct {
	SchemaQualifiedName
	Column string
}

type Function struct {
	SchemaQualifiedName
	// Owner is the role that owns the function.
	Owner string
	// FunctionDef is the statement required to completely (re)create
	// the function, as returned by `pg_get_functiondef` with every nested OR and AND
	// kept nested (keepNestedChains). It is a CREATE OR REPLACE statement
	FunctionDef string
	// FunctionDefCanonical is FunctionDef rewritten to the fixed point of
	// pg_get_functiondef: the statement PostgreSQL returns when the statement is
	// created and read back. Two functions with the same canonical definition are
	// the same function, and the diff compares this field rather than FunctionDef,
	// because a definition read from pg_get_functiondef is not necessarily its own
	// output: deparsing names an output column a definition left unnamed, so a
	// function created from that text can deparse to a different text than the
	// function it was created from. Without it the differ reports a difference
	// between two databases that hold the same function.
	FunctionDefCanonical string
	// Language is the language of the function. This is relevant in determining if we
	// can track the dependencies of the function (or not)
	Language string
	// ResultType is the function's result type as reported by
	// pg_get_function_result, e.g. `integer`, `SETOF integer` or `TABLE(a integer)`.
	// `CREATE OR REPLACE FUNCTION` cannot change it, so a difference here means
	// the function has to be dropped and re-created rather than replaced. Empty
	// for procedures, which have no result type.
	ResultType string
	// ParameterDefaultCount is the number of input parameters that have a default
	// (pg_proc.pronargdefaults). Only the last parameters can have one, so a smaller
	// count for the same signature means a parameter lost its default.
	// `CREATE OR REPLACE` can add a default and change its value but cannot remove it,
	// so the function then has to be dropped and re-created rather than replaced.
	ParameterDefaultCount int
	DependsOnFunctions    []SchemaQualifiedName
	// DependsOnCompositeTypes is the list of user-defined composite types referenced
	// (by argument, return, or body resolution) by this function. When any of those
	// types' attributes change, this function must be dropped and recreated alongside
	// the type recreation.
	DependsOnCompositeTypes []SchemaQualifiedName
	// Description is the comment attached to the function (pg_description). Empty means no comment.
	Description string
	Privileges  []Privilege
	// DependsOnDomains is the list of domains referenced by the function's signature
	// (argument or return types). The function must be created after those domains exist.
	DependsOnDomains []SchemaQualifiedName
	// DependsOnRelations is the list of relations whose row type is referenced by the
	// function's signature. The function must be created after those relations exist.
	DependsOnRelations []RelationDependency
	// DependsOnRelationColumns is the list of relation columns a SQL-standard body
	// (`BEGIN ATOMIC`) reads. When one of those columns is altered or dropped, the function
	// must be dropped before the change and re-created after it. Empty for string-body SQL
	// functions and plpgsql, whose body references pg_depend does not record.
	DependsOnRelationColumns []RelationColumnDependency
	// StoredRowTypes is the list of tables of whose row type an expression in a SQL-standard body or a
	// parameter default is, such as a parameter of that type. Newer PostgreSQL versions refuse some changes of
	// the table while the function exists. A type that only the signature names is not in it.
	StoredRowTypes []SchemaQualifiedName
}

type Procedure struct {
	SchemaQualifiedName
	// Owner is the role that owns the procedure.
	Owner string
	// Def is the statement required to completely (re)create
	// the procedure, as returned by `pg_get_functiondef` with every nested OR and AND
	// kept nested (keepNestedChains). It is a CREATE OR REPLACE statement.
	Def string
	// DependsOnCompositeTypes — see Function.DependsOnCompositeTypes.
	DependsOnCompositeTypes []SchemaQualifiedName
	// Description is the comment attached to the procedure (pg_description). Empty means no comment.
	Description string
	Privileges  []Privilege
	// DependsOnDomains — see Function.DependsOnDomains.
	DependsOnDomains []SchemaQualifiedName
	// DependsOnRelations — see Function.DependsOnRelations.
	DependsOnRelations []RelationDependency
}

var (
	// triggerToOrReplaceRegex matches the start of the statement
	triggerToOrReplaceRegex = regexp.MustCompile("^CREATE ")
)

// GetTriggerDefStatement is the output of pg_get_triggerdef, with every OR or AND nested in the first
// argument of the same operator kept nested (keepNestedChains). It is a `CREATE TRIGGER` statement that creates the
// trigger with exactly the condition it was read from. This statement does not contain `OR REPLACE`
type GetTriggerDefStatement string

func (g GetTriggerDefStatement) ToCreateOrReplace() (string, error) {
	if !triggerToOrReplaceRegex.MatchString(string(g)) {
		return "", fmt.Errorf("%s follows an unexpected structure", g)
	}
	return triggerToOrReplaceRegex.ReplaceAllString(string(g), "${0}OR REPLACE "), nil
}

// PolicyCmd represents the polcmd value in the pg_policy system catalog.
// See docs for possible values: https://www.postgresql.org/docs/current/catalog-pg-policy.html#CATALOG-PG-POLICY
type PolicyCmd string

const (
	SelectPolicyCmd PolicyCmd = "r"
	InsertPolicyCmd PolicyCmd = "a"
	UpdatePolicyCmd PolicyCmd = "w"
	DeletePolicyCmd PolicyCmd = "d"
	AllPolicyCmd    PolicyCmd = "*"
)

type Policy struct {
	EscapedName     string
	IsPermissive    bool
	AppliesTo       []string
	Cmd             PolicyCmd
	CheckExpression string
	UsingExpression string
	// Columns are the columns that the policy applies to.
	Columns []string
	// Description is the comment attached to the policy (pg_description). Empty means no comment.
	Description string
	// DependsOnFunctions is the list of functions referenced by the policy's USING and WITH CHECK
	// expressions. PostgreSQL resolves those references at CREATE POLICY time, so the table that
	// carries the policy must be created after the functions exist and dropped before they are.
	DependsOnFunctions []SchemaQualifiedName
	// DependsOnRelations is the list of relations referenced by the policy's USING and WITH CHECK
	// expressions, on the same terms as DependsOnFunctions.
	DependsOnRelations []RelationDependency
}

func (p Policy) GetName() string {
	return p.EscapedName
}

type Trigger struct {
	EscapedName string
	OwningTable SchemaQualifiedName
	Function    SchemaQualifiedName
	// GetTriggerDefStmt is the statement required to completely (re)create the trigger; see
	// GetTriggerDefStatement
	GetTriggerDefStmt GetTriggerDefStatement
	IsConstraint      bool
	// Description is the comment attached to the trigger (pg_description). Empty means no comment.
	Description string
	// Enabled is pg_trigger.tgenabled: O (fires in origin and local mode), D (disabled), R (fires in
	// replica mode only) or A (fires always). A created trigger starts as O.
	Enabled string
	// DependsOnFunctions is the list of functions the trigger calls: its own function and the ones
	// its WHEN condition calls. PostgreSQL refuses to drop such a function while the trigger exists.
	DependsOnFunctions []SchemaQualifiedName
}

func (t Trigger) GetName() string {
	return t.OwningTable.GetFQEscapedName() + "-" + t.EscapedName
}

type TableDependency struct {
	SchemaQualifiedName
	// Kind is the dependency's pg_class.relkind. A view or materialized view reads tables, views,
	// and materialized views alike; the kind says which generator owns the dependency's statement.
	Kind RelationKind
	// Columns are the dependency's columns that the view reads. Empty for a non-table dependency,
	// whose columns are not tracked per column.
	Columns []string
}

type View struct {
	SchemaQualifiedName
	// Owner is the role that owns the view.
	Owner string
	// ViewDefinition is the select query that defines the view, as pg_get_viewdef prints it without
	// pretty-printing, with every nested OR and AND kept nested (keepNestedChains).
	ViewDefinition string
	// ViewDefinitionCanonical is ViewDefinition rewritten to the fixed point of
	// pg_get_viewdef: the definition PostgreSQL returns when the view is created
	// from ViewDefinition and read back. Two views with the same canonical
	// definition are the same view, and the diff compares this field rather than
	// ViewDefinition, because a text that is an output of pg_get_viewdef is not
	// necessarily its own output: deparsing names an output column the definition
	// left unnamed, so re-creating a view from that text can change it.
	ViewDefinitionCanonical string
	// Options represents key value map of view options, i.e., pg_class.reloptions.
	Options map[string]string

	// Columns is the view's output columns, in order. A view's definition can be replaced in place
	// (`CREATE OR REPLACE VIEW`) only while these columns are unchanged or extended; a removed,
	// reordered, or retyped column forces the view to be dropped and re-created. The diff compares
	// them to choose between the two.
	Columns []ViewColumn

	// TableDependencies is a list of tables the view depends on.
	TableDependencies []TableDependency
	// DependsOnFunctions is the list of functions the view's definition calls. PostgreSQL records
	// them against the view's rewrite rule and refuses to drop such a function while the view
	// exists, so the view is created after them and dropped before them.
	DependsOnFunctions []SchemaQualifiedName
	// DependsOnCompositeTypes is the list of user-defined composite types the view's definition names or
	// reads an attribute of. The view is created after them.
	DependsOnCompositeTypes []SchemaQualifiedName
	Privileges              []TablePrivilege
	// Description is the comment attached to the view (pg_description). Empty means no comment.
	Description string
}

// ViewColumn is one output column of a view: its name, its type as formatted by
// pg_catalog.format_type, and its comment.
type ViewColumn struct {
	Name string
	Type string
	// Description is the comment attached to the column (pg_description). Empty means no comment.
	Description string
}

type MaterializedView struct {
	SchemaQualifiedName
	// Owner is the role that owns the materialized view.
	Owner string
	// ViewDefinition is the select query that defines the materialized view. See View.ViewDefinition.
	ViewDefinition string
	// ViewDefinitionCanonical is ViewDefinition rewritten to the fixed point of
	// pg_get_viewdef. See View.ViewDefinitionCanonical.
	ViewDefinitionCanonical string
	// IsPopulated reports whether the materialized view holds data (pg_class.relispopulated). A
	// materialized view created WITH NO DATA stays unpopulated until it is refreshed.
	IsPopulated bool
	// Options represents key value map of materialized view options, i.e., pg_class.reloptions.
	Options map[string]string
	// Tablespace is the tablespace where the materialized view is stored. Empty string means default tablespace.
	Tablespace string
	// Columns is the materialized view's output columns, in order. They follow from the definition;
	// the diff reads them for the comments on them.
	Columns []ViewColumn

	// TableDependencies is a list of tables the materialized view depends on.
	TableDependencies []TableDependency
	// DependsOnFunctions is the list of functions the materialized view's definition calls. See
	// View.DependsOnFunctions.
	DependsOnFunctions []SchemaQualifiedName
	// DependsOnCompositeTypes — see View.DependsOnCompositeTypes.
	DependsOnCompositeTypes []SchemaQualifiedName
	// Privileges are the grants on the materialized view.
	Privileges []TablePrivilege
	// Description is the comment attached to the materialized view (pg_description). Empty means no comment.
	Description string
}

type (
	GetSchemaOpt func(*getSchemaOptions)
)

// WithIncludeSchemas filters the schema to only include the given schemas. This unions with any schemas that are already included
// via WithIncludeSchemas. If empty, then all schemas are included.
func WithIncludeSchemas(schemas ...string) GetSchemaOpt {
	return func(o *getSchemaOptions) {
		o.includeSchemas = append(o.includeSchemas, schemas...)
	}
}

// WithExcludeSchemas filters the schema to exclude the given schemas. This unions with any schemas that are already excluded
// via WithExcludeSchemas. If empty, then no schemas are excluded.
func WithExcludeSchemas(schemas ...string) GetSchemaOpt {
	return func(o *getSchemaOptions) {
		o.excludeSchemas = append(o.excludeSchemas, schemas...)
	}
}

type getSchemaOptions struct {
	// includeSchemas is a list of schemas to include in the schema. If empty, then all schemas are included.
	// We could have built a more complex set of options using the nameFilter system (nested unions and intersections);
	// however, I felt it could expose some weird behaviors that we don't want to have to worry about just yet,
	includeSchemas []string
	// excludeSchemas is the exclude analog of includeSchemas.
	excludeSchemas []string
}

// GetSchema fetches the database schema. It is a non-atomic operation.
func GetSchema(ctx context.Context, db queries.DBTX, opts ...GetSchemaOpt) (Schema, error) {
	// To allow backwards compatibility with connections, we will not use concurrency if passed in a db that is not a
	// *sql.DB. This is because not all implementations are thread safe, e.g., pgx.Connection.
	//
	// In the future, we should maybe create options where users can pass in a DB pool (WithPool(db) or WithConnection(db))
	// and we can set concurrency to 1 if the passed in db is not a *sql.DB.
	goroutineRunnerFactory := concurrent.NewSynchronousGoroutineRunner
	// canonicalizerSessions is how many sessions canonicalization may hold at once; 0 means the
	// source is not a pool and its statements must share one session.
	canonicalizerSessions := 0
	if pool, ok := db.(*sql.DB); ok {
		goroutineRunnerFactory = func() concurrent.GoroutineRunner {
			return concurrent.NewGoroutineLimiter(50)
		}
		canonicalizerSessions = canonicalizerMaxSessions
		if max := pool.Stats().MaxOpenConnections; max > 0 && max < canonicalizerSessions {
			canonicalizerSessions = max
		}
		if canonicalizerSessions < 1 {
			canonicalizerSessions = 1
		}
	}

	options := getSchemaOptions{}
	for _, opt := range opts {
		opt(&options)
	}

	nameFilter, err := buildNameFilter(options)
	if err != nil {
		return Schema{}, fmt.Errorf("building name filter: %w", err)
	}

	return (&schemaFetcher{
		q:                      queries.New(db),
		db:                     db,
		goroutineRunnerFactory: goroutineRunnerFactory,
		canonicalizerSessions:  canonicalizerSessions,
		nameFilter:             nameFilter,
	}).getSchema(ctx)
}

func buildNameFilter(options getSchemaOptions) (nameFilter, error) {
	if intersection := intersect(options.includeSchemas, options.excludeSchemas); len(intersection) > 0 {
		return nil, fmt.Errorf("schemas %v are both included and excluded", intersection)
	}

	includeSchemasFilter := buildIncludeSchemasFilter(options.includeSchemas)
	excludeSchemasFilter := buildExcludeSchemasFilter(options.excludeSchemas)
	return andNameFilter(includeSchemasFilter, excludeSchemasFilter), nil
}

func intersect(a, b []string) []string {
	inAByA := make(map[string]bool)
	for _, s := range a {
		inAByA[s] = true
	}
	intersection := make([]string, 0, len(b))
	for _, s := range b {
		if inAByA[s] {
			intersection = append(intersection, s)
		}
	}
	return intersection
}

func buildIncludeSchemasFilter(schemas []string) nameFilter {
	if len(schemas) == 0 {
		return func(name SchemaQualifiedName) bool {
			return true
		}
	}

	var filters []nameFilter
	for _, schema := range schemas {
		filters = append(filters, schemaNameFilter(schema))
	}
	return orNameFilter(filters...)
}

func buildExcludeSchemasFilter(schemas []string) nameFilter {
	if len(schemas) == 0 {
		return func(name SchemaQualifiedName) bool {
			return true
		}
	}

	var filters []nameFilter
	for _, schema := range schemas {
		filters = append(filters, notSchemaNameFilter(schema))
	}
	return andNameFilter(filters...)
}

type (
	schemaFetcher struct {
		q *queries.Queries
		// db is the connection the fetcher was given. It is used to acquire a
		// single connection for canonicalizing view definitions, which needs
		// temporary objects and therefore one session.
		db queries.DBTX
		// goroutineRunnerFactory is a factory function that returns a GoroutineRunner. We need to be able to construct
		// multiple GoroutineRunners to avoid deadlock created by circular dependencies of submitted go routines.
		goroutineRunnerFactory func() concurrent.GoroutineRunner
		// canonicalizerSessions is how many sessions canonicalization may hold at once, decided by
		// GetSchema from the source: 0 means the source is not a pool and its statements must share
		// one session.
		canonicalizerSessions int
		// nameFilter is a filter that determines which schema objects to include in the schema via their
		// schema name and object name.
		//
		// Currently, we don't do any sort of validation to ensure that all dependencies are included, so users might
		// experience unexpected outcomes if they accidentally filter out a dependency of an object they are trying to
		// diff. In the future, we might want to add some sort of validation layer to ensure that all dependencies are included
		// and error out otherwise.
		//
		// The functions used by triggers are an example of dependencies that could be filtered out.
		nameFilter nameFilter
	}
)

func (s *schemaFetcher) getSchema(ctx context.Context) (Schema, error) {
	applyingRole, err := s.q.GetCurrentUser(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("GetCurrentUser: %w", err)
	}
	serverVersionNum, err := s.q.GetServerVersionNum(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("GetServerVersionNum: %w", err)
	}

	goroutineRunner := s.goroutineRunnerFactory()

	namedSchemasFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]NamedSchema, error) {
		return s.fetchNamedSchemas(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting named schemas future: %w", err)
	}

	defaultPrivilegesFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() (fetchedDefaultPrivileges, error) {
		return s.fetchDefaultPrivileges(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting default privileges future: %w", err)
	}

	extensionsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Extension, error) {
		return s.fetchExtensions(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting extensions future: %w", err)
	}

	typePrivilegesFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() (map[string][]Privilege, error) {
		return s.fetchTypePrivileges(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting type privileges future: %w", err)
	}

	enumsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Enum, error) {
		typePrivileges, err := typePrivilegesFuture.Get(ctx)
		if err != nil {
			return nil, fmt.Errorf("getting type privileges: %w", err)
		}
		return s.fetchEnums(ctx, typePrivileges)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting enums future: %w", err)
	}

	compositeTypesFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]CompositeType, error) {
		typePrivileges, err := typePrivilegesFuture.Get(ctx)
		if err != nil {
			return nil, fmt.Errorf("getting type privileges: %w", err)
		}
		return s.fetchCompositeTypes(ctx, typePrivileges)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting composite types future: %w", err)
	}

	domainsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Domain, error) {
		typePrivileges, err := typePrivilegesFuture.Get(ctx)
		if err != nil {
			return nil, fmt.Errorf("getting type privileges: %w", err)
		}
		return s.fetchDomains(ctx, typePrivileges)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting domains future: %w", err)
	}

	tablesFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Table, error) {
		return s.fetchTables(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting tables future: %w", err)
	}

	indexesFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Index, error) {
		return s.fetchIndexes(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting indexes future: %w", err)
	}

	extendedStatisticsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]ExtendedStatistics, error) {
		return s.fetchExtendedStatistics(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting extended statistics future: %w", err)
	}

	unmodelledObjectsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() (fetchedUnmodelledObjects, error) {
		return s.fetchUnmodelledObjects(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting unmodelled objects future: %w", err)
	}

	fkConsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]ForeignKeyConstraint, error) {
		return s.fetchForeignKeyCons(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting foreign key constraints future: %w", err)
	}

	notNullConstraintsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]NotNullConstraint, error) {
		return s.fetchNotNullConstraints(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting not null constraints future: %w", err)
	}

	sequencesFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Sequence, error) {
		return s.fetchSequences(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting sequences future: %w", err)
	}

	functionsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Function, error) {
		return s.fetchFunctions(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting functions future: %w", err)
	}

	proceduresFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Procedure, error) {
		return s.fetchProcedures(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting functions future: %w", err)
	}

	triggersFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]Trigger, error) {
		return s.fetchTriggers(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting triggers future: %w", err)
	}

	viewsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]View, error) {
		return s.fetchViews(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting views future: %w", err)
	}

	materializedViewsFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() ([]MaterializedView, error) {
		return s.fetchMaterializedViews(ctx)
	})
	if err != nil {
		return Schema{}, fmt.Errorf("starting materialized views future: %w", err)
	}

	schemas, err := namedSchemasFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting named schemas: %w", err)
	}

	defaultPrivileges, err := defaultPrivilegesFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting default privileges: %w", err)
	}

	extensions, err := extensionsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting extensions: %w", err)
	}

	enums, err := enumsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting enums: %w", err)
	}

	compositeTypes, err := compositeTypesFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting composite types: %w", err)
	}

	domains, err := domainsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting domains: %w", err)
	}

	tables, err := tablesFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting tables: %w", err)
	}

	indexes, err := indexesFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting indexes: %w", err)
	}

	extendedStatistics, err := extendedStatisticsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting extended statistics: %w", err)
	}

	unmodelled, err := unmodelledObjectsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting unmodelled objects: %w", err)
	}
	for i := range extensions {
		extensions[i].PrecedesDefaultPrivileges = slices.Contains(unmodelled.extensionsBeforeDefaultPrivileges,
			ObjectReference{Kind: ObjectReferenceKindExtension, Name: extensions[i].SchemaQualifiedName})
	}

	fkCons, err := fkConsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting foreign key constraints: %w", err)
	}

	notNullConstraints, err := notNullConstraintsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting not null constraints: %w", err)
	}

	sequences, err := sequencesFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting sequences: %w", err)
	}

	functions, err := functionsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting functions: %w", err)
	}

	procedures, err := proceduresFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting procedures: %w", err)
	}

	triggers, err := triggersFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting triggers: %w", err)
	}

	views, err := viewsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting views: %w", err)
	}

	materializedViews, err := materializedViewsFuture.Get(ctx)
	if err != nil {
		return Schema{}, fmt.Errorf("getting materialized views: %w", err)
	}

	views, materializedViews, err = s.canonicalizeViewDefinitions(ctx, views, materializedViews)
	if err != nil {
		return Schema{}, err
	}

	functions, err = s.canonicalizeFunctionDefinitions(ctx, functions)
	if err != nil {
		return Schema{}, err
	}

	return Schema{
		ApplyingRole:      applyingRole,
		ServerVersionNum:  int(serverVersionNum),
		NamedSchemas:      schemas,
		DefaultPrivileges: defaultPrivileges.planned,

		DefaultPrivilegesOutsideFilter: defaultPrivileges.outsideFilter,

		Extensions:            extensions,
		Enums:                 enums,
		CompositeTypes:        compositeTypes,
		Domains:               domains,
		Tables:                tables,
		Indexes:               indexes,
		ExtendedStatistics:    extendedStatistics,
		ForeignKeyConstraints: fkCons,
		NotNullConstraints:    notNullConstraints,
		Sequences:             sequences,
		Functions:             functions,
		Procedures:            procedures,
		Triggers:              triggers,
		Views:                 views,
		MaterializedViews:     materializedViews,
		UnmodelledObjects:     unmodelled.objects,
	}, nil
}

type fetchedDefaultPrivileges struct {
	planned, outsideFilter []DefaultPrivilege
}

func (s *schemaFetcher) fetchDefaultPrivileges(ctx context.Context) (fetchedDefaultPrivileges, error) {
	rawPrivileges, err := s.q.GetDefaultPrivileges(ctx)
	if err != nil {
		return fetchedDefaultPrivileges{}, fmt.Errorf("GetDefaultPrivileges: %w", err)
	}

	var privileges fetchedDefaultPrivileges
	for _, rawPrivilege := range rawPrivileges {
		objectType, ok := defaultACLObjectTypes[rawPrivilege.ObjectType]
		if !ok {
			return fetchedDefaultPrivileges{}, fmt.Errorf("unknown pg_default_acl object type %q", rawPrivilege.ObjectType)
		}

		privilege := DefaultPrivilege{
			TargetRole: rawPrivilege.TargetRole,
			SchemaName: rawPrivilege.SchemaName,
			ObjectType: objectType,
			Grantee:    rawPrivilege.Grantee,
			Privilege:  rawPrivilege.Privilege,
			Effect:     DefaultPrivilegeGranted,
		}
		switch {
		case rawPrivilege.IsTakenAway:
			privilege.Effect = DefaultPrivilegeTakenAway
		case rawPrivilege.IsGrantable:
			privilege.Effect = DefaultPrivilegeGrantedWithGrantOption
		}

		switch {
		case s.nameFilter(SchemaQualifiedName{SchemaName: privilege.SchemaName, EscapedName: EscapeIdentifier(privilege.SchemaName)}):
			privileges.planned = append(privileges.planned, privilege)
		case privilege.SchemaName == "":
			privileges.outsideFilter = append(privileges.outsideFilter, privilege)
		}
	}

	return privileges, nil
}

func (s *schemaFetcher) fetchNamedSchemas(ctx context.Context) ([]NamedSchema, error) {
	schemaRows, err := s.q.GetSchemas(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetSchemas(): %w", err)
	}

	schemaPrivileges, err := s.fetchSchemaPrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchSchemaPrivileges(): %w", err)
	}
	privilegesBySchema := make(map[string][]SchemaPrivilege)
	for _, p := range schemaPrivileges {
		privilegesBySchema[p.schemaName] = append(privilegesBySchema[p.schemaName], p.privilege)
	}

	var schemas []NamedSchema
	for _, schemaRow := range schemaRows {
		schemas = append(schemas, NamedSchema{
			Name:        schemaRow.SchemaName,
			Description: schemaRow.Description,
			Owner:       schemaRow.Owner,
			Privileges:  privilegesBySchema[schemaRow.SchemaName],
		})
	}

	schemas = filterSliceByName(
		schemas,
		func(s NamedSchema) SchemaQualifiedName {
			return SchemaQualifiedName{
				SchemaName:  s.Name,
				EscapedName: EscapeIdentifier(s.Name),
			}
		},
		s.nameFilter,
	)

	return schemas, nil
}

func (s *schemaFetcher) fetchExtensions(ctx context.Context) ([]Extension, error) {
	rawExtensions, err := s.q.GetExtensions(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetExtensions(): %w", err)
	}

	var extensions []Extension
	for _, e := range rawExtensions {
		extensions = append(extensions, Extension{
			SchemaQualifiedName: SchemaQualifiedName{
				EscapedName: EscapeIdentifier(e.ExtensionName),
				SchemaName:  e.SchemaName,
			},
			Version:     e.ExtensionVersion,
			Description: e.Description,
		})
	}

	extensions = filterSliceByName(
		extensions,
		func(e Extension) SchemaQualifiedName {
			return e.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return extensions, nil
}

func (s *schemaFetcher) fetchTypePrivileges(ctx context.Context) (map[string][]Privilege, error) {
	rawPrivileges, err := s.q.GetTypePrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetTypePrivileges: %w", err)
	}

	privilegesByName := make(map[string][]Privilege)
	for _, rawPrivilege := range rawPrivileges {
		name := buildNameFromUnescaped(rawPrivilege.PaTypeName, rawPrivilege.PaTypeSchemaName)
		isGrantable := false
		if rawPrivilege.IsGrantable != nil {
			if b, ok := rawPrivilege.IsGrantable.(bool); ok {
				isGrantable = b
			}
		}
		privilegesByName[name.GetFQEscapedName()] = append(privilegesByName[name.GetFQEscapedName()], Privilege{
			Grantee:     rawPrivilege.Grantee,
			Privilege:   rawPrivilege.Privilege,
			IsGrantable: isGrantable,
		})
	}
	return privilegesByName, nil
}

func (s *schemaFetcher) fetchEnums(ctx context.Context, privilegesByName map[string][]Privilege) ([]Enum, error) {
	rawEnums, err := s.q.GetEnums(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetEnums: %w", err)
	}

	var enums []Enum
	for _, rawEnum := range rawEnums {
		name := SchemaQualifiedName{
			SchemaName:  rawEnum.EnumSchemaName,
			EscapedName: EscapeIdentifier(rawEnum.EnumName),
		}
		enums = append(enums, Enum{
			SchemaQualifiedName: name,
			Owner:               rawEnum.Owner,
			Labels:              rawEnum.EnumLabels,
			Privileges:          privilegesByName[name.GetFQEscapedName()],
			Description:         rawEnum.Description,
		})
	}

	enums = filterSliceByName(
		enums,
		func(enum Enum) SchemaQualifiedName {
			return enum.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return enums, nil
}

func (s *schemaFetcher) fetchCompositeTypes(ctx context.Context, privilegesByName map[string][]Privilege) ([]CompositeType, error) {
	rawAttrs, err := s.q.GetCompositeTypes(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetCompositeTypes: %w", err)
	}

	type ctWithOid struct {
		typeOid interface{}
		relOid  interface{}
		ct      *CompositeType
	}
	byOid := make(map[interface{}]*CompositeType)
	var ordered []ctWithOid
	for _, row := range rawAttrs {
		ct, ok := byOid[row.TypeOid]
		if !ok {
			name := SchemaQualifiedName{
				SchemaName:  row.TypeSchemaName,
				EscapedName: EscapeIdentifier(row.TypeName),
			}
			ct = &CompositeType{
				SchemaQualifiedName: name,
				Owner:               row.OwnerName,
				Privileges:          privilegesByName[name.GetFQEscapedName()],
				Description:         row.Description,
			}
			byOid[row.TypeOid] = ct
			ordered = append(ordered, ctWithOid{typeOid: row.TypeOid, relOid: row.TypeRelOid, ct: ct})
		}
		// rawAttrs may include a synthetic row with attribute_name = '' for types that
		// have zero attributes (rare but valid for types being constructed). Skip those.
		if row.AttributeName == "" {
			continue
		}
		collation := SchemaQualifiedName{}
		if row.CollationName != "" {
			collation = SchemaQualifiedName{
				EscapedName: EscapeIdentifier(row.CollationName),
				SchemaName:  row.CollationSchemaName,
			}
		}
		ct.Attributes = append(ct.Attributes, CompositeTypeAttribute{
			Name:        row.AttributeName,
			Type:        row.AttributeType,
			Collation:   collation,
			Description: row.AttributeDescription,
		})
	}

	var compositeTypes []CompositeType
	for _, e := range ordered {
		dependsOnTypes, err := s.fetchDependsOnCompositeTypes(ctx, "pg_class", e.relOid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnCompositeTypes(%s): %w", e.relOid, err)
		}
		e.ct.DependsOnCompositeTypes = dependsOnTypes

		// Attribute type dependencies (including a domain used by an attribute) are recorded
		// against the composite type's pg_class entry, exactly like a table column's.
		dependsOnDomains, err := s.fetchDependsOnDomains(ctx, "pg_class", e.relOid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnDomains(%s): %w", e.relOid, err)
		}
		e.ct.DependsOnDomains = dependsOnDomains

		dependsOnRelations, err := s.fetchDependsOnRelations(ctx, "pg_class", e.relOid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnRelations(%s): %w", e.relOid, err)
		}
		e.ct.DependsOnRelations = dependsOnRelations

		if e.ct.TableColumns, err = s.fetchCompositeTypeTableColumns(ctx, e.typeOid); err != nil {
			return nil, err
		}
		if e.ct.AttributeReaders, err = s.fetchAttributeReaders(ctx, e.relOid); err != nil {
			return nil, err
		}
		compositeTypes = append(compositeTypes, *e.ct)
	}

	compositeTypes = filterSliceByName(
		compositeTypes,
		func(ct CompositeType) SchemaQualifiedName {
			return ct.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return compositeTypes, nil
}

func (s *schemaFetcher) fetchCompositeTypeTableColumns(ctx context.Context, typeOid any) ([]TableColumn, error) {
	rows, err := s.q.GetCompositeTypeTableColumns(ctx, typeOid)
	if err != nil {
		return nil, fmt.Errorf("GetCompositeTypeTableColumns(%s): %w", typeOid, err)
	}
	var columns []TableColumn
	for _, row := range rows {
		columns = append(columns, TableColumn{
			Table:  buildNameFromUnescaped(row.TableName, row.TableSchemaName),
			Column: row.ColumnName,
		})
	}
	return columns, nil
}

func (s *schemaFetcher) fetchAttributeReaders(ctx context.Context, typeRelationOid any) ([]AttributeReader, error) {
	rows, err := s.q.GetCompositeTypeAttributeReaders(ctx, typeRelationOid)
	if err != nil {
		return nil, fmt.Errorf("GetCompositeTypeAttributeReaders(%s): %w", typeRelationOid, err)
	}
	var readers []AttributeReader
	for _, row := range rows {
		reader := AttributeReader{Attribute: row.AttributeName, Description: row.Description}
		if row.TableName != "" {
			reader.Table = buildNameFromUnescaped(row.TableName, row.TableSchemaName)
		}
		name := buildNameFromUnescaped(row.ReaderName, row.ReaderSchemaName)
		if row.ReaderKind == string(AttributeReaderKindFunction) {
			name = BuildProcName(row.ReaderName, row.ReaderIdentityArguments, row.ReaderSchemaName)
		}
		if row.ReaderKind != string(AttributeReaderKindOther) && s.nameFilter(name) {
			reader.Kind, reader.Name = AttributeReaderKind(row.ReaderKind), name
		}
		readers = append(readers, reader)
	}
	return readers, nil
}

func (s *schemaFetcher) fetchDomains(ctx context.Context, privilegesByName map[string][]Privilege) ([]Domain, error) {
	rawDomains, err := s.q.GetDomains(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetDomains: %w", err)
	}
	defaultsThatDrawNothing, err := s.fetchDefaultsThatDrawNothing(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchDefaultsThatDrawNothing(): %w", err)
	}

	var domains []Domain
	for _, rawDomain := range rawDomains {
		rawConstraints, err := s.q.GetDomainConstraints(ctx, rawDomain.Oid)
		if err != nil {
			return nil, fmt.Errorf("GetDomainConstraints(%s): %w", rawDomain.Oid, err)
		}

		// The domain's base type and default expression record their dependencies against the
		// pg_type entry, while each CHECK expression records them against its own pg_constraint
		// entry (a function it calls, a domain it names as a `::regtype` constant), so both
		// catalogs must be probed.
		dependsOnFunctions, err := s.fetchDependsOnFunctions(ctx, "pg_type", rawDomain.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnFunctions(%s): %w", rawDomain.Oid, err)
		}
		dependsOnDomains, err := s.fetchDependsOnDomains(ctx, "pg_type", rawDomain.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnDomains(%s): %w", rawDomain.Oid, err)
		}
		dependsOnSequences, err := s.fetchDependsOnSequences(ctx, "pg_type", rawDomain.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnSequences(%s): %w", rawDomain.Oid, err)
		}

		var constraints []DomainConstraint
		for _, rawConstraint := range rawConstraints {
			constraints = append(constraints, DomainConstraint{
				Name: rawConstraint.ConstraintName,
				Def:  keepNestedChains(rawConstraint.ConstraintDef),
			})
			constraintDeps, err := s.fetchDependsOnFunctions(ctx, "pg_constraint", rawConstraint.Oid)
			if err != nil {
				return nil, fmt.Errorf("fetchDependsOnFunctions(%s): %w", rawConstraint.Oid, err)
			}
			dependsOnFunctions = append(dependsOnFunctions, constraintDeps...)
			constraintDomainDeps, err := s.fetchDependsOnDomains(ctx, "pg_constraint", rawConstraint.Oid)
			if err != nil {
				return nil, fmt.Errorf("fetchDependsOnDomains(%s): %w", rawConstraint.Oid, err)
			}
			dependsOnDomains = append(dependsOnDomains, constraintDomainDeps...)
			constraintSequenceDeps, err := s.fetchDependsOnSequences(ctx, "pg_constraint", rawConstraint.Oid)
			if err != nil {
				return nil, fmt.Errorf("fetchDependsOnSequences(%s): %w", rawConstraint.Oid, err)
			}
			dependsOnSequences = append(dependsOnSequences, constraintSequenceDeps...)
		}

		collation := SchemaQualifiedName{}
		if rawDomain.CollationName != "" {
			collation = SchemaQualifiedName{
				EscapedName: EscapeIdentifier(rawDomain.CollationName),
				SchemaName:  rawDomain.CollationSchemaName,
			}
		}

		domains = append(domains, Domain{
			SchemaQualifiedName: SchemaQualifiedName{
				SchemaName:  rawDomain.DomainSchemaName,
				EscapedName: EscapeIdentifier(rawDomain.DomainName),
			},
			Owner:               rawDomain.OwnerName,
			BaseType:            rawDomain.BaseType,
			IsNotNull:           rawDomain.IsNotNull,
			Default:             keepNestedChains(rawDomain.DefaultValue),
			DefaultDrawsNothing: defaultsThatDrawNothing[defaultHolder{oid: fmt.Sprint(rawDomain.Oid)}],
			Collation:           collation,
			Constraints:         constraints,
			DependsOnFunctions:  dedupeSchemaQualifiedNames(dependsOnFunctions),
			DependsOnDomains:    dedupeSchemaQualifiedNames(dependsOnDomains),
			DependsOnSequences:  dedupeSchemaQualifiedNames(dependsOnSequences),
			Description:         rawDomain.Description,
			Privileges: privilegesByName[buildNameFromUnescaped(
				rawDomain.DomainName, rawDomain.DomainSchemaName).GetFQEscapedName()],
		})
	}

	domains = filterSliceByName(
		domains,
		func(d Domain) SchemaQualifiedName {
			return d.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return domains, nil
}

func (s *schemaFetcher) fetchDependsOnDomains(ctx context.Context, systemCatalog string, oid any) ([]SchemaQualifiedName, error) {
	rows, err := s.q.GetDependsOnDomains(ctx, queries.GetDependsOnDomainsParams{
		SystemCatalog: systemCatalog,
		ObjectID:      oid,
	})
	if err != nil {
		return nil, err
	}

	var names []SchemaQualifiedName
	for _, row := range rows {
		names = append(names, SchemaQualifiedName{
			SchemaName:  row.DomainSchemaName,
			EscapedName: EscapeIdentifier(row.DomainName),
		})
	}
	return names, nil
}

func (s *schemaFetcher) fetchDependsOnSequences(ctx context.Context, systemCatalog string, oid any) ([]SchemaQualifiedName, error) {
	rows, err := s.q.GetDependsOnSequences(ctx, queries.GetDependsOnSequencesParams{
		SystemCatalog: systemCatalog,
		ObjectID:      oid,
	})
	if err != nil {
		return nil, err
	}

	var names []SchemaQualifiedName
	for _, row := range rows {
		names = append(names, buildNameFromUnescaped(row.SequenceName, row.SequenceSchemaName))
	}
	return names, nil
}

func dedupeSchemaQualifiedNames(names []SchemaQualifiedName) []SchemaQualifiedName {
	seen := make(map[string]bool, len(names))
	var deduped []SchemaQualifiedName
	for _, n := range names {
		if seen[n.GetName()] {
			continue
		}
		seen[n.GetName()] = true
		deduped = append(deduped, n)
	}
	return deduped
}

func (s *schemaFetcher) fetchDependsOnRelations(ctx context.Context, systemCatalog string, oid any) ([]RelationDependency, error) {
	rows, err := s.q.GetDependsOnRelations(ctx, queries.GetDependsOnRelationsParams{
		SystemCatalog: systemCatalog,
		ObjectID:      oid,
	})
	if err != nil {
		return nil, err
	}

	var relations []RelationDependency
	for _, row := range rows {
		relations = append(relations, RelationDependency{
			SchemaQualifiedName: SchemaQualifiedName{
				SchemaName:  row.RelationSchemaName,
				EscapedName: EscapeIdentifier(row.RelationName),
			},
			Kind: RelationKind(row.RelationKind),
		})
	}
	return relations, nil
}

func (s *schemaFetcher) fetchTables(ctx context.Context) ([]Table, error) {
	rawTables, err := s.q.GetTables(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetTables(): %w", err)
	}

	checkCons, err := s.fetchCheckCons(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchCheckCons(): %w", err)
	}
	checkConsByTable := make(map[string][]CheckConstraint)
	for _, cc := range checkCons {
		checkConsByTable[cc.table.GetFQEscapedName()] = append(checkConsByTable[cc.table.GetFQEscapedName()], cc.checkConstraint)
	}

	policies, err := s.fetchPolicies(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchPolicies(): %w", err)
	}
	policiesByTable := make(map[string][]Policy)
	for _, p := range policies {
		policiesByTable[p.table.GetFQEscapedName()] = append(policiesByTable[p.table.GetFQEscapedName()], p.policy)
	}

	privileges, err := s.fetchPrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchPrivileges(): %w", err)
	}
	privilegesByTable := make(map[string][]TablePrivilege)
	for _, p := range privileges {
		privilegesByTable[p.table.GetFQEscapedName()] = append(privilegesByTable[p.table.GetFQEscapedName()], p.privilege)
	}

	columnPrivileges, err := s.fetchColumnPrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchColumnPrivileges(): %w", err)
	}
	columnPrivilegesByTable := make(map[string][]ColumnPrivilege)
	for _, p := range columnPrivileges {
		columnPrivilegesByTable[p.table.GetFQEscapedName()] = append(columnPrivilegesByTable[p.table.GetFQEscapedName()], p.privilege)
	}

	defaultsThatDrawNothing, err := s.fetchDefaultsThatDrawNothing(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchDefaultsThatDrawNothing(): %w", err)
	}

	goroutineRunner := s.goroutineRunnerFactory()
	var tableFutures []concurrent.Future[Table]
	for _, _rawTable := range rawTables {
		rawTable := _rawTable // Capture loop variables for go routine
		tableFuture, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() (Table, error) {
			return s.buildTable(ctx, rawTable, checkConsByTable, policiesByTable, privilegesByTable, columnPrivilegesByTable, defaultsThatDrawNothing)
		})
		if err != nil {
			return nil, fmt.Errorf("starting table future: %w", err)
		}
		tableFutures = append(tableFutures, tableFuture)
	}
	tables, err := concurrent.GetAll(ctx, tableFutures...)
	if err != nil {
		return nil, fmt.Errorf("getting tables: %w", err)
	}

	tables = filterSliceByName(
		tables,
		func(t Table) SchemaQualifiedName {
			return t.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return tables, nil
}

// defaultHolder is a column of a table, or a domain, which has an empty column name.
type defaultHolder struct{ oid, columnName string }

func (s *schemaFetcher) fetchDefaultsThatDrawNothing(ctx context.Context) (map[defaultHolder]bool, error) {
	rows, err := s.q.GetDefaultsThatDrawNothing(ctx)
	if err != nil {
		return nil, err
	}
	holders := make(map[defaultHolder]bool)
	for _, row := range rows {
		holders[defaultHolder{fmt.Sprint(row.ObjectOid), row.ColumnName}] = true
	}
	return holders, nil
}

func (s *schemaFetcher) buildTable(
	ctx context.Context,
	table queries.GetTablesRow,
	checkConsByTable map[string][]CheckConstraint,
	policiesByTable map[string][]Policy,
	privilegesByTable map[string][]TablePrivilege,
	columnPrivilegesByTable map[string][]ColumnPrivilege,
	defaultsThatDrawNothing map[defaultHolder]bool,
) (Table, error) {
	rawColumns, err := s.q.GetColumnsForTable(ctx, table.Oid)
	if err != nil {
		return Table{}, fmt.Errorf("GetColumnsForTable(%s): %w", table.Oid, err)
	}
	dependsOnDomains, err := s.fetchDependsOnDomains(ctx, "pg_class", table.Oid)
	if err != nil {
		return Table{}, fmt.Errorf("fetchDependsOnDomains(%s): %w", table.Oid, err)
	}
	dependsOnCompositeTypes, err := s.fetchDependsOnCompositeTypes(ctx, "pg_class", table.Oid)
	if err != nil {
		return Table{}, fmt.Errorf("fetchDependsOnCompositeTypes(%s): %w", table.Oid, err)
	}
	var columns []Column
	for _, column := range rawColumns {
		defaultDependsOnFunctions, err := parseJSONFunctionNames(column.DefaultDependsOnFunctions)
		if err != nil {
			return Table{}, fmt.Errorf("parsing the functions the default of column %q calls: %w", column.ColumnName, err)
		}
		// The query returns an empty array for a column that reads none; the model holds nil.
		var generationDependsOnColumns []string
		if len(column.GenerationDependsOnColumns) > 0 {
			generationDependsOnColumns = column.GenerationDependsOnColumns
		}
		collation := SchemaQualifiedName{}
		if len(column.CollationName) > 0 {
			collation = SchemaQualifiedName{
				EscapedName: EscapeIdentifier(column.CollationName),
				SchemaName:  column.CollationSchemaName,
			}
		}

		var identity *ColumnIdentity
		if len(column.IdentityType) > 0 {
			identityType, err := parseColumnIdentityType(column.IdentityType)
			if err != nil {
				return Table{}, fmt.Errorf("reading the identity of column %q: %w", column.ColumnName, err)
			}
			identity = &ColumnIdentity{
				Type:       identityType,
				StartValue: column.StartValue.Int64,
				Increment:  column.IncrementValue.Int64,
				MaxValue:   column.MaxValue.Int64,
				MinValue:   column.MinValue.Int64,
				CacheSize:  column.CacheSize.Int64,
				Cycle:      column.IsCycle.Bool,
			}
		}

		columns = append(columns, Column{
			Name:                      column.ColumnName,
			Type:                      column.ColumnType,
			HasUserDefinedType:        column.HasUserDefinedType,
			Collation:                 collation,
			IsNullable:                !column.IsNotNull,
			HasMissingValOptimization: column.HasMissingValOptimization,
			// If the column has a default value, this will be a SQL string representing that value.
			// Examples:
			//   ''::text
			//   CURRENT_TIMESTAMP
			// If empty, indicates that there is no default value.
			Default:              keepNestedChains(column.DefaultValue),
			GeneratedColumnType:  column.GenerationType,
			GenerationExpression: keepNestedChains(column.GenerationExpression),
			Size:                 int(column.ColumnSize),
			Identity:             identity,
			Description:          column.Description,

			GenerationDependsOnColumns: generationDependsOnColumns,
			DefaultDependsOnFunctions:  defaultDependsOnFunctions,
			DefaultDrawsNothing:        defaultsThatDrawNothing[defaultHolder{fmt.Sprint(table.Oid), column.ColumnName}],
		})
	}

	schemaQualifiedName := SchemaQualifiedName{
		SchemaName:  table.TableSchemaName,
		EscapedName: EscapeIdentifier(table.TableName),
	}
	options, err := relOptionsToMap(table.RelOptions)
	if err != nil {
		return Table{}, fmt.Errorf("table (%q): %w", table.TableName, err)
	}
	// A table without its own storage parameters keeps the zero value so that the schema model
	// compares equal to a table literal that declares none.
	var tableOptions map[string]string
	if len(options) > 0 {
		tableOptions = options
	}
	replicaIdentity, err := buildReplicaIdentity(table.ReplicaIdentity, table.ReplicaIdentityIndexName)
	if err != nil {
		return Table{}, fmt.Errorf("table (%q): %w", table.TableName, err)
	}
	return Table{
		SchemaQualifiedName:     schemaQualifiedName,
		Owner:                   table.Owner,
		Options:                 tableOptions,
		Columns:                 columns,
		DependsOnDomains:        dependsOnDomains,
		DependsOnCompositeTypes: dependsOnCompositeTypes,
		CheckConstraints:        checkConsByTable[schemaQualifiedName.GetFQEscapedName()],
		Policies:                policiesByTable[schemaQualifiedName.GetFQEscapedName()],
		Privileges:              privilegesByTable[schemaQualifiedName.GetFQEscapedName()],
		ColumnPrivileges:        columnPrivilegesByTable[schemaQualifiedName.GetFQEscapedName()],
		IsUnlogged:              table.IsUnlogged,
		ReplicaIdentity:         replicaIdentity,
		IsNamedByPublication:    table.IsNamedByPublication,
		RLSEnabled:              table.RlsEnabled,
		RLSForced:               table.RlsForced,

		IsPartitionedOrPartition: table.IsPartitionedOrPartition,

		Description: table.Description,
	}, nil
}

type checkConstraintAndTable struct {
	checkConstraint CheckConstraint
	table           SchemaQualifiedName
}

// fetchCheckCons fetches the check constraints
func (s *schemaFetcher) fetchCheckCons(ctx context.Context) ([]checkConstraintAndTable, error) {
	rawCheckCons, err := s.q.GetCheckConstraints(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetCheckConstraints: %w", err)
	}

	goroutineRunner := s.goroutineRunnerFactory()
	var ccFutures []concurrent.Future[checkConstraintAndTable]
	for _, _rawCC := range rawCheckCons {
		rawCC := _rawCC // Capture loop variable for go routine
		f, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() (checkConstraintAndTable, error) {
			cc, err := s.buildCheckConstraint(ctx, rawCC)
			if err != nil {
				return checkConstraintAndTable{}, fmt.Errorf("building check constraint: %w", err)
			}
			return checkConstraintAndTable{
				checkConstraint: cc,
				table:           buildNameFromUnescaped(rawCC.TableName, rawCC.TableSchemaName),
			}, nil
		})
		if err != nil {
			return nil, fmt.Errorf("starting check constraint future: %w", err)
		}

		ccFutures = append(ccFutures, f)
	}

	ccs, err := concurrent.GetAll(ctx, ccFutures...)
	if err != nil {
		return nil, fmt.Errorf("getting check constraints: %w", err)
	}

	ccs = filterSliceByName(
		ccs,
		func(cc checkConstraintAndTable) SchemaQualifiedName {
			return SchemaQualifiedName{
				SchemaName:  cc.table.SchemaName,
				EscapedName: EscapeIdentifier(cc.checkConstraint.Name),
			}
		},
		s.nameFilter,
	)

	return ccs, nil
}

func (s *schemaFetcher) buildCheckConstraint(ctx context.Context, cc queries.GetCheckConstraintsRow) (CheckConstraint, error) {
	dependsOnFunctions, err := s.fetchDependsOnFunctions(ctx, "pg_constraint", cc.Oid)
	if err != nil {
		return CheckConstraint{}, fmt.Errorf("fetchDependsOnFunctions(%s): %w", cc.Oid, err)
	}
	return CheckConstraint{
		Name:               cc.ConstraintName,
		KeyColumns:         cc.ColumnNames,
		Expression:         keepNestedChains(cc.ConstraintExpression),
		IsValid:            cc.IsValid,
		IsInheritable:      !cc.IsNotInheritable,
		DependsOnFunctions: dependsOnFunctions,
		Description:        cc.Description,
	}, nil
}

// fetchIndexes fetches the indexes. We fetch all the indexes at once to minimize the number of queries.
func (s *schemaFetcher) fetchIndexes(ctx context.Context) ([]Index, error) {
	rawIndexes, err := s.q.GetIndexes(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetIndexes: %w", err)
	}

	var idxs []Index
	for _, idx := range rawIndexes {
		builtIdx, err := s.buildIndex(idx)
		if err != nil {
			return nil, err
		}
		idxs = append(idxs, builtIdx)
	}

	idxs = filterSliceByName(
		idxs,
		func(idx Index) SchemaQualifiedName {
			return idx.GetSchemaQualifiedName()
		},
		s.nameFilter,
	)

	return idxs, nil
}

func (s *schemaFetcher) buildIndex(rawIndex queries.GetIndexesRow) (Index, error) {
	dependsOnFunctions, err := parseJSONFunctionNames(rawIndex.DependsOnFunctions)
	if err != nil {
		return Index{}, fmt.Errorf("parsing the functions index %q calls: %w", rawIndex.IndexName, err)
	}

	var columns []IndexColumn
	for i, name := range rawIndex.ColumnNames {
		columns = append(columns, IndexColumn{Name: name, Read: IndexColumnRead(rawIndex.ColumnReads[i])})
	}

	var indexConstraint *IndexConstraint
	if rawIndex.ConstraintName != "" {
		indexConstraint = &IndexConstraint{
			Type:                  IndexConstraintType(rawIndex.ConstraintType),
			EscapedConstraintName: EscapeIdentifier(rawIndex.ConstraintName),
			ConstraintDef:         keepNestedChains(rawIndex.ConstraintDef),
			CreatesItsIndex:       rawIndex.ConstraintCreatesItsIndex,
			Description:           rawIndex.ConstraintDescription,
		}
	}

	return Index{
		OwningRelName: SchemaQualifiedName{
			SchemaName:  rawIndex.TableSchemaName,
			EscapedName: EscapeIdentifier(rawIndex.TableName),
		},
		OwningRelKind:   RelKind(rawIndex.OwningTableRelkind),
		Name:            rawIndex.IndexName,
		Columns:         columns,
		GetIndexDefStmt: GetIndexDefStatement(keepNestedChains(rawIndex.DefStmt)),
		IsInvalid:       !rawIndex.IndexIsValid,
		IsUnique:        rawIndex.IndexIsUnique,

		Constraint: indexConstraint,

		Description: rawIndex.Description,

		DependsOnFunctions: dependsOnFunctions,
	}, nil
}

func (s *schemaFetcher) fetchNotNullConstraints(ctx context.Context) ([]NotNullConstraint, error) {
	rows, err := s.q.GetNotNullConstraints(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetNotNullConstraints: %w", err)
	}
	var constraints []NotNullConstraint
	for _, row := range rows {
		constraints = append(constraints, NotNullConstraint{
			Table:          buildNameFromUnescaped(row.TableName, row.TableSchemaName),
			Column:         row.ColumnName,
			ConstraintName: row.ConstraintName,
		})
	}
	return filterSliceByName(
		constraints,
		func(c NotNullConstraint) SchemaQualifiedName {
			return c.Table
		},
		s.nameFilter,
	), nil
}

func (s *schemaFetcher) fetchForeignKeyCons(ctx context.Context) ([]ForeignKeyConstraint, error) {
	rawFkCons, err := s.q.GetForeignKeyConstraints(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetForeignKeyConstraints: %w", err)
	}

	var fkCons []ForeignKeyConstraint
	for _, rawFkCon := range rawFkCons {
		fkCons = append(fkCons, ForeignKeyConstraint{
			EscapedName: EscapeIdentifier(rawFkCon.ConstraintName),
			OwningTable: SchemaQualifiedName{
				SchemaName:  rawFkCon.OwningTableSchemaName,
				EscapedName: EscapeIdentifier(rawFkCon.OwningTableName),
			},
			ForeignTable: SchemaQualifiedName{
				SchemaName:  rawFkCon.ForeignTableSchemaName,
				EscapedName: EscapeIdentifier(rawFkCon.ForeignTableName),
			},
			ConstraintDef: rawFkCon.ConstraintDef,
			IsValid:       rawFkCon.IsValid,
			Description:   rawFkCon.Description,
		})
	}

	fkCons = filterSliceByName(
		fkCons,
		func(fkCon ForeignKeyConstraint) SchemaQualifiedName {
			return SchemaQualifiedName{
				SchemaName:  fkCon.OwningTable.SchemaName,
				EscapedName: fkCon.EscapedName,
			}
		},
		s.nameFilter,
	)

	return fkCons, nil
}

func (s *schemaFetcher) fetchSequences(ctx context.Context) ([]Sequence, error) {
	rawSeqs, err := s.q.GetSequences(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetSequences: %w", err)
	}

	var seqs []Sequence
	for _, rawSeq := range rawSeqs {
		var owner *SequenceOwner
		if len(rawSeq.OwnerColumnName) > 0 {
			owner = &SequenceOwner{
				TableName: SchemaQualifiedName{
					SchemaName:  rawSeq.OwnerSchemaName,
					EscapedName: EscapeIdentifier(rawSeq.OwnerTableName),
				},
				ColumnName: rawSeq.OwnerColumnName,
			}
		}
		privileges, err := parseJSONPrivileges(rawSeq.Privileges)
		if err != nil {
			return nil, fmt.Errorf("parseJSONPrivileges(%s): %w", rawSeq.SequenceName, err)
		}
		seqs = append(seqs, Sequence{
			SchemaQualifiedName: SchemaQualifiedName{
				SchemaName:  rawSeq.SequenceSchemaName,
				EscapedName: EscapeIdentifier(rawSeq.SequenceName),
			},
			RoleOwner:   rawSeq.Owner,
			Owner:       owner,
			Type:        rawSeq.DataType,
			StartValue:  rawSeq.StartValue,
			Increment:   rawSeq.IncrementValue,
			MaxValue:    rawSeq.MaxValue,
			MinValue:    rawSeq.MinValue,
			CacheSize:   rawSeq.CacheSize,
			Cycle:       rawSeq.IsCycle,
			IsUnlogged:  rawSeq.IsUnlogged,
			IsIdentity:  rawSeq.DependencyType == "i",
			Privileges:  privileges,
			Description: rawSeq.Description,
		})
	}

	seqs = filterSliceByName(
		seqs,
		func(seq Sequence) SchemaQualifiedName {
			return SchemaQualifiedName{
				SchemaName:  seq.SchemaName,
				EscapedName: seq.EscapedName,
			}
		},
		s.nameFilter,
	)

	return seqs, nil
}

func (s *schemaFetcher) fetchFunctions(ctx context.Context) ([]Function, error) {
	rawFunctions, err := s.q.GetProcs(ctx, 'f')
	if err != nil {
		return nil, fmt.Errorf("GetProcs: %w", err)
	}

	goroutineRunner := s.goroutineRunnerFactory()
	var functionFutures []concurrent.Future[Function]
	for _, _rawFunction := range rawFunctions {
		rawFunction := _rawFunction // Capture loop variable for go routine
		f, err := concurrent.SubmitFuture(ctx, goroutineRunner, func() (Function, error) {
			return s.buildFunction(ctx, rawFunction)
		})
		if err != nil {
			return nil, fmt.Errorf("starting function future: %w", err)
		}
		functionFutures = append(functionFutures, f)
	}

	functions, err := concurrent.GetAll(ctx, functionFutures...)
	if err != nil {
		return nil, fmt.Errorf("getting functions: %w", err)
	}

	functions = filterSliceByName(
		functions,
		func(function Function) SchemaQualifiedName {
			return function.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return functions, nil
}

func (s *schemaFetcher) buildFunction(ctx context.Context, rawFunction queries.GetProcsRow) (Function, error) {
	dependsOnFunctions, err := s.fetchDependsOnFunctions(ctx, "pg_proc", rawFunction.Oid)
	if err != nil {
		return Function{}, fmt.Errorf("fetchDependsOnFunctions(%s): %w", rawFunction.Oid, err)
	}
	dependsOnTypes, err := s.fetchDependsOnCompositeTypes(ctx, "pg_proc", rawFunction.Oid)
	if err != nil {
		return Function{}, fmt.Errorf("fetchDependsOnCompositeTypes(%s): %w", rawFunction.Oid, err)
	}

	privileges, err := parseJSONPrivileges(rawFunction.Privileges)
	if err != nil {
		return Function{}, fmt.Errorf("parseJSONPrivileges(%s): %w", rawFunction.Oid, err)
	}

	dependsOnDomains, err := s.fetchDependsOnDomains(ctx, "pg_proc", rawFunction.Oid)
	if err != nil {
		return Function{}, fmt.Errorf("fetchDependsOnDomains(%s): %w", rawFunction.Oid, err)
	}

	dependsOnRelations, err := s.fetchDependsOnRelations(ctx, "pg_proc", rawFunction.Oid)
	if err != nil {
		return Function{}, fmt.Errorf("fetchDependsOnRelations(%s): %w", rawFunction.Oid, err)
	}

	dependsOnRelationColumns, err := s.fetchDependsOnRelationColumns(ctx, "pg_proc", rawFunction.Oid)
	if err != nil {
		return Function{}, fmt.Errorf("fetchDependsOnRelationColumns(%s): %w", rawFunction.Oid, err)
	}

	storedRowTypes, err := parseJSONRelationNames(rawFunction.StoredRowTypes)
	if err != nil {
		return Function{}, fmt.Errorf("parsing the row types that %s stores: %w", rawFunction.Oid, err)
	}

	return Function{
		SchemaQualifiedName:      BuildProcName(rawFunction.FuncName, rawFunction.FuncIdentityArguments, rawFunction.FuncSchemaName),
		Owner:                    rawFunction.Owner,
		FunctionDef:              keepNestedChains(rawFunction.FuncDef),
		Language:                 rawFunction.FuncLang,
		ResultType:               rawFunction.FuncResult,
		ParameterDefaultCount:    int(rawFunction.FuncParameterDefaultCount),
		DependsOnFunctions:       dependsOnFunctions,
		Description:              rawFunction.Description,
		DependsOnCompositeTypes:  dependsOnTypes,
		DependsOnDomains:         dependsOnDomains,
		Privileges:               privileges,
		DependsOnRelations:       dependsOnRelations,
		DependsOnRelationColumns: dependsOnRelationColumns,
		StoredRowTypes:           storedRowTypes,
	}, nil
}

// fetchDependsOnRelationColumns returns the relation columns the given object references, one entry
// per (relation, column) pair. Only a SQL-standard body records those references, so the list is
// empty for a string-body SQL function and for plpgsql.
func (s *schemaFetcher) fetchDependsOnRelationColumns(ctx context.Context, systemCatalog string, oid any) ([]RelationColumnDependency, error) {
	rows, err := s.q.GetDependsOnRelationColumns(ctx, queries.GetDependsOnRelationColumnsParams{
		SystemCatalog: systemCatalog,
		ObjectID:      oid,
	})
	if err != nil {
		return nil, err
	}
	var dependsOnColumns []RelationColumnDependency
	for _, row := range rows {
		dependsOnColumns = append(dependsOnColumns, RelationColumnDependency{
			SchemaQualifiedName: buildNameFromUnescaped(row.RelationName, row.RelationSchemaName),
			Column:              row.ColumnName,
		})
	}
	return dependsOnColumns, nil
}

func (s *schemaFetcher) fetchDependsOnFunctions(ctx context.Context, systemCatalog string, oid any) ([]SchemaQualifiedName, error) {
	dependsOnFunctions, err := s.q.GetDependsOnFunctions(ctx, queries.GetDependsOnFunctionsParams{
		SystemCatalog: systemCatalog,
		ObjectID:      oid,
	})
	if err != nil {
		return nil, err
	}

	var functionNames []SchemaQualifiedName
	for _, rawFunction := range dependsOnFunctions {
		functionNames = append(functionNames, BuildProcName(rawFunction.FuncName, rawFunction.FuncIdentityArguments, rawFunction.FuncSchemaName))
	}

	return functionNames, nil
}

func (s *schemaFetcher) fetchDependsOnCompositeTypes(ctx context.Context, systemCatalog string, oid any) ([]SchemaQualifiedName, error) {
	rows, err := s.q.GetDependsOnCompositeTypes(ctx, queries.GetDependsOnCompositeTypesParams{
		SystemCatalog: systemCatalog,
		ObjectID:      oid,
	})
	if err != nil {
		return nil, err
	}

	var names []SchemaQualifiedName
	for _, r := range rows {
		names = append(names, SchemaQualifiedName{
			SchemaName:  r.TypeSchemaName,
			EscapedName: EscapeIdentifier(r.TypeName),
		})
	}
	return names, nil
}

func (s *schemaFetcher) fetchProcedures(ctx context.Context) ([]Procedure, error) {
	rawProcedures, err := s.q.GetProcs(ctx, 'p')
	if err != nil {
		return nil, fmt.Errorf("GetProcs: %w", err)
	}

	var procedures []Procedure
	for _, rawProcedure := range rawProcedures {
		dependsOnTypes, err := s.fetchDependsOnCompositeTypes(ctx, "pg_proc", rawProcedure.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnCompositeTypes(%s): %w", rawProcedure.Oid, err)
		}
		privileges, err := parseJSONPrivileges(rawProcedure.Privileges)
		if err != nil {
			return nil, fmt.Errorf("parseJSONPrivileges(%s): %w", rawProcedure.Oid, err)
		}
		dependsOnDomains, err := s.fetchDependsOnDomains(ctx, "pg_proc", rawProcedure.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnDomains(%s): %w", rawProcedure.Oid, err)
		}
		dependsOnRelations, err := s.fetchDependsOnRelations(ctx, "pg_proc", rawProcedure.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnRelations(%s): %w", rawProcedure.Oid, err)
		}
		p := Procedure{
			SchemaQualifiedName:     BuildProcName(rawProcedure.FuncName, rawProcedure.FuncIdentityArguments, rawProcedure.FuncSchemaName),
			Owner:                   rawProcedure.Owner,
			Def:                     keepNestedChains(rawProcedure.FuncDef),
			Description:             rawProcedure.Description,
			DependsOnCompositeTypes: dependsOnTypes,
			DependsOnDomains:        dependsOnDomains,
			Privileges:              privileges,
			DependsOnRelations:      dependsOnRelations,
		}
		procedures = append(procedures, p)
	}

	procedures = filterSliceByName(
		procedures,
		func(function Procedure) SchemaQualifiedName {
			return function.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return procedures, nil
}

type policyAndTable struct {
	policy Policy
	table  SchemaQualifiedName
}

type privilegeAndTable struct {
	privilege TablePrivilege
	table     SchemaQualifiedName
}

type privilegeAndSchema struct {
	privilege  SchemaPrivilege
	schemaName string
}

func (s *schemaFetcher) fetchSchemaPrivileges(ctx context.Context) ([]privilegeAndSchema, error) {
	rawPrivileges, err := s.q.GetSchemaPrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetSchemaPrivileges: %w", err)
	}

	var privileges []privilegeAndSchema
	for _, rp := range rawPrivileges {
		// Handle the is_grantable field which may be returned as interface{}
		isGrantable := false
		if rp.IsGrantable != nil {
			if b, ok := rp.IsGrantable.(bool); ok {
				isGrantable = b
			}
		}

		privileges = append(privileges, privilegeAndSchema{
			privilege: SchemaPrivilege{
				Grantee:     rp.Grantee,
				Privilege:   rp.Privilege,
				IsGrantable: isGrantable,
			},
			schemaName: rp.SchemaName,
		})
	}

	privileges = filterSliceByName(
		privileges,
		func(p privilegeAndSchema) SchemaQualifiedName {
			return SchemaQualifiedName{
				SchemaName:  p.schemaName,
				EscapedName: EscapeIdentifier(p.schemaName),
			}
		},
		s.nameFilter,
	)

	return privileges, nil
}

type columnPrivilegeAndTable struct {
	privilege ColumnPrivilege
	table     SchemaQualifiedName
}

func (s *schemaFetcher) fetchPolicies(ctx context.Context) ([]policyAndTable, error) {
	rawPolicies, err := s.q.GetPolicies(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetPolicies: %w", err)
	}

	var policies []policyAndTable
	for _, rp := range rawPolicies {
		dependsOnFunctions, err := s.fetchDependsOnFunctions(ctx, "pg_policy", rp.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnFunctions(%s): %w", rp.Oid, err)
		}
		dependsOnRelations, err := s.fetchDependsOnRelations(ctx, "pg_policy", rp.Oid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnRelations(%s): %w", rp.Oid, err)
		}
		// A policy always depends on the table it is attached to (its expressions read that table's
		// columns). That dependency is implied — the policy is emitted with the table — so drop it.
		owningTable := buildNameFromUnescaped(rp.OwningTableName, rp.OwningTableSchemaName)
		var policyRelations []RelationDependency
		for _, relation := range dependsOnRelations {
			if relation.GetName() == owningTable.GetName() {
				continue
			}
			policyRelations = append(policyRelations, relation)
		}
		policies = append(policies, policyAndTable{
			policy: Policy{
				EscapedName:        EscapeIdentifier(rp.PolicyName),
				IsPermissive:       rp.IsPermissive,
				AppliesTo:          rp.AppliesTo,
				Cmd:                PolicyCmd(rp.Cmd),
				CheckExpression:    keepNestedChains(rp.CheckExpression),
				UsingExpression:    keepNestedChains(rp.UsingExpression),
				Columns:            rp.ColumnNames,
				Description:        rp.Description,
				DependsOnFunctions: dependsOnFunctions,
				DependsOnRelations: policyRelations,
			},
			table: owningTable,
		})
	}

	policies = filterSliceByName(
		policies,
		func(p policyAndTable) SchemaQualifiedName {
			return SchemaQualifiedName{
				SchemaName:  p.table.SchemaName,
				EscapedName: p.policy.EscapedName,
			}
		},
		s.nameFilter,
	)

	return policies, nil
}

func (s *schemaFetcher) fetchPrivileges(ctx context.Context) ([]privilegeAndTable, error) {
	rawPrivileges, err := s.q.GetTablePrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetTablePrivileges: %w", err)
	}

	var privileges []privilegeAndTable
	for _, rp := range rawPrivileges {
		// Handle the is_grantable field which may be returned as interface{}
		isGrantable := false
		if rp.IsGrantable != nil {
			if b, ok := rp.IsGrantable.(bool); ok {
				isGrantable = b
			}
		}

		privileges = append(privileges, privilegeAndTable{
			privilege: TablePrivilege{
				Grantee:     rp.Grantee,
				Privilege:   rp.Privilege,
				IsGrantable: isGrantable,
			},
			table: buildNameFromUnescaped(rp.PaTableName, rp.PaTableSchemaName),
		})
	}

	privileges = filterSliceByName(
		privileges,
		func(p privilegeAndTable) SchemaQualifiedName {
			return p.table
		},
		s.nameFilter,
	)

	return privileges, nil
}

func (s *schemaFetcher) fetchColumnPrivileges(ctx context.Context) ([]columnPrivilegeAndTable, error) {
	rawPrivileges, err := s.q.GetColumnPrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetColumnPrivileges: %w", err)
	}

	var privileges []columnPrivilegeAndTable
	for _, rp := range rawPrivileges {
		// Handle the is_grantable field which may be returned as interface{}
		isGrantable := false
		if rp.IsGrantable != nil {
			if b, ok := rp.IsGrantable.(bool); ok {
				isGrantable = b
			}
		}

		privileges = append(privileges, columnPrivilegeAndTable{
			privilege: ColumnPrivilege{
				ColumnName:  rp.PaColumnName,
				Grantee:     rp.Grantee,
				Privilege:   rp.Privilege,
				IsGrantable: isGrantable,
			},
			table: buildNameFromUnescaped(rp.PaTableName, rp.PaTableSchemaName),
		})
	}

	privileges = filterSliceByName(
		privileges,
		func(p columnPrivilegeAndTable) SchemaQualifiedName {
			return p.table
		},
		s.nameFilter,
	)

	return privileges, nil
}

func (s *schemaFetcher) fetchTriggers(ctx context.Context) ([]Trigger, error) {
	rawTriggers, err := s.q.GetTriggers(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetTriggers: %w", err)
	}

	var triggers []Trigger
	for _, rawTrigger := range rawTriggers {
		dependsOnFunctions, err := parseJSONFunctionNames(rawTrigger.DependsOnFunctions)
		if err != nil {
			return nil, fmt.Errorf("parsing the functions trigger %q calls: %w", rawTrigger.TriggerName, err)
		}
		triggers = append(triggers, Trigger{
			EscapedName:       EscapeIdentifier(rawTrigger.TriggerName),
			OwningTable:       buildNameFromUnescaped(rawTrigger.OwningTableName, rawTrigger.OwningTableSchemaName),
			Function:          BuildProcName(rawTrigger.FuncName, rawTrigger.FuncIdentityArguments, rawTrigger.FuncSchemaName),
			GetTriggerDefStmt: GetTriggerDefStatement(keepNestedChains(rawTrigger.TriggerDef)),
			IsConstraint:      rawTrigger.IsConstraint,
			Description:       rawTrigger.Description,
			Enabled:           rawTrigger.Enabled,

			DependsOnFunctions: dependsOnFunctions,
		})
	}

	triggers = filterSliceByName(
		triggers,
		func(trigger Trigger) SchemaQualifiedName {
			return SchemaQualifiedName{
				SchemaName:  trigger.OwningTable.SchemaName,
				EscapedName: trigger.EscapedName,
			}
		},
		s.nameFilter,
	)

	return triggers, nil
}

func (s *schemaFetcher) fetchViews(ctx context.Context) ([]View, error) {
	rawViews, err := s.q.GetViews(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetViews: %w", err)
	}

	privileges, err := s.fetchPrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchPrivileges(): %w", err)
	}
	privilegesByView := make(map[string][]TablePrivilege)
	for _, p := range privileges {
		privilegesByView[p.table.GetFQEscapedName()] = append(privilegesByView[p.table.GetFQEscapedName()], p.privilege)
	}

	var views []View
	for _, v := range rawViews {
		options, err := relOptionsToMap(v.RelOptions)
		if err != nil {
			return nil, fmt.Errorf("view (%q): %w", v.ViewName, err)
		}

		tableDependencies, err := parseJSONTableDependencies(v.TableDependencies)
		if err != nil {
			return nil, fmt.Errorf("parsing schema qualified names JSON: %w", err)
		}

		dependsOnFunctions, err := s.fetchDependsOnFunctions(ctx, "pg_rewrite", v.RuleOid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnFunctions(%s): %w", v.ViewName, err)
		}
		dependsOnCompositeTypes, err := s.fetchDependsOnCompositeTypes(ctx, "pg_rewrite", v.RuleOid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnCompositeTypes(%s): %w", v.ViewName, err)
		}

		schemaQualifiedName := buildNameFromUnescaped(v.ViewName, v.SchemaName)
		views = append(views, View{
			SchemaQualifiedName: schemaQualifiedName,
			Owner:               v.Owner,
			ViewDefinition:      keepNestedChains(v.ViewDefinition),
			Options:             options,
			Columns:             buildViewColumns(v.ColumnNames, v.ColumnTypes, v.ColumnDescriptions),

			TableDependencies:       tableDependencies,
			DependsOnFunctions:      dedupeSchemaQualifiedNames(dependsOnFunctions),
			DependsOnCompositeTypes: dependsOnCompositeTypes,
			Privileges:              privilegesByView[schemaQualifiedName.GetFQEscapedName()],
			Description:             v.Description,
		})
	}

	views = filterSliceByName(
		views,
		func(view View) SchemaQualifiedName {
			return view.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return views, nil
}

// buildViewColumns zips the parallel name and type arrays a view query returns into the ordered
// column list a View carries. Both arrays come from the same attribute query, so they have equal
// length; the shorter one bounds the loop defensively.
func buildViewColumns(names, types, descriptions []string) []ViewColumn {
	n := len(names)
	if len(types) < n {
		n = len(types)
	}
	if len(descriptions) < n {
		n = len(descriptions)
	}
	columns := make([]ViewColumn, 0, n)
	for i := 0; i < n; i++ {
		columns = append(columns, ViewColumn{Name: names[i], Type: types[i], Description: descriptions[i]})
	}
	return columns
}

func (s *schemaFetcher) fetchMaterializedViews(ctx context.Context) ([]MaterializedView, error) {
	rawMaterializedViews, err := s.q.GetMaterializedViews(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetMaterializedViews: %w", err)
	}

	privileges, err := s.fetchPrivileges(ctx)
	if err != nil {
		return nil, fmt.Errorf("fetchPrivileges(): %w", err)
	}
	privilegesByMaterializedView := make(map[string][]TablePrivilege)
	for _, p := range privileges {
		privilegesByMaterializedView[p.table.GetFQEscapedName()] = append(privilegesByMaterializedView[p.table.GetFQEscapedName()], p.privilege)
	}

	var materializedViews []MaterializedView
	for _, mv := range rawMaterializedViews {
		options, err := relOptionsToMap(mv.RelOptions)
		if err != nil {
			return nil, fmt.Errorf("materialized view (%q): %w", mv.ViewName, err)
		}

		tableDependencies, err := parseJSONTableDependencies(mv.TableDependencies)
		if err != nil {
			return nil, fmt.Errorf("parsing schema qualified names JSON: %w", err)
		}

		dependsOnFunctions, err := s.fetchDependsOnFunctions(ctx, "pg_rewrite", mv.RuleOid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnFunctions(%s): %w", mv.ViewName, err)
		}
		dependsOnCompositeTypes, err := s.fetchDependsOnCompositeTypes(ctx, "pg_rewrite", mv.RuleOid)
		if err != nil {
			return nil, fmt.Errorf("fetchDependsOnCompositeTypes(%s): %w", mv.ViewName, err)
		}

		schemaQualifiedName := buildNameFromUnescaped(mv.ViewName, mv.SchemaName)
		materializedViews = append(materializedViews, MaterializedView{
			SchemaQualifiedName: schemaQualifiedName,
			Owner:               mv.Owner,
			ViewDefinition:      keepNestedChains(mv.ViewDefinition),
			IsPopulated:         mv.IsPopulated,
			Options:             options,
			Tablespace:          mv.TablespaceName,
			Columns:             buildViewColumns(mv.ColumnNames, mv.ColumnTypes, mv.ColumnDescriptions),

			TableDependencies:       tableDependencies,
			DependsOnFunctions:      dedupeSchemaQualifiedNames(dependsOnFunctions),
			DependsOnCompositeTypes: dependsOnCompositeTypes,
			Privileges:              privilegesByMaterializedView[schemaQualifiedName.GetFQEscapedName()],
			Description:             mv.Description,
		})
	}

	materializedViews = filterSliceByName(
		materializedViews,
		func(materializedView MaterializedView) SchemaQualifiedName {
			return materializedView.SchemaQualifiedName
		},
		s.nameFilter,
	)

	return materializedViews, nil
}

// canonicalizeViewDefinitions fills ViewDefinitionCanonical for every view and
// materialized view, and leaves ViewDefinition (the text a plan emits) alone.
//
// A definition read from pg_get_viewdef is not necessarily its own output:
// deparsing names an output column that the definition left unnamed, so a view
// created from that text can deparse to a different text than the view it was
// created from. A view is compared by its definition, so without a canonical
// form the differ reports a difference between two databases that hold the same
// view, and validation rebuilds the current schema only to disagree with itself.
//
// The canonical form is obtained by creating the definition as a temporary view
// and reading the definition back: one round trip through the parser and the
// deparser is a fixed point (the second round trip returns the same text).
// Materialized views go through a temporary view for the same reason — a
// materialized view cannot be created in pg_temp.
func (s *schemaFetcher) canonicalizeViewDefinitions(ctx context.Context, views []View, materializedViews []MaterializedView) ([]View, []MaterializedView, error) {
	total := len(views) + len(materializedViews)
	if total == 0 {
		return views, materializedViews, nil
	}

	err := s.canonicalizeOverSessions(ctx, total, func(ctx context.Context, claim func() (int, bool)) error {
		conn, release, err := s.pinnedConnection(ctx)
		if err != nil {
			return err
		}
		defer release()

		// One canonicalizer per session: its counter names the temporary views
		// in that session's own temporary schema, and they are dropped as soon
		// as they have been read.
		canonicalizer := &viewDefinitionCanonicalizer{q: conn}
		for {
			i, ok := claim()
			if !ok {
				return nil
			}
			if i < len(views) {
				if views[i].ViewDefinition == "" {
					continue
				}
				canonical, err := canonicalizer.canonicalize(ctx, views[i].ViewDefinition)
				if err != nil {
					return fmt.Errorf("canonicalizing the definition of view %s: %w", views[i].GetFQEscapedName(), err)
				}
				views[i].ViewDefinitionCanonical = canonical
				continue
			}
			j := i - len(views)
			if materializedViews[j].ViewDefinition == "" {
				continue
			}
			canonical, err := canonicalizer.canonicalize(ctx, materializedViews[j].ViewDefinition)
			if err != nil {
				return fmt.Errorf("canonicalizing the definition of materialized view %s: %w", materializedViews[j].GetFQEscapedName(), err)
			}
			materializedViews[j].ViewDefinitionCanonical = canonical
		}
	})
	if err != nil {
		return nil, nil, err
	}
	return views, materializedViews, nil
}

// canonicalizerMaxSessions is the most sessions a canonicalization uses at
// once. Each session costs one of the pool's connections, and the plan's pools
// hold five.
const canonicalizerMaxSessions = 5

// canonicalizeOverSessions runs work over at most sessions goroutines, each of
// which holds one pinned connection and claims objects from a shared counter
// until none are left. An object's canonical form depends on nothing but its
// own definition, so the order objects are claimed in does not matter.
func (s *schemaFetcher) canonicalizeOverSessions(ctx context.Context, objects int, work func(ctx context.Context, claim func() (int, bool)) error) error {
	sessions := s.canonicalizerSessions
	if sessions < 1 {
		sessions = 1
	}
	if sessions > objects {
		sessions = objects
	}

	g, gctx := errgroup.WithContext(ctx)
	var next atomic.Int64
	for w := 0; w < sessions; w++ {
		g.Go(func() error {
			return work(gctx, func() (int, bool) {
				i := int(next.Add(1)) - 1
				return i, i < objects
			})
		})
	}
	return g.Wait()
}

// pinnedConnection returns a connection that serves one canonicalization
// session. Temporary objects live in a session, so a pool cannot be used for
// them: two statements of one canonicalization could otherwise land on two
// connections.
func (s *schemaFetcher) pinnedConnection(ctx context.Context) (queries.DBTX, func(), error) {
	// The session limit GetSchema decided is also the answer to "is this a pool": 0 means the
	// source is one connection whose statements already share a session.
	if s.canonicalizerSessions == 0 {
		return s.db, func() {}, nil
	}
	pool, ok := s.db.(*sql.DB)
	if !ok {
		return nil, nil, fmt.Errorf("canonicalization needs a session but the source is not a connection pool")
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("acquiring a connection for canonicalization: %w", err)
	}
	return conn, func() { _ = conn.Close() }, nil
}

// viewDefinitionCanonicalizer rewrites view definitions through a temporary view.
type viewDefinitionCanonicalizer struct {
	q       queries.DBTX
	created int
}

// temporaryViewPrefix names the temporary views in pg_temp. They collide with
// nothing (a stored view cannot live in pg_temp) and disappear with the session.
const temporaryViewPrefix = "pg_temp.__pgmp_canonical_"

func (c *viewDefinitionCanonicalizer) canonicalize(ctx context.Context, definition string) (string, error) {
	c.created++
	// PostgreSQL accepts a definition that ends in a semicolon, which is what
	// pg_get_viewdef returns.
	name := fmt.Sprintf("%s%d", temporaryViewPrefix, c.created)

	if _, err := c.q.ExecContext(ctx, fmt.Sprintf("CREATE TEMP VIEW %s AS %s", name, definition)); err != nil {
		return "", fmt.Errorf("creating a temporary view from the definition: %w", err)
	}

	var canonical string
	if err := c.q.QueryRowContext(ctx, fmt.Sprintf("SELECT pg_catalog.pg_get_viewdef(%s::regclass, true)", EscapeLiteral(name))).Scan(&canonical); err != nil {
		return "", fmt.Errorf("reading the definition back: %w", err)
	}

	if _, err := c.q.ExecContext(ctx, "DROP VIEW "+name); err != nil {
		return "", fmt.Errorf("dropping the temporary view: %w", err)
	}
	return canonical, nil
}

// canonicalizeFunctionDefinitions fills FunctionDefCanonical for every function and leaves
// FunctionDef (the statement a plan emits) alone.
//
// A definition read from pg_get_functiondef is not necessarily its own output: deparsing names an
// output column that a SQL-standard body (`BEGIN ATOMIC`) left unnamed, so a function created from
// that text can deparse to a different text than the function it was created from. A function is
// compared by its definition, so without a canonical form the differ reports a difference between
// two databases that hold the same function, and validation rebuilds the current schema only to
// disagree with itself.
//
// The canonical form is obtained by creating the definition as a temporary function and reading the
// definition back: one round trip through the parser and the deparser is a fixed point. The
// temporary function keeps the routine's name and only changes its schema, because a SQL-standard
// body can qualify its own parameters with that name (session_state.p_session_id), and renaming the
// routine would break that reference.
func (s *schemaFetcher) canonicalizeFunctionDefinitions(ctx context.Context, functions []Function) ([]Function, error) {
	if len(functions) == 0 {
		return functions, nil
	}

	err := s.canonicalizeOverSessions(ctx, len(functions), func(ctx context.Context, claim func() (int, bool)) error {
		conn, release, err := s.pinnedConnection(ctx)
		if err != nil {
			return err
		}
		defer release()

		// Creating the temporary function must not require the reading role to see every object a
		// body names. The deparser runs on the parse tree regardless of the check, so turning it off
		// changes nothing about the canonical text.
		if _, err := conn.ExecContext(ctx, "SET SESSION check_function_bodies = off"); err != nil {
			return fmt.Errorf("disabling check_function_bodies for canonicalization: %w", err)
		}
		if s.canonicalizerSessions > 0 {
			// The connection returns to the pool with its session state, so restore the default
			// before releasing it; the caller's later statements must validate function bodies.
			defer func() {
				_, _ = conn.ExecContext(context.WithoutCancel(ctx), "RESET check_function_bodies")
			}()
		}

		canonicalizer := &functionDefinitionCanonicalizer{q: conn}
		for {
			i, ok := claim()
			if !ok {
				return nil
			}
			if functions[i].FunctionDef == "" {
				continue
			}
			canonical, err := canonicalizer.canonicalize(ctx, functions[i].FunctionDef)
			if err != nil {
				return fmt.Errorf("canonicalizing the definition of function %s: %w", functions[i].GetFQEscapedName(), err)
			}
			functions[i].FunctionDefCanonical = canonical
		}
	})
	if err != nil {
		return nil, err
	}
	return functions, nil
}

// functionDefinitionCanonicalizer rewrites function definitions through a temporary function.
type functionDefinitionCanonicalizer struct {
	q queries.DBTX
}

func (c *functionDefinitionCanonicalizer) canonicalize(ctx context.Context, definition string) (string, error) {
	originalQualifiedName, temporaryDefinition, err := swapFunctionSchemaToTemp(definition)
	if err != nil {
		return "", err
	}

	if _, err := c.q.ExecContext(ctx, temporaryDefinition); err != nil {
		return "", fmt.Errorf("creating a temporary function from the definition: %w", err)
	}

	// The temporary function is the only one in the session's temporary schema, so it can be found
	// without repeating its (possibly quoted) name.
	var canonical, dropStatement string
	if err := c.q.QueryRowContext(ctx,
		"SELECT pg_catalog.pg_get_functiondef(proc.oid), pg_catalog.format('DROP FUNCTION %s', proc.oid::pg_catalog.regprocedure) "+
			"FROM pg_catalog.pg_proc AS proc "+
			"WHERE proc.pronamespace = pg_catalog.pg_my_temp_schema()").Scan(&canonical, &dropStatement); err != nil {
		return "", fmt.Errorf("reading the definition back: %w", err)
	}
	if _, err := c.q.ExecContext(ctx, dropStatement); err != nil {
		return "", fmt.Errorf("dropping the temporary function: %w", err)
	}

	// The canonical form names the temporary function; put the original name back so the field reads
	// as the function it describes.
	rest := canonical[len("CREATE OR REPLACE FUNCTION "):]
	open := strings.IndexByte(rest, '(')
	if open < 0 {
		return "", fmt.Errorf("canonical definition has no argument list")
	}
	return "CREATE OR REPLACE FUNCTION " + originalQualifiedName + rest[open:], nil
}

// swapFunctionSchemaToTemp rewrites the schema qualifier of a routine definition to pg_temp, keeping
// the routine's name, and returns the original qualified name so it can be restored afterwards.
func swapFunctionSchemaToTemp(definition string) (originalQualifiedName, rewritten string, err error) {
	const prefix = "CREATE OR REPLACE FUNCTION "
	if !strings.HasPrefix(definition, prefix) {
		return "", "", fmt.Errorf("definition does not start with %q", prefix)
	}
	rest := definition[len(prefix):]
	open := strings.IndexByte(rest, '(')
	if open < 0 {
		return "", "", fmt.Errorf("definition has no argument list")
	}
	qualifiedName := rest[:open]
	name := qualifiedName[lastTopLevelDot(qualifiedName)+1:]
	return qualifiedName, prefix + "pg_temp." + name + rest[open:], nil
}

// lastTopLevelDot returns the index of the last '.' in a schema-qualified, possibly quoted name that
// is not inside double quotes, or -1 when the name has no schema qualifier.
func lastTopLevelDot(qualifiedName string) int {
	last, inQuotes := -1, false
	for i := 0; i < len(qualifiedName); i++ {
		switch qualifiedName[i] {
		case '"':
			inQuotes = !inQuotes
		case '.':
			if !inQuotes {
				last = i
			}
		}
	}
	return last
}

// parseViewJSONTableDependencies takes an slice of JSON values with schema,
// `schema: string; table: string, columns: []string` and unmarshals them into a go struct.
func parseJSONTableDependencies(vals []string) ([]TableDependency, error) {
	var out []TableDependency
	for _, v := range vals {
		var s struct {
			Schema  string   `json:"schema"`
			Name    string   `json:"name"`
			Kind    string   `json:"kind"`
			Columns []string `json:"columns"`
		}
		if err := json.Unmarshal([]byte(v), &s); err != nil {
			return nil, fmt.Errorf("json.Unmarshal(%q, SchemaQualifiedName): %w", string(v), err)
		}
		out = append(out, TableDependency{
			SchemaQualifiedName: buildNameFromUnescaped(s.Name, s.Schema),
			Kind:                RelationKind(s.Kind),
			Columns:             s.Columns,
		})
	}
	return out, nil
}

func parseJSONPrivileges(vals []string) ([]Privilege, error) {
	var out []Privilege
	for _, v := range vals {
		var p struct {
			Grantee     string `json:"grantee"`
			Privilege   string `json:"privilege"`
			IsGrantable bool   `json:"is_grantable"`
		}
		if err := json.Unmarshal([]byte(v), &p); err != nil {
			return nil, fmt.Errorf("json.Unmarshal(%q, Privilege): %w", string(v), err)
		}
		out = append(out, Privilege{
			Grantee:     p.Grantee,
			Privilege:   p.Privilege,
			IsGrantable: p.IsGrantable,
		})
	}
	return out, nil
}

// parseJSONFunctionNames parses the JSON objects of schema, name and identity arguments a query
// returns for the functions an object depends on, sorted and without duplicates.
func parseJSONRelationNames(vals []string) ([]SchemaQualifiedName, error) {
	var out []SchemaQualifiedName
	for _, v := range vals {
		var r struct {
			Schema string `json:"schema"`
			Name   string `json:"name"`
		}
		if err := json.Unmarshal([]byte(v), &r); err != nil {
			return nil, fmt.Errorf("json.Unmarshal(%q, relation name): %w", v, err)
		}
		out = append(out, buildNameFromUnescaped(r.Name, r.Schema))
	}
	return out, nil
}

func parseJSONFunctionNames(vals []string) ([]SchemaQualifiedName, error) {
	var out []SchemaQualifiedName
	for _, v := range vals {
		var f struct {
			Schema            string `json:"schema"`
			Name              string `json:"name"`
			IdentityArguments string `json:"identity_arguments"`
		}
		if err := json.Unmarshal([]byte(v), &f); err != nil {
			return nil, fmt.Errorf("json.Unmarshal(%q, function name): %w", v, err)
		}
		out = append(out, BuildProcName(f.Name, f.IdentityArguments, f.Schema))
	}
	if len(out) == 0 {
		return nil, nil
	}
	return sortSchemaObjectsByName(dedupeSchemaQualifiedNames(out)), nil
}

// BuildProcName builds the schema qualified name for a proc (function, procedure), i.e., anything
// identified by a name AND its arguments, from its unescaped name and its
// pg_get_function_identity_arguments.
func BuildProcName(name, identityArguments, schemaName string) SchemaQualifiedName {
	return SchemaQualifiedName{
		SchemaName:  schemaName,
		EscapedName: fmt.Sprintf("%s(%s)", EscapeIdentifier(name), identityArguments),
	}
}

func buildNameFromUnescaped(unescapedName, schemaName string) SchemaQualifiedName {
	return SchemaQualifiedName{
		EscapedName: EscapeIdentifier(unescapedName),
		SchemaName:  schemaName,
	}
}

// FQEscapedColumnName builds a fully-qualified escape column name
func FQEscapedColumnName(table SchemaQualifiedName, columnName string) string {
	return fmt.Sprintf("%s.%s", table.GetFQEscapedName(), EscapeIdentifier(columnName))
}

func EscapeIdentifier(name string) string {
	return pgx.Identifier{name}.Sanitize()
}

// EscapeLiteral returns a safely escaped SQL string literal, enclosed in single
// quotes. Single quotes within the value are doubled per the SQL standard, and
// null bytes are stripped as they are not valid in PostgreSQL string literals.
func EscapeLiteral(val string) string {
	val = strings.ReplaceAll(val, string([]byte{0}), "")
	return "'" + strings.ReplaceAll(val, "'", "''") + "'"
}

// relOptionsToMap converts pg_catalog.pg_class.reloptions to a map.
func relOptionsToMap(vals []string) (map[string]string, error) {
	out := make(map[string]string)
	for i, v := range vals {
		kv := strings.SplitN(v, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("val[%d] (%q): expected 2 values when splitting by \"=\" but found %d", i, v, len(kv))
		}
		out[kv[0]] = kv[1]
	}
	return out, nil
}
