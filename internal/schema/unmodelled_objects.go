package schema

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/postgres-migration-planner/pgmp/internal/queries"
)

// UnmodelledObject is an object, or a property of one, that the database holds and no other field of
// Schema does. It is read so that a difference in it has a name: no statement is ever planned for it.
type UnmodelledObject struct {
	// Name says what it is and where, e.g. `rule "r" on table "public"."t"` or
	// `storage of column "c" of table "public"."t"`.
	Name string
	// Definition is everything about the object that can differ, as JSON. It is for comparing: it can
	// hold a hash of credentials, so it is never printed.
	Definition string
	// PartOf is the modelled object that takes this one along when it is dropped, and that starts
	// without it when it is created. Nil for an object that stands on its own.
	PartOf *ObjectReference
	// ComesWithPartOf is whether creating PartOf brings this one along: the privileges that the
	// default privileges of the database give an object of an extension.
	ComesWithPartOf bool
	// DependsOn are the objects this one uses. PostgreSQL refuses to drop them while it exists.
	DependsOn []ObjectReference
}

func (u UnmodelledObject) GetName() string {
	return u.Name
}

// ObjectReferenceKind is the kind of object an ObjectReference names.
type ObjectReferenceKind string

const (
	// ObjectReferenceKindRelation is a table, view, materialized view, index or sequence: they share
	// one namespace.
	ObjectReferenceKindRelation ObjectReferenceKind = "relation"
	ObjectReferenceKindColumn   ObjectReferenceKind = "column"
	// ObjectReferenceKindColumnStorage is how a column's values are stored, which a change of the
	// column's type sets back to what the new type has.
	ObjectReferenceKindColumnStorage ObjectReferenceKind = "column_storage"
	// ObjectReferenceKindConstraint is a constraint of a table.
	ObjectReferenceKindConstraint ObjectReferenceKind = "constraint"
	// ObjectReferenceKindFunction is a function or a procedure.
	ObjectReferenceKindFunction ObjectReferenceKind = "function"
	// ObjectReferenceKindType is an enum, a composite type or a domain.
	ObjectReferenceKindType             ObjectReferenceKind = "type"
	ObjectReferenceKindDomainConstraint ObjectReferenceKind = "domain_constraint"
	ObjectReferenceKindSchema           ObjectReferenceKind = "schema"
	ObjectReferenceKindExtension        ObjectReferenceKind = "extension"
)

// ObjectReference names a modelled object. It is comparable, so that a set of them can be a map.
type ObjectReference struct {
	Kind ObjectReferenceKind
	// Name is the object's own name, or the name of the object that holds it when Part is set. A
	// schema has no SchemaName.
	Name SchemaQualifiedName
	// EscapedPart is the name of a column or constraint inside the named object.
	EscapedPart string
}

func (r ObjectReference) String() string {
	name := r.Name.GetFQEscapedName()
	if r.Name.SchemaName == "" {
		name = r.Name.EscapedName
	}
	switch r.Kind {
	case ObjectReferenceKindColumnStorage:
		return fmt.Sprintf("column %s of %s", r.EscapedPart, name)
	case ObjectReferenceKindColumn, ObjectReferenceKindConstraint:
		return fmt.Sprintf("%s %s of %s", r.Kind, r.EscapedPart, name)
	case ObjectReferenceKindDomainConstraint:
		return fmt.Sprintf("constraint %s of %s", r.EscapedPart, name)
	case ObjectReferenceKindRelation:
		return name
	case ObjectReferenceKindExtension:
		return fmt.Sprintf("extension %s", r.Name.EscapedName)
	default:
		return fmt.Sprintf("%s %s", r.Kind, name)
	}
}

func (s *schemaFetcher) fetchUnmodelledObjects(ctx context.Context) ([]UnmodelledObject, error) {
	conn, release, err := s.pinnedConnection(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	// The planner takes the query's many branches for an expensive one and compiles them, which
	// takes ten times as long as running them.
	var jit string
	if err := conn.QueryRowContext(ctx, "SELECT pg_catalog.current_setting('jit')").Scan(&jit); err != nil {
		return nil, fmt.Errorf("reading the jit setting: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "SET SESSION jit = off"); err != nil {
		return nil, fmt.Errorf("turning jit off: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), "SET SESSION jit = "+EscapeLiteral(jit))
	}()

	rows, err := queries.New(conn).GetUnmodelledObjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("GetUnmodelledObjects: %w", err)
	}

	var objects []UnmodelledObject
	for _, row := range rows {
		// An object of the database rather than of a schema has an empty schema name: it is read
		// unless the read is limited to given schemas.
		if !s.nameFilter(SchemaQualifiedName{SchemaName: row.SchemaName}) {
			continue
		}
		object := UnmodelledObject{Name: row.ObjectName, Definition: row.Definition}
		if row.PartOf != "" {
			reference, comesWithIt, err := parseJSONObjectReference(row.PartOf)
			if err != nil {
				return nil, fmt.Errorf("parsing what %s is part of: %w", row.ObjectName, err)
			}
			object.PartOf = &reference
			object.ComesWithPartOf = comesWithIt
		}
		for _, val := range row.DependsOn {
			reference, _, err := parseJSONObjectReference(val)
			if err != nil {
				return nil, fmt.Errorf("parsing what %s uses: %w", row.ObjectName, err)
			}
			object.DependsOn = append(object.DependsOn, reference)
		}
		objects = append(objects, object)
	}
	return objects, nil
}

// parseJSONObjectReference also returns whether creating the object brings along what refers to it.
func parseJSONObjectReference(val string) (ObjectReference, bool, error) {
	var r struct {
		Kind              ObjectReferenceKind `json:"kind"`
		Schema            string              `json:"schema"`
		Name              string              `json:"name"`
		IdentityArguments string              `json:"identity_arguments"`
		Part              string              `json:"part"`
		ComesWithIt       bool                `json:"comes_with_it"`
	}
	if err := json.Unmarshal([]byte(val), &r); err != nil {
		return ObjectReference{}, false, fmt.Errorf("json.Unmarshal(%q, object reference): %w", val, err)
	}
	name := buildNameFromUnescaped(r.Name, r.Schema)
	if r.Kind == ObjectReferenceKindFunction {
		name = BuildProcName(r.Name, r.IdentityArguments, r.Schema)
	}
	reference := ObjectReference{Kind: r.Kind, Name: name}
	if r.Part != "" {
		reference.EscapedPart = EscapeIdentifier(r.Part)
	}
	return reference, r.ComesWithIt, nil
}
