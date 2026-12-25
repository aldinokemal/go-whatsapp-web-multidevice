package chatstorage

import (
	"context"
	"database/sql"
	"strings"
)

// sqlTemplate accepts literals and repository-owned fragments. An ordinary
// string (such as a request field) cannot be passed as SQL by accident.
type sqlTemplate string

func joinSQL(parts []sqlTemplate, separator sqlTemplate) sqlTemplate {
	var b strings.Builder
	for i, part := range parts {
		if i > 0 {
			b.WriteString(string(separator))
		}
		b.WriteString(string(part))
	}
	return sqlTemplate(b.String())
}

// A statement contains only the dialect-specific SQL. Values are always
// passed separately to database/sql, including inside transactions.
type statement struct{ text string }

type sqlRunner interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func (s statement) exec(db sqlRunner, args ...any) (sql.Result, error) {
	return db.Exec(s.text, args...)
}

func (s statement) query(db sqlRunner, args ...any) (*sql.Rows, error) {
	return db.Query(s.text, args...)
}

func (s statement) row(db sqlRunner, args ...any) *sql.Row {
	return db.QueryRow(s.text, args...)
}

func (s statement) execContext(ctx context.Context, db sqlRunner, args ...any) (sql.Result, error) {
	return db.ExecContext(ctx, s.text, args...)
}

func (s statement) rowContext(ctx context.Context, db *sql.DB, args ...any) *sql.Row {
	return db.QueryRowContext(ctx, s.text, args...)
}

func (s statement) queryContext(ctx context.Context, db sqlRunner, args ...any) (*sql.Rows, error) {
	return db.QueryContext(ctx, s.text, args...)
}

// execCached reuses a prepared write across calls. Only use it for fixed SQL
// such as single-row upserts, since the database keeps each statement until close.
func (s statement) execCached(ctx context.Context, r *SQLRepository, args ...any) error {
	cached, ok := r.statements.Load(s.text)
	if !ok {
		stmt, err := r.db.PrepareContext(ctx, s.text)
		if err != nil {
			return err
		}
		cached, ok = r.statements.LoadOrStore(s.text, stmt)
		if ok {
			_ = stmt.Close()
		}
	}
	_, err := cached.(*sql.Stmt).ExecContext(ctx, args...)
	return err
}

func (s statement) prepare(ctx context.Context, tx *sql.Tx) (*sql.Stmt, error) {
	return tx.PrepareContext(ctx, s.text)
}
