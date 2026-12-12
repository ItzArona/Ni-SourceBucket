package database

import (
	"context"
	"database/sql"
	"encoding/json"

	"ni-sourcebucket/internal/domain"
)

func (r *Repository) CreateProject(ctx context.Context, ownerID string, p domain.Project) error {
	loaders, mc, err := compatibilityJSON(p.Loaders, p.MCVersions)
	if err != nil {
		return err
	}
	tags, err := json.Marshal(p.Tags)
	if err != nil {
		return err
	}
	_, err = r.executor.ExecContext(ctx, `INSERT INTO projects(id,owner_id,slug,name,summary,description,type,icon,tags_json,created_at,updated_at,downloads,loaders_json,mc_versions_json) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, p.ID, ownerID, p.Slug, p.Name, p.Summary, p.Description, p.Type, p.Icon, string(tags), p.CreatedAt, p.UpdatedAt, p.Downloads, loaders, mc)
	return err
}

const projectColumns = `id,slug,name,summary,description,type,icon,tags_json,created_at,updated_at,downloads,(SELECT COUNT(*) FROM versions WHERE project_id=projects.id),loaders_json,mc_versions_json,
(SELECT COALESCE(json_group_array(value),'[]') FROM (SELECT DISTINCT j.value AS value FROM versions v,json_each(v.mc_versions_json) j WHERE v.project_id=projects.id AND v.published=1 ORDER BY j.value)),
(SELECT COALESCE(json_group_array(value),'[]') FROM (SELECT DISTINCT j.value AS value FROM versions v,json_each(v.loaders_json) j WHERE v.project_id=projects.id AND v.published=1 ORDER BY j.value))`

type scanner interface{ Scan(...any) error }

func scanProject(row scanner) (domain.Project, error) {
	var p domain.Project
	var tags, loaders, mc, aggregateMC, aggregateLoaders string
	if err := row.Scan(&p.ID, &p.Slug, &p.Name, &p.Summary, &p.Description, &p.Type, &p.Icon, &tags, &p.CreatedAt, &p.UpdatedAt, &p.Downloads, &p.VersionCount, &loaders, &mc, &aggregateMC, &aggregateLoaders); err != nil {
		return p, err
	}
	if err := json.Unmarshal([]byte(tags), &p.Tags); err != nil {
		return p, err
	}
	if p.Tags == nil {
		p.Tags = []string{}
	}
	for _, field := range []struct {
		raw    string
		target *[]string
	}{{loaders, &p.Loaders}, {mc, &p.MCVersions}, {aggregateMC, &p.AggregateMCVersions}, {aggregateLoaders, &p.AggregateLoaders}} {
		if err := json.Unmarshal([]byte(field.raw), field.target); err != nil {
			return p, err
		}
		if *field.target == nil {
			*field.target = []string{}
		}
	}
	return p, nil
}

func (r *Repository) GetProject(ctx context.Context, id string) (domain.Project, error) {
	return scanProject(r.executor.QueryRowContext(ctx, "SELECT "+projectColumns+" FROM projects WHERE id=?", id))
}

func (r *Repository) ListProjects(ctx context.Context, ownerID string) ([]domain.Project, error) {
	query := "SELECT " + projectColumns + " FROM projects"
	args := []any{}
	if ownerID != "" {
		query += " WHERE owner_id=?"
		args = append(args, ownerID)
	}
	rows, err := r.executor.QueryContext(ctx, query+" ORDER BY updated_at DESC,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Project{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func requireAffected(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func (r *Repository) UpdateProject(ctx context.Context, p domain.Project) error {
	loaders, mc, err := compatibilityJSON(p.Loaders, p.MCVersions)
	if err != nil {
		return err
	}
	tags, err := json.Marshal(p.Tags)
	if err != nil {
		return err
	}
	return requireAffected(r.executor.ExecContext(ctx, `UPDATE projects SET slug=?,name=?,summary=?,description=?,type=?,icon=?,tags_json=?,updated_at=?,loaders_json=?,mc_versions_json=? WHERE id=?`, p.Slug, p.Name, p.Summary, p.Description, p.Type, p.Icon, string(tags), p.UpdatedAt, loaders, mc, p.ID))
}
func (r *Repository) DeleteProject(ctx context.Context, id string) error {
	return requireAffected(r.executor.ExecContext(ctx, "DELETE FROM projects WHERE id=?", id))
}

func (r *Repository) CreateVersion(ctx context.Context, v domain.Version) error {
	if err := r.CheckReleaseConflict(ctx, v); err != nil {
		return err
	}
	loaders, _ := json.Marshal(v.Loaders)
	mc, _ := json.Marshal(v.MCVersions)
	metadata, err := json.Marshal(v.Metadata)
	if err != nil {
		return err
	}
	stored, err := json.Marshal(v.Storage)
	if err != nil {
		return err
	}
	_, err = r.executor.ExecContext(ctx, `INSERT INTO versions(id,project_id,name,version_number,channel,changelog,filename,size,sha1,sha512,loaders_json,mc_versions_json,metadata_json,storage_json,backend,created_at,downloads,published) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,0)`, v.ID, v.ProjectID, v.Name, v.VersionNumber, v.Channel, v.Changelog, v.Filename, v.Size, v.SHA1, v.SHA512, string(loaders), string(mc), string(metadata), string(stored), v.Backend, v.CreatedAt, v.Downloads)
	return err
}

const versionColumns = `id,project_id,name,version_number,channel,changelog,filename,size,sha1,sha512,loaders_json,mc_versions_json,metadata_json,storage_json,backend,created_at,downloads`

func scanVersion(row scanner) (domain.Version, error) {
	var v domain.Version
	var loaders, mc, metadata, storage string
	if err := row.Scan(&v.ID, &v.ProjectID, &v.Name, &v.VersionNumber, &v.Channel, &v.Changelog, &v.Filename, &v.Size, &v.SHA1, &v.SHA512, &loaders, &mc, &metadata, &storage, &v.Backend, &v.CreatedAt, &v.Downloads); err != nil {
		return v, err
	}
	for _, item := range []struct {
		raw    string
		target any
	}{{loaders, &v.Loaders}, {mc, &v.MCVersions}, {metadata, &v.Metadata}, {storage, &v.Storage}} {
		if err := json.Unmarshal([]byte(item.raw), item.target); err != nil {
			return v, err
		}
	}
	if v.Loaders == nil {
		v.Loaders = []string{}
	}
	if v.MCVersions == nil {
		v.MCVersions = []string{}
	}
	v.StorageBackends = v.Storage.Backends()
	return v, nil
}

func (r *Repository) GetVersion(ctx context.Context, id string) (domain.Version, error) {
	return scanVersion(r.executor.QueryRowContext(ctx, "SELECT "+versionColumns+" FROM versions WHERE id=?", id))
}

func (r *Repository) ListVersions(ctx context.Context, projectID string) ([]domain.Version, error) {
	return r.listVersions(ctx, projectID, false)
}

func (r *Repository) ListPublishedVersions(ctx context.Context, projectID string) ([]domain.Version, error) {
	return r.listVersions(ctx, projectID, true)
}

func (r *Repository) listVersions(ctx context.Context, projectID string, publishedOnly bool) ([]domain.Version, error) {
	query := "SELECT " + versionColumns + " FROM versions WHERE project_id=?"
	if publishedOnly {
		query += " AND published=1"
	}
	query += " ORDER BY created_at DESC,id"
	rows, err := r.executor.QueryContext(ctx, query, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Version{}
	// Scan complete rows: nested queries would deadlock on one connection.
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (r *Repository) PublishVersion(ctx context.Context, projectID, versionID string) error {
	return requireAffected(r.executor.ExecContext(ctx, "UPDATE versions SET published=1 WHERE id=? AND project_id=?", versionID, projectID))
}
func (r *Repository) DeleteVersion(ctx context.Context, projectID, versionID string) error {
	return requireAffected(r.executor.ExecContext(ctx, "DELETE FROM versions WHERE id=? AND project_id=?", versionID, projectID))
}
func (r *Repository) IsPublishedVersion(ctx context.Context, projectID, versionID string) error {
	var found int
	return r.executor.QueryRowContext(ctx, "SELECT 1 FROM versions WHERE id=? AND project_id=? AND published=1", versionID, projectID).Scan(&found)
}
func (r *Repository) RecordDownload(ctx context.Context, versionID string) error {
	var projectID string
	if err := r.executor.QueryRowContext(ctx, "SELECT project_id FROM versions WHERE id=? AND published=1", versionID).Scan(&projectID); err != nil {
		return err
	}
	if _, err := r.executor.ExecContext(ctx, "UPDATE versions SET downloads=downloads+1 WHERE id=?", versionID); err != nil {
		return err
	}
	_, err := r.executor.ExecContext(ctx, "UPDATE projects SET downloads=downloads+1 WHERE id=?", projectID)
	return err
}

func (s *Store) CreateProject(ctx context.Context, ownerID string, p domain.Project) error {
	return s.Repository(nil).CreateProject(ctx, ownerID, p)
}
func (s *Store) GetProject(ctx context.Context, id string) (domain.Project, error) {
	return s.Repository(nil).GetProject(ctx, id)
}
func (s *Store) ListProjects(ctx context.Context, ownerID string) ([]domain.Project, error) {
	return s.Repository(nil).ListProjects(ctx, ownerID)
}
func (s *Store) UpdateProject(ctx context.Context, p domain.Project) error {
	return s.Repository(nil).UpdateProject(ctx, p)
}
func (s *Store) DeleteProject(ctx context.Context, id string) error {
	return s.Repository(nil).DeleteProject(ctx, id)
}
func (s *Store) CreateVersion(ctx context.Context, v domain.Version) error {
	return s.Repository(nil).CreateVersion(ctx, v)
}
func (s *Store) GetVersion(ctx context.Context, id string) (domain.Version, error) {
	return s.Repository(nil).GetVersion(ctx, id)
}
func (s *Store) ListVersions(ctx context.Context, projectID string) ([]domain.Version, error) {
	return s.Repository(nil).ListVersions(ctx, projectID)
}
func (s *Store) PublishVersion(ctx context.Context, projectID, versionID string) error {
	return s.Repository(nil).PublishVersion(ctx, projectID, versionID)
}
func (s *Store) DeleteVersion(ctx context.Context, projectID, versionID string) error {
	return s.Repository(nil).DeleteVersion(ctx, projectID, versionID)
}
func (s *Store) IsPublishedVersion(ctx context.Context, projectID, versionID string) error {
	return s.Repository(nil).IsPublishedVersion(ctx, projectID, versionID)
}
func (s *Store) RecordDownload(ctx context.Context, versionID string) error {
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.Repository(tx).RecordDownload(ctx, versionID); err != nil {
		return err
	}
	return tx.Commit()
}
