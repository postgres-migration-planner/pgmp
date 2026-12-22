package diff

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/stretchr/testify/assert"
)

func TestAssertMigratedSchemaMatchesTarget(t *testing.T) {
	name := schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""}
	domain := schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"amount\""}
	id := schema.Column{Name: "id", Type: "integer", Size: 4}
	total := schema.Column{Name: "total", Type: "integer", Size: 4, Default: "1"}
	withTable := func(table schema.Table) schema.Schema {
		table.SchemaQualifiedName = name
		return schema.Schema{Tables: []schema.Table{table}}
	}
	retyped := id
	retyped.Size = 8
	totalAddedToRows := total
	totalAddedToRows.HasMissingValOptimization = true

	for _, tc := range []struct {
		name             string
		migrated, target schema.Table
		wantErrContains  string
	}{
		{
			name:     "the same table",
			migrated: schema.Table{Columns: []schema.Column{id, total}},
			target:   schema.Table{Columns: []schema.Column{id, total}},
		},
		{
			name:            "a difference the generator plans",
			migrated:        schema.Table{Columns: []schema.Column{id}},
			target:          schema.Table{Columns: []schema.Column{id, total}},
			wantErrContains: `Tables["public"."foobar"].Columns[total]: migrated has none, target`,
		},
		{
			name:            "a difference the generator has no statement for",
			migrated:        schema.Table{Columns: []schema.Column{id}},
			target:          schema.Table{Columns: []schema.Column{id}, DependsOnDomains: []schema.SchemaQualifiedName{domain}},
			wantErrContains: `Tables["public"."foobar"].DependsOnDomains["public"."amount"]: migrated has none, target`,
		},
		{
			name:            "a property of a column the generator has no statement for",
			migrated:        schema.Table{Columns: []schema.Column{id, total}},
			target:          schema.Table{Columns: []schema.Column{retyped, total}},
			wantErrContains: "the migrated schema differs from the target schema:\nTables[\"public\".\"foobar\"].Columns[id].Size: migrated 4, target 8",
		},
		{
			name:     "another column order, which plans ignore",
			migrated: schema.Table{Columns: []schema.Column{total, id}},
			target:   schema.Table{Columns: []schema.Column{id, total}},
		},
		{
			name:     "a default stored apart from the rows it was added to",
			migrated: schema.Table{Columns: []schema.Column{id, totalAddedToRows}},
			target:   schema.Table{Columns: []schema.Column{id, total}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := assertMigratedSchemaMatchesTarget(withTable(tc.migrated), withTable(tc.target),
				&planOptions{ignoreChangesToColOrder: true})
			if tc.wantErrContains == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tc.wantErrContains)
		})
	}
}
