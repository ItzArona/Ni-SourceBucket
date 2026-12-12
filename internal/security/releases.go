package security

import (
	"context"
	"ni-sourcebucket/internal/domain"
)

// ReserveRelease commits the duplicate guard before any remote provider is called.
// Reservations deliberately do not expire: a slow/crashed remote write must never
// permit another writer to reuse its name. Recovery can safely retry a new name.
func (s *Service) ReserveRelease(ctx context.Context, actor Actor, v domain.Version) error {
	if _, ok := domain.NormalizeFilename(v.Filename); !ok {
		return ErrInvalid
	}
	if _, ok := domain.NormalizeReleaseVersion(v.VersionNumber); !ok {
		return ErrInvalid
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsWrite, v.ProjectID, actor.ip, true); err != nil {
		return err
	}
	if err := s.store.Repository(tx).ReserveRelease(ctx, v, s.now().Unix()); err != nil {
		return mapDBError(err)
	}
	return tx.Commit()
}

func (s *Service) UpdateVersionDetails(ctx context.Context, actor Actor, projectID, versionID string, update func(domain.Version) (domain.Version, error)) (domain.Version, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Version{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsWrite, projectID, actor.ip, true); err != nil {
		return domain.Version{}, err
	}
	v, err := s.store.Repository(tx).GetVersion(ctx, versionID)
	if err != nil {
		return domain.Version{}, mapDBError(err)
	}
	if v.ProjectID != projectID {
		return domain.Version{}, ErrNotFound
	}
	v, err = update(v)
	if err != nil {
		return domain.Version{}, ErrInvalid
	}
	if err := s.store.Repository(tx).UpdateVersionDetails(ctx, v); err != nil {
		return domain.Version{}, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "version.update", versionID, actor.ip, 200, s.now().Unix()); err != nil {
		return domain.Version{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Version{}, err
	}
	return v, nil
}
