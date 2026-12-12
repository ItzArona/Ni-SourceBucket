package security

import (
	"context"
	"database/sql"
	"errors"

	"ni-sourcebucket/internal/domain"
)

// AddVersionReplica rechecks the live actor and row after network I/O. Merging
// inside this transaction preserves concurrent copies and cannot resurrect deletes.
func (s *Service) AddVersionReplica(ctx context.Context, actor Actor, projectID, versionID string, replica domain.StoredObject) (domain.Version, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Version{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsWrite, projectID, actor.ip, true); err != nil {
		return domain.Version{}, err
	}
	repo := s.store.Repository(tx)
	v, err := repo.GetVersion(ctx, versionID)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Version{}, ErrNotFound
	}
	if err != nil {
		return domain.Version{}, mapDBError(err)
	}
	if v.ProjectID != projectID {
		return domain.Version{}, ErrNotFound
	}
	if replica.Size != v.Size || replica.Backend == "" || len(replica.Replicas) != 0 {
		return domain.Version{}, ErrInvalid
	}
	for _, existing := range v.Storage.Objects() {
		if existing.Backend == replica.Backend {
			return domain.Version{}, ErrConflict
		}
	}
	v.Storage.Replicas = append(v.Storage.Replicas, replica)
	v.StorageBackends = v.Storage.Backends()
	if err := repo.UpdateVersionStorage(ctx, v); err != nil {
		return domain.Version{}, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "version.sync", versionID, actor.ip, 200, s.now().Unix()); err != nil {
		return domain.Version{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Version{}, err
	}
	return v, nil
}
