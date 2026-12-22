package migration_acceptance_tests

import (
	"testing"

	"github.com/postgres-migration-planner/pgmp/pkg/diff"
)

var triggerAcceptanceTestCases = []acceptanceTestCase{
	{
		name: "No-op",
		oldSchemaDDL: []string{
			`
           CREATE TABLE foo (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION increment_version() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER some_update_trigger
               BEFORE UPDATE ON foo
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE increment_version();
    
           CREATE FUNCTION check_content() RETURNS TRIGGER AS $$
               BEGIN
                   IF LENGTH(NEW.content) == 0 THEN
                       RAISE EXCEPTION 'content is empty';
                   END IF;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER some_check_trigger
               BEFORE UPDATE ON foo
               FOR EACH ROW
               EXECUTE FUNCTION check_content();
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE foo (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION increment_version() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER some_update_trigger
               BEFORE UPDATE ON foo
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE increment_version();
    
           CREATE FUNCTION check_content() RETURNS TRIGGER AS $$
               BEGIN
                   IF LENGTH(NEW.content) == 0 THEN
                       RAISE EXCEPTION 'content is empty';
                   END IF;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER some_check_trigger
               BEFORE UPDATE ON foo
               FOR EACH ROW
               EXECUTE FUNCTION check_content();
			`,
		},
		expectEmptyPlan: true,
	},
	{
		name: "Create trigger with quoted name",
		oldSchemaDDL: []string{
			`
           CREATE SCHEMA schema_1;
           CREATE TABLE schema_1."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE SCHEMA schema_1;
           CREATE TABLE schema_1."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE SCHEMA schema_2;
           CREATE FUNCTION schema_2."increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON schema_1."some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE schema_2."increment version"();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Create triggers with quoted names on partitioned table and partition",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           ) PARTITION BY LIST (content);
    
           CREATE TABLE "foobar 1" PARTITION OF "some foo" FOR VALUES IN ('foo_2');
    
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           ) PARTITION BY LIST (content);
    
           CREATE TABLE "foobar 1" PARTITION OF "some foo" FOR VALUES IN ('foo_2');
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
    
           CREATE TRIGGER "some partition trigger"
               BEFORE UPDATE ON "foobar 1"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Create two triggers depending on the same function",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
    
           CREATE TRIGGER "some other trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Create two triggers with the same name",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE TABLE "some other foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE TABLE "some other foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some other foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Drop trigger with quoted names",
		oldSchemaDDL: []string{
			`
           CREATE SCHEMA schema_1;
           CREATE TABLE schema_1."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE SCHEMA schema_2;
           CREATE FUNCTION schema_2."increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON schema_1."some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE schema_2."increment version"();
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE SCHEMA schema_1;
           CREATE TABLE schema_1."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE SCHEMA schema_2;
           CREATE FUNCTION schema_2."increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
			`,
		},
	},
	{
		name: "Drop triggers with quoted names on partitioned table and partition",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           ) PARTITION BY LIST (content);
    
           CREATE TABLE "foobar 1" PARTITION OF "some foo" FOR VALUES IN ('foo_2');
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
    
           CREATE TRIGGER "some partition trigger"
               BEFORE UPDATE ON "foobar 1"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           ) PARTITION BY LIST (content);
    
           CREATE TABLE "foobar 1" PARTITION OF "some foo" FOR VALUES IN ('foo_2');
    
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Drop two triggers with the same name",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE TABLE "some other foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some other foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE TABLE "some other foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Add and drop trigger - conflicting schemas",
		oldSchemaDDL: []string{
			`
           CREATE SCHEMA schema_1;
           CREATE TABLE schema_1."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE SCHEMA schema_2;
           CREATE FUNCTION schema_2."increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON schema_1."some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE schema_2."increment version"();
    
           CREATE SCHEMA schema_3;
           CREATE TABLE schema_3."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE SCHEMA schema_4;
           CREATE FUNCTION schema_4."increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE SCHEMA schema_1;
           CREATE TABLE schema_1."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE SCHEMA schema_2;
           CREATE FUNCTION schema_2."increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE SCHEMA schema_3;
           CREATE TABLE schema_3."some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE SCHEMA schema_4;
           CREATE FUNCTION schema_4."increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON schema_3."some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE schema_4."increment version"();
			`,
		},
	},
	{
		name: "Alter trigger when clause",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (NEW.author != 'fizz')
               EXECUTE PROCEDURE "increment version"();
			`,
		},
	},
	{
		name: "Alter trigger table",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
           CREATE TABLE "some other foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
           CREATE TABLE "some other foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some other foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
	},
	{
		name: "Change trigger function and keep old function",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
		`},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
    
           CREATE FUNCTION "decrement version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "decrement version"();
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Change trigger function and drop old function",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
		`},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some foo" (
               id INTEGER PRIMARY KEY,
               author TEXT,
               content TEXT NOT NULL DEFAULT '',
               version INT NOT NULL DEFAULT 0
           );
    
           CREATE FUNCTION "decrement version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foo"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "decrement version"();
		`},
		expectedHazardTypes: []diff.MigrationHazardType{diff.MigrationHazardTypeHasUntrackableDependencies},
	},
	{
		name: "Trigger on re-created table is re-created",
		oldSchemaDDL: []string{
			`
           CREATE TABLE "some foobar" (
               id INTEGER,
               version INT NOT NULL DEFAULT 0,
               author TEXT,
               content TEXT NOT NULL DEFAULT ''
           ) PARTITION BY LIST (content);
    
           CREATE TABLE "foobar 1" PARTITION OF "some foobar" FOR VALUES IN ('foo_2');
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some foobar"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
    
           CREATE TRIGGER "some partition trigger"
               BEFORE UPDATE ON "foobar 1"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		newSchemaDDL: []string{
			`
           CREATE TABLE "some other foobar" (
               id INTEGER,
               version INT NOT NULL DEFAULT 0,
               author TEXT,
               content TEXT NOT NULL DEFAULT ''
           ) PARTITION BY LIST (content);
    
           CREATE TABLE "foobar 1" PARTITION OF "some other foobar" FOR VALUES IN ('foo_2');
    
           CREATE FUNCTION "increment version"() RETURNS TRIGGER AS $$
               BEGIN
                   NEW.version = OLD.version + 1;
                   RETURN NEW;
               END;
           $$ language 'plpgsql';
    
           CREATE TRIGGER "some trigger"
               BEFORE UPDATE ON "some other foobar"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
    
           CREATE TRIGGER "some partition trigger"
               BEFORE UPDATE ON "foobar 1"
               FOR EACH ROW
               WHEN (OLD.* IS DISTINCT FROM NEW.*)
               EXECUTE PROCEDURE "increment version"();
			`,
		},
		expectedHazardTypes: []diff.MigrationHazardType{
			diff.MigrationHazardTypeDeletesData,
		},
	},
	{
		name: "alter - non-constraint trigger to constraint trigger",
		oldSchemaDDL: []string{
			`
             CREATE TABLE some_foo (
                id INTEGER PRIMARY KEY,
                version INT NOT NULL DEFAULT 0
            );

            CREATE FUNCTION check_version() RETURNS TRIGGER AS $$
                BEGIN
                    IF NEW.VERSION <= OLD.VERSION THEN
                        RAISE EXCEPTION 'New version must be greater';
                    END IF;
                    RETURN NEW;
                END;
            $$ language 'plpgsql';

            CREATE TRIGGER some_trigger
                BEFORE UPDATE ON some_foo
                FOR EACH ROW
                WHEN (OLD.* IS DISTINCT FROM NEW.*)
                EXECUTE PROCEDURE check_version();
			`,
		},
		newSchemaDDL: []string{
			`
             CREATE TABLE some_foo (
                id INTEGER PRIMARY KEY,
                version INT NOT NULL DEFAULT 0
            );

            CREATE FUNCTION check_version() RETURNS TRIGGER AS $$
                BEGIN
                    IF NEW.VERSION <= OLD.VERSION THEN
                        RAISE EXCEPTION 'New version must be greater';
                    END IF;
                    RETURN NEW;
                END;
            $$ language 'plpgsql';

            CREATE CONSTRAINT TRIGGER some_trigger
                AFTER UPDATE ON some_foo
                DEFERRABLE INITIALLY DEFERRED
                FOR EACH ROW
                WHEN (OLD.* IS DISTINCT FROM NEW.*)
                EXECUTE PROCEDURE check_version()
			`,
		},
	},
	{
		name: "alter - constraint trigger",
		oldSchemaDDL: []string{
			`
             CREATE TABLE some_foo (
                id INTEGER PRIMARY KEY,
                version INT NOT NULL DEFAULT 0
            );

            CREATE FUNCTION check_version() RETURNS TRIGGER AS $$
                BEGIN
                    IF NEW.VERSION <= OLD.VERSION THEN
                        RAISE EXCEPTION 'New version must be greater';
                    END IF;
                    RETURN NEW;
                END;
            $$ language 'plpgsql';

            CREATE CONSTRAINT TRIGGER some_trigger
                AFTER UPDATE ON some_foo
                DEFERRABLE INITIALLY DEFERRED
                FOR EACH ROW
                -- Remove when condition.
                EXECUTE PROCEDURE check_version()
			`,
		},
		newSchemaDDL: []string{
			`
             CREATE TABLE some_foo (
                id INTEGER PRIMARY KEY,
                version INT NOT NULL DEFAULT 0
            );

            CREATE FUNCTION check_version() RETURNS TRIGGER AS $$
                BEGIN
                    IF NEW.VERSION <= OLD.VERSION THEN
                        RAISE EXCEPTION 'New version must be greater';
                    END IF;
                    RETURN NEW;
                END;
            $$ language 'plpgsql';

            CREATE CONSTRAINT TRIGGER some_trigger
                AFTER UPDATE ON some_foo
                DEFERRABLE INITIALLY DEFERRED
                FOR EACH ROW
                WHEN (OLD.* IS DISTINCT FROM NEW.*)
                EXECUTE PROCEDURE check_version()
			`,
		},
	},
	{
		name: "alter - constraint trigger to non-constraint trigger",
		oldSchemaDDL: []string{
			`
             CREATE TABLE some_foo (
                id INTEGER PRIMARY KEY,
                version INT NOT NULL DEFAULT 0
            );

            CREATE FUNCTION check_version() RETURNS TRIGGER AS $$
                BEGIN
                    IF NEW.VERSION <= OLD.VERSION THEN
                        RAISE EXCEPTION 'New version must be greater';
                    END IF;
                    RETURN NEW;
                END;
            $$ language 'plpgsql';

            CREATE CONSTRAINT TRIGGER some_trigger
                AFTER UPDATE ON some_foo
                DEFERRABLE INITIALLY DEFERRED
                FOR EACH ROW
                WHEN (OLD.* IS DISTINCT FROM NEW.*)
                EXECUTE PROCEDURE check_version()
			`,
		},
		newSchemaDDL: []string{
			`
             CREATE TABLE some_foo (
                id INTEGER PRIMARY KEY,
                version INT NOT NULL DEFAULT 0
            );

            CREATE FUNCTION check_version() RETURNS TRIGGER AS $$
                BEGIN
                    IF NEW.VERSION <= OLD.VERSION THEN
                        RAISE EXCEPTION 'New version must be greater';
                    END IF;
                    RETURN NEW;
                END;
            $$ language 'plpgsql';

            CREATE TRIGGER some_trigger
                BEFORE UPDATE ON some_foo
                FOR EACH ROW
                WHEN (OLD.* IS DISTINCT FROM NEW.*)
                EXECUTE PROCEDURE check_version();
			`,
		},
	},
	{
		name: "re-create a trigger with its comment and enabled state around a function its WHEN condition calls",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION is_tracked(p INT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;

            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NEW; END $$;

            CREATE TRIGGER foobar_track
                BEFORE INSERT ON foobar
                FOR EACH ROW
                WHEN (is_tracked(NEW.id))
                EXECUTE FUNCTION track();
            ALTER TABLE foobar DISABLE TRIGGER foobar_track;
            COMMENT ON TRIGGER foobar_track ON foobar IS 'tracks';
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);

            CREATE FUNCTION is_tracked(p BIGINT) RETURNS BOOLEAN
                LANGUAGE sql IMMUTABLE
                RETURN p > 0;

            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NEW; END $$;

            CREATE TRIGGER foobar_track
                BEFORE INSERT ON foobar
                FOR EACH ROW
                WHEN (is_tracked(NEW.id))
                EXECUTE FUNCTION track();
            ALTER TABLE foobar DISABLE TRIGGER foobar_track;
            COMMENT ON TRIGGER foobar_track ON foobar IS 'tracks';
		`},
		// The old signature is dropped, so the trigger whose WHEN condition calls it is dropped first
		// and created again afterwards, disabled and with its comment, as declared.
	},
	{
		name: "disable a trigger",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NEW; END $$;
            CREATE TRIGGER foobar_track BEFORE INSERT ON foobar FOR EACH ROW EXECUTE FUNCTION track();
		`},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NEW; END $$;
            CREATE TRIGGER foobar_track BEFORE INSERT ON foobar FOR EACH ROW EXECUTE FUNCTION track();
            ALTER TABLE foobar DISABLE TRIGGER foobar_track;
		`},
		expectedPlanDDL: []string{"ALTER TABLE \"public\".\"foobar\" DISABLE TRIGGER \"foobar_track\""},
	},
	{
		// PostgreSQL stores a row IS DISTINCT FROM as a chain of binary ORs nested to the left, and
		// pg_get_triggerdef prints that chain with every parenthesis; the grammar flattens it back into
		// one OR, so a trigger created from the printed text would hold a different condition.
		name: "Create triggers whose WHEN conditions compare rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c TEXT, "we(ird" TEXT, d INT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c TEXT, "we(ird" TEXT, d INT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER rows_differ AFTER UPDATE ON foobar FOR EACH ROW
                WHEN ((OLD.a, OLD.b, OLD.c, OLD."we(ird") IS DISTINCT FROM (NEW.a, NEW.b, NEW.c, NEW."we(ird"))
                EXECUTE FUNCTION track();
            CREATE TRIGGER rows_same_or_d AFTER UPDATE ON foobar FOR EACH ROW
                WHEN ((OLD.a, OLD.b) IS NOT DISTINCT FROM (NEW.a, NEW.b) OR OLD.d > 1)
                EXECUTE FUNCTION track();
            CREATE TRIGGER rows_differ_among_others AFTER UPDATE ON foobar FOR EACH ROW
                WHEN ((OLD.a, OLD.c) IS DISTINCT FROM (NEW.a, ') OR (x IS DISTINCT FROM y')
                      OR OLD.d > 1
                      OR (OLD.b, upper(OLD.c), OLD.d) IS DISTINCT FROM (NEW.b, upper(NEW.c), NEW.d))
                EXECUTE FUNCTION track();
			`,
		},
	},
	{
		name: "Re-create a constraint trigger whose WHEN condition compares rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE CONSTRAINT TRIGGER foobar_track AFTER UPDATE OF a, b ON foobar
                DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
                WHEN ((OLD.a, OLD.b) IS DISTINCT FROM (NEW.a, NEW.b))
                EXECUTE FUNCTION track();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE CONSTRAINT TRIGGER foobar_track AFTER UPDATE OF a, b, c ON foobar
                DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
                WHEN ((OLD.a, OLD.b, OLD.c) IS DISTINCT FROM (NEW.a, NEW.b, NEW.c))
                EXECUTE FUNCTION track();
			`,
		},
		expectedPlanDDL: []string{
			"DROP TRIGGER \"foobar_track\" ON \"public\".\"foobar\"",
			"CREATE CONSTRAINT TRIGGER foobar_track AFTER UPDATE OF a, b, c ON public.foobar DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN ((((old.a IS DISTINCT FROM new.a) OR (old.b IS DISTINCT FROM new.b))::boolean OR (old.c IS DISTINCT FROM new.c))) EXECUTE FUNCTION track()",
		},
	},
	{
		name: "Replace a trigger whose WHEN condition compares rows",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN ((OLD.a, OLD.b) IS DISTINCT FROM (NEW.a, NEW.b))
                EXECUTE FUNCTION track();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN ((OLD.a, OLD.b, OLD.c) IS DISTINCT FROM (NEW.a, NEW.b, NEW.c))
                EXECUTE FUNCTION track();
			`,
		},
		expectedPlanDDL: []string{
			"CREATE OR REPLACE TRIGGER foobar_track AFTER UPDATE ON public.foobar FOR EACH ROW WHEN ((((old.a IS DISTINCT FROM new.a) OR (old.b IS DISTINCT FROM new.b))::boolean OR (old.c IS DISTINCT FROM new.c))) EXECUTE FUNCTION track()",
		},
	},
	{
		// PostgreSQL stores an IN list whose items read columns as a chain of binary ORs nested to the
		// left, and a NOT IN list as such a chain of ANDs; a row IN list nests the same way.
		name: "Create triggers whose WHEN conditions compare values with lists of columns",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(a INT, b INT, c INT, d INT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER in_old AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (NEW.a IN (OLD.b, OLD.c, OLD.d))
                EXECUTE FUNCTION track();
            CREATE TRIGGER not_in_old AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (NEW.a NOT IN (OLD.b, OLD.c, OLD.d))
                EXECUTE FUNCTION track();
            CREATE TRIGGER row_in_old AFTER UPDATE ON foobar FOR EACH ROW
                WHEN ((NEW.a, NEW.b) IN ((OLD.a, OLD.b), (OLD.c, OLD.d), (OLD.b, OLD.a)))
                EXECUTE FUNCTION track();
			`,
		},
	},
	{
		// PostgreSQL prints a CASE over several lines, so the definition of such a trigger is not one line.
		name: "Create a trigger whose definition spans several lines",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (CASE NEW.status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END)
                EXECUTE FUNCTION track();
			`,
		},
	},
	{
		name: "Change the condition of a trigger whose definition spans several lines",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (CASE NEW.status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END)
                EXECUTE FUNCTION track();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (CASE NEW.status
                WHEN 'open' THEN false
                WHEN 'paused' THEN false
                WHEN 'closed' THEN true
                END)
                EXECUTE FUNCTION track();
			`,
		},
	},
	{
		name: "Keep a trigger whose definition spans several lines",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (CASE NEW.status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END)
                EXECUTE FUNCTION track();
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (CASE NEW.status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END)
                EXECUTE FUNCTION track();
			`,
		},
		expectEmptyPlan: true,
	},
	{
		// PostgreSQL breaks the line right after the OR when a CASE follows it, and the IN list before it
		// is a chain that has to stay nested.
		name: "Create a trigger whose condition has a nested chain before a CASE",
		oldSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, a INT, b INT, c INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
			`,
		},
		newSchemaDDL: []string{
			`
            CREATE TABLE foobar(id INT, a INT, b INT, c INT, status TEXT);
            CREATE FUNCTION track() RETURNS TRIGGER
                LANGUAGE plpgsql
                AS $$ BEGIN RETURN NULL; END $$;
            CREATE TRIGGER foobar_track AFTER UPDATE ON foobar FOR EACH ROW
                WHEN (NEW.a IN (OLD.b, OLD.c) OR (CASE NEW.status
                WHEN 'open' THEN false
                WHEN 'closed' THEN true
                END))
                EXECUTE FUNCTION track();
			`,
		},
	},
}

func TestTriggerTestCases(t *testing.T) {
	runTestCases(t, triggerAcceptanceTestCases)
}
