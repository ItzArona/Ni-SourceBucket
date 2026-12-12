package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CurseForgeID allocates a stable positive numeric compatibility ID for a local
// project or file without replacing its native opaque identifier.
func (s *Store) CurseForgeID(ctx context.Context, kind, nativeID string) (int64, error) {
	if s == nil || s.db == nil || (kind != "project" && kind != "file") || nativeID == "" {
		return 0, errors.New("invalid compatibility identifier")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT numeric_id FROM curseforge_ids WHERE kind=? AND native_id=?`, kind, nativeID).Scan(&id)
	if err == nil {
		if id <= 0 || id > 2147483647 {
			return 0, errors.New("compatibility identifier is outside int32 range")
		}
		return id, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO curseforge_ids(kind,native_id) VALUES(?,?)`, kind, nativeID)
	if err != nil {
		return 0, fmt.Errorf("allocate compatibility identifier: %w", err)
	}
	id, err = result.LastInsertId()
	if err != nil {
		return 0, err
	}
	if id <= 0 || id > 2147483647 {
		return 0, errors.New("compatibility identifier space exhausted")
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}
