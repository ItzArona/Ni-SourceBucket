package database

import (
	"context"
	"encoding/json"

	"ni-sourcebucket/internal/domain"
)

func (r *Repository) UpdateVersionStorage(ctx context.Context, v domain.Version) error {
	encoded, err := json.Marshal(v.Storage)
	if err != nil {
		return err
	}
	return requireAffected(r.executor.ExecContext(ctx, "UPDATE versions SET storage_json=? WHERE id=? AND project_id=?", string(encoded), v.ID, v.ProjectID))
}
