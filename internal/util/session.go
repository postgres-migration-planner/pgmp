package util

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"
)

// WithOwnSession runs fn on a connection of the pool and closes the connection afterwards. A pooled connection
// keeps its session settings for whoever gets it next, so everything that changes one runs here.
func WithOwnSession(ctx context.Context, pool *sql.DB, fn func(conn *sql.Conn) error) error {
	conn, err := pool.Conn(ctx)
	if err != nil {
		return fmt.Errorf("getting connection from pool: %w", err)
	}
	defer func() {
		// The pool drops a connection that reports ErrBadConn.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	return fn(conn)
}

// WithStatementTimeout is WithOwnSession for statements that each take at most the timeout. The statement that
// sets it is not bounded by it.
func WithStatementTimeout(ctx context.Context, pool *sql.DB, timeout time.Duration, fn func(conn *sql.Conn) error) error {
	return WithOwnSession(ctx, pool, func(conn *sql.Conn) error {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION statement_timeout = %d", timeout.Milliseconds())); err != nil {
			return fmt.Errorf("setting statement timeout: %w", err)
		}
		return fn(conn)
	})
}
