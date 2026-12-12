package security

import (
	"context"
	"strings"

	"ni-sourcebucket/internal/domain"
)

func (s *Service) ListProjects(ctx context.Context, actor Actor) ([]domain.Project, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	user, policy, err := s.validateActor(ctx, tx, actor)
	if err != nil {
		return nil, err
	}
	if actor.source == AuthAPIKey {
		if err := s.authorizeTx(ctx, tx, actor, ActionProjectsRead, "", actor.ip, false); err != nil {
			return nil, err
		}
		projects, err := s.store.Repository(tx).ListProjectsByIDs(ctx, policy.ProjectIDs)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return projects, nil
	}
	owner := ""
	if user.Role != "admin" {
		owner = user.ID
	}
	projects, err := s.store.Repository(tx).ListProjects(ctx, owner)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return projects, nil
}

func (s *Service) GetProject(ctx context.Context, actor Actor, id string) (domain.Project, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Project{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionProjectsRead, id, actor.ip, true); err != nil {
		return domain.Project{}, err
	}
	p, err := s.store.Repository(tx).GetProject(ctx, id)
	if err != nil {
		return p, mapDBError(err)
	}
	if err := tx.Commit(); err != nil {
		return p, err
	}
	return p, nil
}

func (s *Service) CreateProject(ctx context.Context, actor Actor, project domain.Project) (domain.Project, error) {
	var valid bool
	project.Loaders, valid = domain.NormalizeCompatibility(project.Loaders, true)
	if !valid {
		return domain.Project{}, ErrInvalid
	}
	project.MCVersions, valid = domain.NormalizeCompatibility(project.MCVersions, false)
	if !valid {
		return domain.Project{}, ErrInvalid
	}
	project.Name = strings.TrimSpace(project.Name)
	project.Slug = strings.TrimSpace(project.Slug)
	if project.ID == "" {
		var err error
		project.ID, err = newID("prj_")
		if err != nil {
			return domain.Project{}, err
		}
	}
	if project.Name == "" || len(project.Name) > 200 || project.Slug == "" || len(project.Slug) > 100 || strings.ContainsAny(project.Slug, " /\\\t\r\n") {
		return domain.Project{}, ErrInvalid
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Project{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionProjectsWrite, "", actor.ip, true); err != nil {
		return domain.Project{}, err
	}
	if project.CreatedAt == 0 {
		project.CreatedAt = s.now().Unix()
	}
	project.UpdatedAt = project.CreatedAt
	if err := s.store.Repository(tx).CreateProject(ctx, actor.ID, project); err != nil {
		return domain.Project{}, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "project.create", project.ID, actor.ip, 201, s.now().Unix()); err != nil {
		return domain.Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Project{}, err
	}
	return s.store.GetProject(ctx, project.ID)
}

func (s *Service) UpdateProject(ctx context.Context, actor Actor, id string, project domain.Project) (domain.Project, error) {
	var valid bool
	project.Loaders, valid = domain.NormalizeCompatibility(project.Loaders, true)
	if !valid {
		return domain.Project{}, ErrInvalid
	}
	project.MCVersions, valid = domain.NormalizeCompatibility(project.MCVersions, false)
	if !valid {
		return domain.Project{}, ErrInvalid
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Project{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionProjectsWrite, id, actor.ip, true); err != nil {
		return domain.Project{}, err
	}
	old, err := s.store.Repository(tx).GetProject(ctx, id)
	if err != nil {
		return domain.Project{}, mapDBError(err)
	}
	project.ID = id
	if project.Slug == "" {
		project.Slug = old.Slug
	}
	if project.Name == "" {
		project.Name = old.Name
	}
	if project.CreatedAt == 0 {
		project.CreatedAt = old.CreatedAt
	}
	project.UpdatedAt = s.now().Unix()
	if project.Name == "" || len(project.Name) > 200 || len(project.Slug) > 100 || strings.ContainsAny(project.Slug, " /\\\t\r\n") {
		return domain.Project{}, ErrInvalid
	}
	if err := s.store.Repository(tx).UpdateProject(ctx, project); err != nil {
		return domain.Project{}, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "project.update", id, actor.ip, 200, s.now().Unix()); err != nil {
		return domain.Project{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Project{}, err
	}
	return s.store.GetProject(ctx, id)
}

func (s *Service) DeleteProject(ctx context.Context, actor Actor, id string) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionProjectsDelete, id, actor.ip, true); err != nil {
		return err
	}
	if err := s.store.Repository(tx).DeleteProject(ctx, id); err != nil {
		return mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "project.delete", id, actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) CreateVersion(ctx context.Context, actor Actor, projectID string, version domain.Version) (domain.Version, error) {
	version.ProjectID = projectID
	var valid bool
	version.VersionNumber, valid = domain.NormalizeReleaseVersion(version.VersionNumber)
	if !valid {
		return domain.Version{}, ErrInvalid
	}
	if version.Filename != "" {
		version.Filename, valid = domain.NormalizeFilename(version.Filename)
		if !valid {
			return domain.Version{}, ErrInvalid
		}
	}
	version.Loaders, valid = domain.NormalizeCompatibility(version.Loaders, true)
	if !valid {
		return domain.Version{}, ErrInvalid
	}
	version.MCVersions, valid = domain.NormalizeCompatibility(version.MCVersions, false)
	if !valid {
		return domain.Version{}, ErrInvalid
	}
	if version.ID == "" {
		var err error
		version.ID, err = newID("ver_")
		if err != nil {
			return domain.Version{}, err
		}
	}
	if strings.TrimSpace(version.Name) == "" || strings.TrimSpace(version.VersionNumber) == "" || len(version.Name) > 200 || len(version.VersionNumber) > 100 || version.Size < 0 {
		return domain.Version{}, ErrInvalid
	}
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Version{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsWrite, projectID, actor.ip, true); err != nil {
		return domain.Version{}, err
	}
	if version.CreatedAt == 0 {
		version.CreatedAt = s.now().Unix()
	}
	if err := s.store.Repository(tx).CreateVersion(ctx, version); err != nil {
		return domain.Version{}, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "version.create", version.ID, actor.ip, 201, s.now().Unix()); err != nil {
		return domain.Version{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Version{}, err
	}
	return s.store.GetVersion(ctx, version.ID)
}

func (s *Service) GetVersion(ctx context.Context, actor Actor, projectID, versionID string) (domain.Version, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Version{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsRead, projectID, actor.ip, true); err != nil {
		return domain.Version{}, err
	}
	v, err := s.store.Repository(tx).GetVersion(ctx, versionID)
	if err != nil {
		return v, mapDBError(err)
	}
	if v.ProjectID != projectID {
		return domain.Version{}, ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return v, err
	}
	return v, nil
}

func (s *Service) ListVersions(ctx context.Context, actor Actor, projectID string) ([]domain.Version, error) {
	return s.listVersions(ctx, actor, projectID, false)
}

// ListPublishedVersions uses the same authorization transaction as ListVersions.
func (s *Service) ListPublishedVersions(ctx context.Context, actor Actor, projectID string) ([]domain.Version, error) {
	return s.listVersions(ctx, actor, projectID, true)
}

func (s *Service) listVersions(ctx context.Context, actor Actor, projectID string, publishedOnly bool) ([]domain.Version, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsRead, projectID, actor.ip, true); err != nil {
		return nil, err
	}
	repo := s.store.Repository(tx)
	var items []domain.Version
	if publishedOnly {
		items, err = repo.ListPublishedVersions(ctx, projectID)
	} else {
		items, err = repo.ListVersions(ctx, projectID)
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Service) PublishVersion(ctx context.Context, actor Actor, projectID, versionID string) (domain.Version, error) {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return domain.Version{}, err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsWrite, projectID, actor.ip, true); err != nil {
		return domain.Version{}, err
	}
	if err := s.store.Repository(tx).PublishVersion(ctx, projectID, versionID); err != nil {
		return domain.Version{}, mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "version.publish", versionID, actor.ip, 200, s.now().Unix()); err != nil {
		return domain.Version{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Version{}, err
	}
	return s.store.GetVersion(ctx, versionID)
}

func (s *Service) DeleteVersion(ctx context.Context, actor Actor, projectID, versionID string) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionVersionsDelete, projectID, actor.ip, true); err != nil {
		return err
	}
	if err := s.store.Repository(tx).DeleteVersion(ctx, projectID, versionID); err != nil {
		return mapDBError(err)
	}
	if err := insertAudit(ctx, tx, actor.ID, "version.delete", versionID, actor.ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) RecordDownload(ctx context.Context, actor Actor, projectID, versionID, ip string) error {
	tx, err := s.store.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.authorizeTx(ctx, tx, actor, ActionDownload, projectID, ip, true); err != nil {
		return err
	}
	if err := s.store.Repository(tx).IsPublishedVersion(ctx, projectID, versionID); err != nil {
		return mapDBError(err)
	}
	if err := s.store.Repository(tx).RecordDownload(ctx, versionID); err != nil {
		return err
	}
	if err := insertAudit(ctx, tx, actor.ID, "version.download", versionID, ip, 200, s.now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}
