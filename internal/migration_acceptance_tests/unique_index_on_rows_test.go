package migration_acceptance_tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestUniqueIndexOfAColumnWhoseTypeChangesOnRows rounds the amounts 1.1 and 1.2 of two rows to the same
// integer. The rows satisfy the old unique index with the old values and the new one with the new
// values, and the old index refuses the new values, so they prove that it is dropped before the type
// changes.
func TestUniqueIndexOfAColumnWhoseTypeChangesOnRows(t *testing.T) {
	const (
		numericAmount = `CREATE TABLE foobar(id INT, kind INT, amount NUMERIC);`
		integerAmount = `CREATE TABLE foobar(id INT, kind INT, amount INT);`
		rowFunction   = `
            CREATE FUNCTION amount_of(f foobar) RETURNS INT LANGUAGE plpgsql IMMUTABLE AS $$ BEGIN RETURN f.amount * 10; END $$;
        `
	)
	for _, tc := range []struct{ name, old, new string }{
		{
			name: "a replaced unique index",
			old:  numericAmount + `CREATE UNIQUE INDEX foobar_key ON foobar(amount);`,
			new:  integerAmount + `CREATE UNIQUE INDEX foobar_key ON foobar(id, amount);`,
		},
		{
			name: "a dropped unique index",
			old:  numericAmount + `CREATE UNIQUE INDEX foobar_key ON foobar(amount);`,
			new:  integerAmount,
		},
		{
			name: "a replaced unique index whose predicate reads the column",
			old:  numericAmount + `CREATE UNIQUE INDEX foobar_key ON foobar(kind) WHERE amount = 1;`,
			new:  integerAmount + `CREATE UNIQUE INDEX foobar_key ON foobar(id) WHERE amount = 1;`,
		},
		{
			name: "a replaced unique index whose expression reads the column",
			old:  numericAmount + `CREATE UNIQUE INDEX foobar_key ON foobar((amount * 10));`,
			new:  integerAmount + `CREATE UNIQUE INDEX foobar_key ON foobar(id, (amount * 10));`,
		},
		{
			name: "a replaced unique index whose expression reads the whole row",
			old:  numericAmount + rowFunction + `CREATE UNIQUE INDEX foobar_key ON foobar(kind, amount_of(foobar));`,
			new:  integerAmount + rowFunction + `CREATE UNIQUE INDEX foobar_key ON foobar(id, amount_of(foobar));`,
		},
		{
			name: "a replaced unique constraint",
			old:  numericAmount + `ALTER TABLE foobar ADD CONSTRAINT foobar_key UNIQUE (amount);`,
			new:  integerAmount + `ALTER TABLE foobar ADD CONSTRAINT foobar_key UNIQUE (id, amount);`,
		},
		{
			name: "a dropped unique constraint",
			old:  numericAmount + `ALTER TABLE foobar ADD CONSTRAINT foobar_key UNIQUE (amount);`,
			new:  integerAmount,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := migrateRows(t, []string{tc.old, "INSERT INTO foobar VALUES (1, 1, 1.1), (2, 1, 1.2);"}, []string{tc.new}, "change-type: amount::int")
			var rowsRoundedToOne int
			assert.NoError(t, pool.QueryRow("SELECT count(*) FROM foobar WHERE amount = 1").Scan(&rowsRoundedToOne))
			assert.Equal(t, 2, rowsRoundedToOne)
		})
	}
}

// TestIndexThatFailsOnNewValuesOnRows changes 0.4 to 0. An old index that divides by the amount cannot be
// built over that, so the test proves that it is dropped before the type changes, although it is not unique.
func TestIndexThatFailsOnNewValuesOnRows(t *testing.T) {
	for _, tc := range []struct{ name, old, new string }{
		{
			name: "a dropped index whose expression reads the column",
			old:  `CREATE INDEX foobar_idx ON foobar ((10 / amount));`,
		},
		{
			name: "a dropped index whose predicate reads the column",
			old:  `CREATE INDEX foobar_idx ON foobar (id) WHERE 10 / amount > 1;`,
		},
		{
			name: "a replaced index whose expression reads the column",
			old:  `CREATE INDEX foobar_idx ON foobar ((10 / amount));`,
			new:  `CREATE INDEX foobar_idx ON foobar ((10 / nullif(amount, 0)));`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			migrateRows(t,
				[]string{`CREATE TABLE foobar(id INT, amount NUMERIC);` + tc.old, `INSERT INTO foobar VALUES (1, 0.4);`},
				[]string{`CREATE TABLE foobar(id INT, amount INT);` + tc.new},
				"change-type: amount::int",
			)
		})
	}
}

// TestExcludeConstraintOfAColumnWhoseTypeChangesOnRows is the same for a constraint whose index PostgreSQL
// does not mark as unique.
func TestExcludeConstraintOfAColumnWhoseTypeChangesOnRows(t *testing.T) {
	const extension = `CREATE EXTENSION btree_gist;`
	migrateRows(t,
		[]string{
			extension + `CREATE TABLE foobar(id INT, amount NUMERIC, CONSTRAINT foobar_key EXCLUDE USING gist (amount WITH =));`,
			`INSERT INTO foobar VALUES (1, 1.1), (2, 1.2);`,
		},
		[]string{extension + `CREATE TABLE foobar(id INT, amount INT, CONSTRAINT foobar_key EXCLUDE USING gist (id WITH =, amount WITH =));`},
		"change-type: amount::int",
	)
}
