package database

import (
	"context"
	"database/sql"
)

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Repository is a trusted data repository bound to the caller's transaction.
// It does not own the transaction, and never opens another connection while a
// single-connection Store transaction is in progress.
type Repository struct{ executor executor }

func (s *Store) Repository(tx *sql.Tx) *Repository {
	if tx != nil {
		return &Repository{executor: tx}
	}
	return &Repository{executor: s.db}
}
