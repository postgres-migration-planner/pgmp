package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var foreignKeyConstraintCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id_part_1 INT,
                id_part_2 VARCHAR(255),
                PRIMARY KEY (id_part_1, id_part_2)
            );
            CREATE TABLE "foobar fk"(
                fk_part_1 BIGINT,
                fk_part_2 VARCHAR(255),
                FOREIGN KEY (fk_part_1, fk_part_2) REFERENCES foobar(id_part_1, id_part_2)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id_part_1 INT,
                id_part_2 VARCHAR(255),
                PRIMARY KEY (id_part_1, id_part_2)
            );
            CREATE TABLE "foobar fk"(
                fk_part_1 BIGINT,
                fk_part_2 VARCHAR(255),
                FOREIGN KEY (fk_part_1, fk_part_2) REFERENCES foobar(id_part_1, id_part_2)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},

		expectEmptyPlan: true,
	},
	{
		name: "Add FK",
		oldSchemaDDL: []string{
			`
            CREATE TABLE "foo bar"(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE "foo bar"(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES "foo bar"(id)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},
	},
	{
		name: "Add FK (only referenced table is new)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
            );
      `,
		},
	},
	{
		name: "Add FK (owning table is not new)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE "foobar fk"(
                fk_id INT
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},
	},
	{
		name: "Add FK (tables new)",
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT PRIMARY KEY
            );

            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1."foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},
	},
	{
		name: "Add not-valid FK (neither table is new)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
            ALTER TABLE "foobar fk" ADD CONSTRAINT some_foobar_fk
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                    NOT VALID;
      `,
		},
	},
	{
		name: "Drop FK",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
      `,
		},
	},
	{
		name:        "Add and drop FK (conflicting schemas)",
		keptOptions: []string{"drop-and-create"},
		oldSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                  id TEXT PRIMARY KEY
            );
            
            CREATE TABLE schema_1."foobar fk"(
                fk_id TEXT,
                FOREIGN KEY (fk_id) REFERENCES schema_1.foobar(id)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE SCHEMA schema_1;
            CREATE TABLE schema_1.foobar(
                  id TEXT PRIMARY KEY
            );

            CREATE SCHEMA schema_2;
            CREATE TABLE schema_2."foobar fk"(
                fk_id TEXT,
                FOREIGN KEY (fk_id) REFERENCES schema_1.foobar(id)
                    ON DELETE SET NULL
                    ON UPDATE SET NULL
                    NOT DEFERRABLE
            );
      `,
		},
	},
	{
		name: "Alter FK not valid to valid (validate FK isn't dropped and re-added)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
            ALTER TABLE "foobar fk" ADD CONSTRAINT some_fk
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                NOT VALID;
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
            ALTER TABLE "foobar fk" ADD CONSTRAINT some_fk
                FOREIGN KEY (fk_id) REFERENCES foobar(id);
      `,
		},
		expectedPlanDDL: []string{
			"ALTER TABLE \"public\".\"foobar fk\" VALIDATE CONSTRAINT \"some_fk\"",
		},
	},
	{
		name: "Alter FK (valid to not valid)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
            ALTER TABLE "foobar fk" ADD CONSTRAINT some_fk
                FOREIGN KEY (fk_id) REFERENCES foobar(id);
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT
            );
            ALTER TABLE "foobar fk" ADD CONSTRAINT some_fk
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                NOT VALID;
      `,
		},
	},
	{
		name: "Alter FK (columns)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo VARCHAR(255),
                PRIMARY KEY (id)
            );
            CREATE UNIQUE INDEX foobar_unique ON foobar(foo);

            CREATE TABLE "foobar fk"(
                fk_id INT,
                fk_foo VARCHAR(255)
            );
            ALTER TABLE "foobar fk" ADD CONSTRAINT some_fk
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                NOT VALID;
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                foo VARCHAR(255),
                PRIMARY KEY (id)
            );
            CREATE UNIQUE INDEX foobar_unique ON foobar(foo);

            CREATE TABLE "foobar fk"(
                fk_id INT,
                fk_foo VARCHAR(255)
            );
            ALTER TABLE "foobar fk" ADD CONSTRAINT some_fk
                FOREIGN KEY (fk_foo) REFERENCES foobar(foo);
      `,
		},
	},
	{
		name: "Alter FK (on update)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                  ON UPDATE CASCADE
            );
      `,
		},
	},
	{
		name: "Alter FK (on delete)",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
                    ON UPDATE CASCADE
            );
      `,
		},
	},
	{
		name: "Alter castable type change",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id INT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id BIGINT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id INT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
            );
      `,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeAcquiresAccessExclusiveLock,
			diff.MigrationHazardTypeImpactsDatabasePerformance,
		},
	},
	{
		name: "Alter non-castable type change",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id BIGINT,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id BIGINT,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
            );
      `,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(
                id TIMESTAMP,
                PRIMARY KEY (id)
            );

            CREATE TABLE "foobar fk"(
                fk_id TIMESTAMP,
                FOREIGN KEY (fk_id) REFERENCES foobar(id)
            );
      `,
		},

		expectedPlanErrorContains: errValidatingPlan.Error(),
	},
}

func TestForeignKeyConstraintTestCases(t *testing.T) {
	runTestCases(t, foreignKeyConstraintCases)
}
