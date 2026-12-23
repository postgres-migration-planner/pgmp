package diff

import (
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
)

type MigrationHazardType = string

const (
	MigrationHazardTypeAcquiresAccessExclusiveLock   MigrationHazardType = "ACQUIRES_ACCESS_EXCLUSIVE_LOCK"
	MigrationHazardTypeAcquiresShareLock             MigrationHazardType = "ACQUIRES_SHARE_LOCK"
	MigrationHazardTypeAcquiresShareRowExclusiveLock MigrationHazardType = "ACQUIRES_SHARE_ROW_EXCLUSIVE_LOCK"
	MigrationHazardTypeCorrectness                   MigrationHazardType = "CORRECTNESS"
	MigrationHazardTypeHasUntrackableDependencies    MigrationHazardType = "HAS_UNTRACKABLE_DEPENDENCIES"
	MigrationHazardTypeIndexBuild                    MigrationHazardType = "INDEX_BUILD"
	MigrationHazardTypeIndexDropped                  MigrationHazardType = "INDEX_DROPPED"
	MigrationHazardTypeImpactsDatabasePerformance    MigrationHazardType = "IMPACTS_DATABASE_PERFORMANCE"
	MigrationHazardTypeIsUserGenerated               MigrationHazardType = "IS_USER_GENERATED"
	MigrationHazardTypeExtensionVersionUpgrade       MigrationHazardType = "UPGRADING_EXTENSION_VERSION"
	MigrationHazardTypeAuthzUpdate                   MigrationHazardType = "AUTHZ_UPDATE"
	// MigrationHazardTypeNeedsDecision is the hazard of a stop. It cannot be allowed: a person keeps one option
	// of Statement.Stop().
	MigrationHazardTypeNeedsDecision MigrationHazardType = "NEEDS_DECISION"
)

// MigrationHazard represents a hazard that a statement poses to a database
type MigrationHazard struct {
	Type    MigrationHazardType `json:"type"`
	Message string              `json:"message"`
}

func (p MigrationHazard) String() string {
	return fmt.Sprintf("%s: %s", p.Type, p.Message)
}

type Statement struct {
	DDL string
	// Timeout is the statement_timeout to apply to this statement. If implementing your own plan executor, be sure to set
	// the session-level statement_timeout to this value before executing the statement. A transaction-level statement_timeout
	// will not work since building indexes concurrently cannot be done in a transaction
	Timeout time.Duration
	// LockTimeout is the lock_timeout to apply to this statement. If implementing your own plan executor, be sure to set
	// the session-level lock_timeout to this value before executing the statement. A transaction-level lock_timeout
	// will not work since building indexes concurrently cannot be done in a transaction
	LockTimeout time.Duration
	// The hazards this statement poses
	Hazards []MigrationHazard
	// SkipValidation indicates that this statement should be skipped during plan validation against a temporary
	// database instance. This is useful for statements that depend on entities (like roles) that won't exist
	// in the temp DB.
	SkipValidation bool
	// StoredData is what whoever wrote the statement says about the rows: KeepsStoredData, or a *Stop. Without it
	// the statement reads as a stop.
	StoredData StoredDataEffect

	// withFilledHole is the statement of an option without the part that a person writes. Validation runs it.
	withFilledHole string
	// routine is the function or procedure this statement creates, replaces or re-creates; nil for any
	// other statement. The routine generators set it, and the body check reads it (see
	// routine_body_check.go).
	routine *schema.SchemaQualifiedName
}

func (s Statement) MarshalJSON() ([]byte, error) {
	stop, _ := s.StoredData.(*Stop)
	return json.Marshal(&struct {
		DDL         string            `json:"ddl"`
		Timeout     int64             `json:"timeout_ms"`
		LockTimeout int64             `json:"lock_timeout_ms"`
		Hazards     []MigrationHazard `json:"hazards"`
		Stop        *Stop             `json:"stop,omitempty"`
	}{
		DDL:         s.DDL,
		Timeout:     s.Timeout.Milliseconds(),
		LockTimeout: s.LockTimeout.Milliseconds(),
		Hazards:     s.Hazards,
		Stop:        stop,
	})
}

func (s Statement) ToSQL() string {
	return s.DDL + ";"
}

// Plan represents a set of statements to be executed in order to migrate a database from schema A to schema B
type Plan struct {
	// Statements is the set of statements to be executed in order to migrate a database from schema A to schema B
	Statements []Statement `json:"statements"`
	// CurrentSchemaHash is the hash of the current schema, schema A. If you serialize this plans somewhere and
	// plan on running them later, you should verify that the current schema hash matches the current schema hash.
	// To get the current schema hash, you can use schema.GetSchemaHash(ctx, conn)
	CurrentSchemaHash string `json:"current_schema_hash"`
}

// ApplyStatementTimeoutModifier applies the given timeout to all statements that match the given regex
func (p Plan) ApplyStatementTimeoutModifier(regex *regexp.Regexp, timeout time.Duration) Plan {
	return p.applyStatementModifier(regex, func(stmt Statement) Statement {
		stmt.Timeout = timeout
		return stmt
	})
}

// ApplyLockTimeoutModifier applies the given timeout to all statements that match the given regex
func (p Plan) ApplyLockTimeoutModifier(regex *regexp.Regexp, timeout time.Duration) Plan {
	return p.applyStatementModifier(regex, func(stmt Statement) Statement {
		stmt.LockTimeout = timeout
		return stmt
	})
}

func (p Plan) applyStatementModifier(regex *regexp.Regexp, modifier func(Statement) Statement) Plan {
	p.Statements = modifyStatements(p.Statements, regex, modifier)
	return p
}

func modifyStatements(statements []Statement, regex *regexp.Regexp, modifier func(Statement) Statement) []Statement {
	var modifiedStmts []Statement
	for _, stmt := range statements {
		if old, ok := stmt.StoredData.(*Stop); ok {
			stop := Stop{Object: old.Object}
			for _, option := range old.Options {
				option.Statements = modifyStatements(option.Statements, regex, modifier)
				stop.Options = append(stop.Options, option)
			}
			stmt.StoredData = &stop
		} else if regex.MatchString(stmt.DDL) {
			stmt = modifier(stmt)
		}
		modifiedStmts = append(modifiedStmts, stmt)
	}
	return modifiedStmts
}

// InsertStatement inserts the given statement at the given index. If index is equal to the length of the statements,
// it will append the statement to the end of the statement in the plan.
//
// A statement without StoredData becomes a stop with the option "run". KeepsStoredData is the caller's own
// claim: nothing checks it.
func (p Plan) InsertStatement(index int, statement Statement) (Plan, error) {
	if index < 0 || index > len(p.Statements) {
		return Plan{}, fmt.Errorf("index must be >= 0 and <= %d", len(p.Statements))
	}
	statement = judged(statement)
	if index == len(p.Statements) {
		p.Statements = append(p.Statements, statement)
		return p, nil
	}
	p.Statements = append(p.Statements[:index+1], p.Statements[index:]...)
	p.Statements[index] = statement
	return p, nil
}
