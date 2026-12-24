package diff

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/postgres-migration-planner/pgmp/internal/schema"
	"github.com/postgres-migration-planner/pgmp/internal/util"
)

// PostgreSQL checks a routine's body when the routine is created (the check_function_bodies
// setting): a PL/pgSQL body has the types of its variables resolved, including %TYPE and %ROWTYPE,
// and a string-body SQL routine has its queries analysed, so every relation and type they name must
// already exist. None of those references is recorded in pg_depend, so a plan cannot order a
// routine after them, and an order that satisfies all of them does not always exist: a table whose
// column default calls a function whose body declares a variable of that table's row type needs
// each before the other. A SQL-standard body (BEGIN ATOMIC) is analysed whatever the setting and
// records its references, which order it.
//
// A plan therefore creates its routines the way pg_dump does: with the body check off. The check is
// not dropped, it is moved: plan validation checks the body of every routine the plan creates once
// the whole plan has run (see assertRoutineBodiesCompile), with the setting on, so a body that names
// something the migrated schema does not have still fails the plan.
const (
	disableRoutineBodyCheckDDL = "SET check_function_bodies = off"
	restoreRoutineBodyCheckDDL = "RESET check_function_bodies"
)

// deferRoutineBodyChecks turns the body check off right before the first statement that creates a
// routine and restores it right after the last one. A plan that creates no routine is returned as
// it is.
func deferRoutineBodyChecks(statements []Statement) []Statement {
	first, last := -1, -1
	for i, stmt := range statements {
		if stmt.routine != nil {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return statements
	}
	out := make([]Statement, 0, len(statements)+2)
	out = append(out, statements[:first]...)
	out = append(out, keepsStoredData(Statement{
		DDL:         disableRoutineBodyCheckDDL,
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}))
	out = append(out, statements[first:last+1]...)
	out = append(out, keepsStoredData(Statement{
		DDL:         restoreRoutineBodyCheckDDL,
		Timeout:     statementTimeoutDefault,
		LockTimeout: lockTimeoutDefault,
	}))
	out = append(out, statements[last+1:]...)
	return out
}

// routinesDefinedBy returns the routines the plan creates, replaces or re-creates: the routines
// whose generator marked a statement of the plan.
func routinesDefinedBy(statements []Statement) []schema.SchemaQualifiedName {
	var routines []schema.SchemaQualifiedName
	seen := make(map[string]bool)
	for _, stmt := range statements {
		if stmt.routine == nil || seen[stmt.routine.GetFQEscapedName()] {
			continue
		}
		seen[stmt.routine.GetFQEscapedName()] = true
		routines = append(routines, *stmt.routine)
	}
	return routines
}

// assertRoutineBodiesCompile checks the body of each routine with check_function_bodies on, by
// calling its language's validator, the function PostgreSQL itself calls when the routine is
// created. A routine whose language has no validator has no body check to run.
func assertRoutineBodiesCompile(ctx context.Context, connPool *sql.DB, routines []schema.SchemaQualifiedName) error {
	if len(routines) == 0 {
		return nil
	}
	return util.WithOwnSession(ctx, connPool, func(conn *sql.Conn) error {
		return assertRoutineBodiesCompileInSession(ctx, conn, routines)
	})
}

func assertRoutineBodiesCompileInSession(ctx context.Context, conn *sql.Conn, routines []schema.SchemaQualifiedName) error {
	if _, err := conn.ExecContext(ctx, "SET SESSION check_function_bodies = on"); err != nil {
		return fmt.Errorf("setting check_function_bodies: %w", err)
	}

	type validatedRoutine struct {
		oid       string
		validator string
	}
	rows, err := conn.QueryContext(ctx, `
		SELECT
			proc_namespace.nspname::TEXT,
			pg_proc.proname::TEXT,
			pg_catalog.pg_get_function_identity_arguments(pg_proc.oid),
			pg_proc.oid::TEXT,
			COALESCE(NULLIF(proc_lang.lanvalidator, 0)::pg_catalog.regproc::TEXT, '')
		FROM pg_catalog.pg_proc
		INNER JOIN pg_catalog.pg_namespace AS proc_namespace
			ON pg_proc.pronamespace = proc_namespace.oid
		INNER JOIN pg_catalog.pg_language AS proc_lang
			ON pg_proc.prolang = proc_lang.oid
		WHERE proc_namespace.nspname NOT IN ('pg_catalog', 'information_schema')`)
	if err != nil {
		return fmt.Errorf("reading the routines of the migrated database: %w", err)
	}
	byName := make(map[string]validatedRoutine)
	for rows.Next() {
		var schemaName, name, identityArguments string
		var r validatedRoutine
		if err := rows.Scan(&schemaName, &name, &identityArguments, &r.oid, &r.validator); err != nil {
			rows.Close()
			return fmt.Errorf("reading the routines of the migrated database: %w", err)
		}
		byName[schema.BuildProcName(name, identityArguments, schemaName).GetFQEscapedName()] = r
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("reading the routines of the migrated database: %w", err)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the routines of the migrated database: %w", err)
	}

	for _, routine := range routines {
		r, ok := byName[routine.GetFQEscapedName()]
		if !ok {
			return fmt.Errorf("routine %s, which the plan creates, is not in the migrated database", routine.GetFQEscapedName())
		}
		if r.validator == "" {
			continue
		}
		// The validator's name comes from the catalog as a regproc, which PostgreSQL quotes.
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("SELECT %s($1::pg_catalog.oid)", r.validator), r.oid); err != nil {
			return fmt.Errorf("checking the body of %s: %w", routine.GetFQEscapedName(), err)
		}
	}
	return nil
}
