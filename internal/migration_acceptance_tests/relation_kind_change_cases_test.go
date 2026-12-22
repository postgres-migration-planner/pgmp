package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

// A table, a view and a materialized view share one namespace, so a relation that becomes another
// kind under its old name has to be dropped before its replacement is created.
var relationKindChangeAcceptanceTestCases = []acceptanceTestCase{
	{
		name:  "a view becomes a table of the same name, with its state and its readers",
		roles: []string{"reader", "new_owner"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE source(id INT PRIMARY KEY);
            CREATE VIEW marker AS SELECT id FROM source;
            GRANT SELECT ON marker TO reader;
            CREATE VIEW marker_reader AS SELECT id FROM marker;
            GRANT SELECT ON marker_reader TO reader;
            COMMENT ON VIEW marker_reader IS 'reads the marker';
            CREATE FUNCTION marker_count() RETURNS BIGINT LANGUAGE sql BEGIN ATOMIC SELECT count(*) FROM marker; END;
            GRANT EXECUTE ON FUNCTION marker_count() TO reader;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE marker(id INT PRIMARY KEY);
            COMMENT ON TABLE marker IS 'the marker';
            COMMENT ON COLUMN marker.id IS 'the marked id';
            ALTER TABLE marker ENABLE ROW LEVEL SECURITY;
            CREATE POLICY readable ON marker FOR SELECT TO reader USING (id > 0);
            GRANT SELECT ON marker TO reader;
            ALTER TABLE marker OWNER TO new_owner;
            CREATE VIEW marker_reader AS SELECT id FROM marker;
            GRANT SELECT ON marker_reader TO reader;
            COMMENT ON VIEW marker_reader IS 'reads the marker';
            CREATE FUNCTION marker_count() RETURNS BIGINT LANGUAGE sql BEGIN ATOMIC SELECT count(*) FROM marker; END;
            GRANT EXECUTE ON FUNCTION marker_count() TO reader;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			// The table the view read is dropped with its rows.
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name:  "a table becomes a view of the same name, with its state and its readers",
		roles: []string{"reader", "new_owner"},
		oldSchemaDDL: []string{
			`
            CREATE TABLE marker(id INT PRIMARY KEY);
            GRANT SELECT ON marker TO reader;
            CREATE TABLE child(id INT REFERENCES marker(id));
            CREATE VIEW marker_reader AS SELECT id FROM marker;
            GRANT SELECT ON marker_reader TO reader;
            CREATE FUNCTION marker_count() RETURNS BIGINT LANGUAGE sql BEGIN ATOMIC SELECT count(*) FROM marker; END;
            GRANT EXECUTE ON FUNCTION marker_count() TO reader;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE source(id INT PRIMARY KEY);
            CREATE VIEW marker WITH (security_barrier = true) AS SELECT id FROM source;
            COMMENT ON VIEW marker IS 'the marker';
            COMMENT ON COLUMN marker.id IS 'the marked id';
            GRANT SELECT ON marker TO reader;
            ALTER VIEW marker OWNER TO new_owner;
            CREATE TABLE child(id INT);
            CREATE VIEW marker_reader AS SELECT id FROM marker;
            GRANT SELECT ON marker_reader TO reader;
            CREATE FUNCTION marker_count() RETURNS BIGINT LANGUAGE sql BEGIN ATOMIC SELECT count(*) FROM marker; END;
            GRANT EXECUTE ON FUNCTION marker_count() TO reader;
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
	},
	{
		name:         "a view becomes a table: only the drop and the create",
		oldSchemaDDL: []string{`CREATE VIEW marker AS SELECT 1 AS id;`},
		newSchemaDDL: []string{`CREATE TABLE marker(id INT);`},
		expectedPlanDDL: []string{
			`DROP VIEW "public"."marker"`,
			"CREATE TABLE \"public\".\"marker\" (\n\t\"id\" integer\n)",
			`ALTER TABLE "public"."marker" OWNER TO "postgres"`,
		},
	},
	{
		name:                "a table becomes a view: dropping its rows is a named hazard",
		oldSchemaDDL:        []string{`CREATE TABLE marker(id INT);`},
		newSchemaDDL:        []string{`CREATE VIEW marker AS SELECT 1 AS id;`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
	},
	{
		name: "a view and a table over one another swap their names",
		oldSchemaDDL: []string{`
            CREATE TABLE a(id INT);
            CREATE VIEW b AS SELECT id FROM a;
		`},
		newSchemaDDL: []string{`
            CREATE TABLE b(id INT);
            CREATE VIEW a AS SELECT id FROM b;
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
	},
	{
		name: "a materialized view becomes a table with an index of the same name",
		oldSchemaDDL: []string{`
            CREATE MATERIALIZED VIEW marker AS SELECT 1 AS id;
            CREATE INDEX marker_id_idx ON marker(id);
		`},
		newSchemaDDL: []string{`
            CREATE TABLE marker(id INT);
            CREATE INDEX marker_id_idx ON marker(id);
		`},
	},
	{
		name: "a table becomes a materialized view with an index of the same name",
		oldSchemaDDL: []string{`
            CREATE TABLE marker(id INT);
            CREATE INDEX marker_id_idx ON marker(id);
		`},
		newSchemaDDL: []string{`
            CREATE MATERIALIZED VIEW marker AS SELECT 1 AS id;
            CREATE INDEX marker_id_idx ON marker(id);
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeDeletesData},
	},
	{
		name:         "a view becomes a materialized view",
		oldSchemaDDL: []string{`CREATE VIEW marker AS SELECT 1 AS id;`},
		newSchemaDDL: []string{`CREATE MATERIALIZED VIEW marker AS SELECT 1 AS id;`},
	},
	{
		name:         "a materialized view becomes a view",
		oldSchemaDDL: []string{`CREATE MATERIALIZED VIEW marker AS SELECT 1 AS id;`},
		newSchemaDDL: []string{`CREATE VIEW marker AS SELECT 1 AS id;`},
	},
}

func TestRelationKindChangeTestCases(t *testing.T) {
	runTestCases(t, relationKindChangeAcceptanceTestCases)
}
