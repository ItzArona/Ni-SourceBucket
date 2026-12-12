package database

import (
	"context"
	"encoding/json"
	"strings"

	"ni-sourcebucket/internal/domain"
)

// CheckReleaseConflict runs inside the caller's IMMEDIATE transaction. Historical
// duplicates remain untouched; every future write compares the canonical keys.
func (r *Repository) CheckReleaseConflict(ctx context.Context, v domain.Version) error {
	rows, err := r.executor.QueryContext(ctx, `SELECT id,version_number,filename FROM versions WHERE project_id=? UNION ALL SELECT id,version_key,filename_key FROM release_reservations WHERE project_id=?`, v.ProjectID, v.ProjectID)
	if err != nil {
		return err
	}
	defer rows.Close()
	versionKey, filenameKey := domain.CanonicalReleaseKey(v.VersionNumber), domain.CanonicalReleaseKey(v.Filename)
	filenameExists := false
	for rows.Next() {
		var id, version, filename string
		if err := rows.Scan(&id, &version, &filename); err != nil {
			return err
		}
		if id == v.ID {
			continue
		}
		if domain.CanonicalReleaseKey(version) == versionKey {
			return &domain.ReleaseConflict{Code: "VERSION_EXISTS"}
		}
		if filenameKey != "" && domain.CanonicalReleaseKey(filename) == filenameKey {
			filenameExists = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if filenameExists {
		return &domain.ReleaseConflict{Code: "FILENAME_EXISTS"}
	}
	return nil
}

func (r *Repository) ReserveRelease(ctx context.Context, v domain.Version, now int64) error {
	if err := r.CheckReleaseConflict(ctx, v); err != nil {
		return err
	}
	_, err := r.executor.ExecContext(ctx, `INSERT INTO release_reservations(id,project_id,version_key,filename_key,created_at) VALUES(?,?,?,?,?)`, v.ID, v.ProjectID, domain.CanonicalReleaseKey(v.VersionNumber), domain.CanonicalReleaseKey(v.Filename), now)
	return err
}

func (s *Store) ReleaseReservation(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM release_reservations WHERE id=?", id)
	return err
}

func (r *Repository) UpdateVersionDetails(ctx context.Context, v domain.Version) error {
	loaders, mc, err := compatibilityJSON(v.Loaders, v.MCVersions)
	if err != nil {
		return err
	}
	return requireAffected(r.executor.ExecContext(ctx, `UPDATE versions SET name=?,channel=?,changelog=?,loaders_json=?,mc_versions_json=? WHERE id=? AND project_id=?`, strings.TrimSpace(v.Name), v.Channel, v.Changelog, loaders, mc, v.ID, v.ProjectID))
}

func compatibilityJSON(loaders, mc []string) (string, string, error) {
	if loaders == nil {
		loaders = []string{}
	}
	if mc == nil {
		mc = []string{}
	}
	l, err := json.Marshal(loaders)
	if err != nil {
		return "", "", err
	}
	m, err := json.Marshal(mc)
	return string(l), string(m), err
}
