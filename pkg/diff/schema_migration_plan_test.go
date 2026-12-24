package diff

import (
	"testing"

	"github.com/kr/pretty"
	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type schemaMigrationPlanTestCase struct {
	name                    string
	oldSchema               schema.Schema
	newSchema               schema.Schema
	expectedStatements      []Statement
	expectedDiffErrIs       error
	expectedDiffErrContains string
}

// schemaMigrationPlanTestCases -- these test cases assert the exact migration plan that is expected
// to be generated when migrating from the oldSchema to the newSchema.
//
// Most test cases should be added to internal/migration_acceptance_tests (acceptance
// tests) instead of here.
//
// The acceptance tests actually fetch the old/new schemas; run the migration; and validate the migration
// updates the old schema to be equivalent to the new schema. However, they do not assert any DDL; they have
// no expectation on how the migration should be done.
//
// The tests added here should just cover niche cases where you want to assert HOW the migration should be done (e.g.,
// adding an index concurrently) AND the schema cannot be derived via DDL, e.g., an invalid index.
var (
	defaultCollation = schema.SchemaQualifiedName{
		EscapedName: `"default"`,
		SchemaName:  "pg_catalog",
	}

	schemaMigrationPlanTestCases = []schemaMigrationPlanTestCase{
		{
			name: "Invalid index re-created",
			oldSchema: schema.Schema{
				Tables: []schema.Table{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "foo", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
							{Name: "bar", Type: "timestamp without time zone", IsNullable: true, Default: "CURRENT_TIMESTAMP"},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
					},
				},
				Indexes: []schema.Index{
					{
						OwningRelName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Name:          "some_idx", Columns: keyColumns("foo", "bar"),
						GetIndexDefStmt: "CREATE INDEX some_idx ON public.foobar USING btree (foo, bar)",
						IsUnique:        true, IsInvalid: true,
					},
				},
			},
			newSchema: schema.Schema{
				Tables: []schema.Table{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "foo", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
							{Name: "bar", Type: "timestamp without time zone", IsNullable: true, Default: "CURRENT_TIMESTAMP"},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
					},
				},
				Indexes: []schema.Index{

					{
						OwningRelName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Name:          "some_idx", Columns: keyColumns("foo", "bar"),
						GetIndexDefStmt: "CREATE INDEX some_idx ON public.foobar USING btree (foo, bar)",
						IsUnique:        true,
					},
				},
			},
			expectedStatements: []Statement{
				keepsStoredData(Statement{
					DDL:         "ALTER INDEX \"public\".\"some_idx\" RENAME TO \"pgmp_tmpidx_some_idx_AAECAwQFRgeICQoLDA0ODw\"",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
				keepsStoredData(Statement{
					DDL:         "CREATE INDEX CONCURRENTLY some_idx ON public.foobar USING btree (foo, bar)",
					Timeout:     statementTimeoutConcurrentIndexBuild,
					LockTimeout: lockTimeoutDefault,
					Hazards:     []MigrationHazard{buildIndexBuildHazard()},
				}),
				keepsStoredData(Statement{
					DDL:         "DROP INDEX CONCURRENTLY \"public\".\"pgmp_tmpidx_some_idx_AAECAwQFRgeICQoLDA0ODw\"",
					Timeout:     statementTimeoutConcurrentIndexDrop,
					LockTimeout: lockTimeoutDefault,
					Hazards:     []MigrationHazard{buildIndexDroppedQueryPerfHazard()},
				}),
			},
		},
		{
			name: "Fails on duplicate column in old schema",
			oldSchema: schema.Schema{
				Tables: []schema.Table{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "id", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
					},
				},
			},
			newSchema: schema.Schema{
				Tables: []schema.Table{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "something", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
					},
				},
			},
			expectedStatements: nil,
			expectedDiffErrIs:  errDuplicateIdentifier,
		},
		{
			name: "Partitioned index loop is refused with the partitioned tables",
			oldSchema: schema.Schema{
				Tables: []schema.Table{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "foo", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
							{Name: "bar", Type: "timestamp without time zone", IsNullable: true, Default: "CURRENT_TIMESTAMP"},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
						PartitionKeyDef:  "LIST(foo)",
					},
					{
						ParentTable:         &schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar_1\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "foo", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
							{Name: "bar", Type: "timestamp without time zone", IsNullable: true, Default: "CURRENT_TIMESTAMP"},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
						ForValues:        "FOR VALUES IN ('some_val')",
					},
				},
				Indexes: []schema.Index{
					// foobar indexes
					{
						OwningRelName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						// This index points to its child, which is wrong, but induces a loop
						Name: "some_idx", Columns: keyColumns("foo", "bar"),
						ParentIdx:       &schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar_1_some_idx\""},
						GetIndexDefStmt: "CREATE INDEX some_idx ON ONLY public.foobar USING btree (foo, bar)",
					},
					// foobar_1 indexes
					{
						OwningRelName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar_1\""},
						Name:          "foobar_1_some_idx", Columns: keyColumns("foo", "bar"),
						ParentIdx:       &schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"some_idx\""},
						GetIndexDefStmt: "CREATE INDEX foobar_1_some_idx ON public.foobar_1 USING btree (foo, bar)",
					},
				},
			},
			newSchema: schema.Schema{
				Tables: []schema.Table{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "foo", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
							{Name: "bar", Type: "timestamp without time zone", IsNullable: true, Default: "CURRENT_TIMESTAMP"},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
						PartitionKeyDef:  "LIST(foo)",
					},
					{
						ParentTable:         &schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						SchemaQualifiedName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar_1\""},
						Columns: []schema.Column{
							{Name: "id", Type: "integer"},
							{Name: "foo", Type: "character varying(255)", Default: "''::character varying", Collation: defaultCollation},
							{Name: "bar", Type: "timestamp without time zone", IsNullable: true, Default: "CURRENT_TIMESTAMP"},
						},
						CheckConstraints: nil,
						ReplicaIdentity:  schema.ReplicaIdentityDefault,
						ForValues:        "FOR VALUES IN ('some_val')",
					},
				},
				Indexes: []schema.Index{
					// foobar indexes
					{
						OwningRelName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar\""},
						// This index points to its child, which is wrong, but induces a loop
						Name: "some_idx", Columns: keyColumns("foo", "bar"),
						ParentIdx:       &schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar_1_some_idx\""},
						GetIndexDefStmt: "CREATE INDEX some_idx ON ONLY public.foobar USING btree (foo, bar)",
					},
					// foobar_1 indexes
					{
						OwningRelName: schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"foobar_1\""},
						Name:          "foobar_1_some_idx", Columns: keyColumns("foo", "bar"),
						ParentIdx:       &schema.SchemaQualifiedName{SchemaName: "public", EscapedName: "\"some_idx\""},
						GetIndexDefStmt: "CREATE INDEX foobar_1_some_idx ON public.foobar_1 USING btree (foo, bar)",
					},
				},
			},
			expectedDiffErrIs: ErrNotImplemented,
		},
		{
			name:      "Add materialized view generates WITH NO DATA",
			oldSchema: schema.Schema{},
			newSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 1 AS x",
					},
				},
			},
			expectedStatements: []Statement{
				keepsStoredData(Statement{
					DDL:         "CREATE MATERIALIZED VIEW \"public\".\"test_mv\" AS\n SELECT 1 AS x\nWITH NO DATA",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
			},
		},
		{
			name: "Alter materialized view (recreation) generates WITH NO DATA",
			oldSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 1 AS x",
					},
				},
			},
			newSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 2 AS x",
					},
				},
			},
			expectedStatements: []Statement{
				keepsStoredData(Statement{
					DDL:         "DROP MATERIALIZED VIEW \"public\".\"test_mv\"",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
				keepsStoredData(Statement{
					DDL:         "CREATE MATERIALIZED VIEW \"public\".\"test_mv\" AS\n SELECT 2 AS x\nWITH NO DATA",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
			},
		},
		{
			name:      "Add materialized view with options generates WITH NO DATA",
			oldSchema: schema.Schema{},
			newSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 1 AS x",
						Options:        map[string]string{"fillfactor": "70"},
					},
				},
			},
			expectedStatements: []Statement{
				keepsStoredData(Statement{
					DDL:         "CREATE MATERIALIZED VIEW \"public\".\"test_mv\" WITH (fillfactor=70) AS\n SELECT 1 AS x\nWITH NO DATA",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
			},
		},
		{
			name:      "Partitioned tables are refused",
			oldSchema: schema.Schema{},
			newSchema: schema.Schema{
				Tables: []schema.Table{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("partitioned"),
						},
						PartitionKeyDef: "RANGE (id)",
					},
				},
			},
			expectedDiffErrIs: ErrNotImplemented,
		},
		{
			name:      "Add populated materialized view generates WITH NO DATA and REFRESH",
			oldSchema: schema.Schema{},
			newSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 1 AS x",
						IsPopulated:    true,
					},
				},
			},
			expectedStatements: []Statement{
				keepsStoredData(Statement{
					DDL:         "CREATE MATERIALIZED VIEW \"public\".\"test_mv\" AS\n SELECT 1 AS x\nWITH NO DATA",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
				keepsStoredData(Statement{
					DDL:         "REFRESH MATERIALIZED VIEW \"public\".\"test_mv\"",
					Timeout:     statementTimeoutMaterializedViewRefresh,
					LockTimeout: lockTimeoutDefault,
				}),
			},
		},
		{
			name: "Alter populated materialized view (recreation) generates WITH NO DATA and REFRESH",
			oldSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 1 AS x",
						IsPopulated:    true,
					},
				},
			},
			newSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 2 AS x",
						IsPopulated:    true,
					},
				},
			},
			expectedStatements: []Statement{
				keepsStoredData(Statement{
					DDL:         "DROP MATERIALIZED VIEW \"public\".\"test_mv\"",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
				keepsStoredData(Statement{
					DDL:         "CREATE MATERIALIZED VIEW \"public\".\"test_mv\" AS\n SELECT 2 AS x\nWITH NO DATA",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
				keepsStoredData(Statement{
					DDL:         "REFRESH MATERIALIZED VIEW \"public\".\"test_mv\"",
					Timeout:     statementTimeoutMaterializedViewRefresh,
					LockTimeout: lockTimeoutDefault,
				}),
			},
		},
		{
			name: "Materialized view becomes populated (recreation) generates WITH NO DATA and REFRESH",
			oldSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 1 AS x",
					},
				},
			},
			newSchema: schema.Schema{
				MaterializedViews: []schema.MaterializedView{
					{
						SchemaQualifiedName: schema.SchemaQualifiedName{
							SchemaName:  "public",
							EscapedName: schema.EscapeIdentifier("test_mv"),
						},
						ViewDefinition: " SELECT 1 AS x",
						IsPopulated:    true,
					},
				},
			},
			expectedStatements: []Statement{
				keepsStoredData(Statement{
					DDL:         "DROP MATERIALIZED VIEW \"public\".\"test_mv\"",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
				keepsStoredData(Statement{
					DDL:         "CREATE MATERIALIZED VIEW \"public\".\"test_mv\" AS\n SELECT 1 AS x\nWITH NO DATA",
					Timeout:     statementTimeoutDefault,
					LockTimeout: lockTimeoutDefault,
				}),
				keepsStoredData(Statement{
					DDL:         "REFRESH MATERIALIZED VIEW \"public\".\"test_mv\"",
					Timeout:     statementTimeoutMaterializedViewRefresh,
					LockTimeout: lockTimeoutDefault,
				}),
			},
		},
	}
)

type deterministicRandReader struct {
	counter int8
}

func (r *deterministicRandReader) Read(p []byte) (int, error) {
	for i := 0; i < len(p); i++ {
		p[i] = byte(r.counter)
		r.counter++
	}
	return len(p), nil
}

func TestSchemaMigrationPlanTest(t *testing.T) {
	randReader := &deterministicRandReader{}
	for _, testCase := range schemaMigrationPlanTestCases {
		t.Run(testCase.name, func(t *testing.T) {
			schemaDiff, _, err := buildSchemaDiff(testCase.oldSchema, testCase.newSchema, nil)
			if testCase.expectedDiffErrIs != nil {
				require.ErrorIs(t, err, testCase.expectedDiffErrIs)
			} else if testCase.expectedDiffErrContains != "" {
				require.ErrorContains(t, err, testCase.expectedDiffErrContains)
			} else {
				require.NoError(t, err)
			}
			stmts, err := newSchemaSQLGenerator(randReader, &planOptions{}).Alter(schemaDiff)
			require.NoError(t, err)
			assert.Equal(t, testCase.expectedStatements, stmts, "actual:\n %# v", pretty.Formatter(stmts))
		})
	}
}

func buildIndexBuildHazard() MigrationHazard {
	return MigrationHazard{
		Type: MigrationHazardTypeIndexBuild,
		Message: "This might affect database performance. " +
			"Concurrent index builds require a non-trivial amount of CPU, potentially affecting database performance. " +
			"They also can take a while but do not lock out writes.",
	}
}

func buildIndexDroppedQueryPerfHazard() MigrationHazard {
	return MigrationHazard{
		Type: MigrationHazardTypeIndexDropped,
		Message: "Dropping this index means queries that use this index might perform worse because " +
			"they will no longer will be able to leverage it.",
	}
}

// keyColumns are the columns of an index that has them all as keys.
func keyColumns(names ...string) []schema.IndexColumn {
	var columns []schema.IndexColumn
	for _, name := range names {
		columns = append(columns, schema.IndexColumn{Name: name, Read: schema.IndexColumnReadKey})
	}
	return columns
}
