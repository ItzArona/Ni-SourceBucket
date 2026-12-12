package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"ni-sourcebucket/internal/domain"
)

var fallbackReleaseMu sync.Mutex

func (a *SecurityAdapter) reserveRelease(ctx context.Context, version domain.Version) (func(), error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := a.service.ReserveRelease(ctx, actor, version); err != nil {
		return nil, securityError(err)
	}
	return func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = a.store.ReleaseReservation(cleanup, version.ID)
	}, nil
}

func (s *Server) reserveRelease(ctx context.Context, version domain.Version) (func(), error) {
	if repo, ok := s.repo.(interface {
		reserveRelease(context.Context, domain.Version) (func(), error)
	}); ok {
		return repo.reserveRelease(ctx, version)
	}
	// Test/custom repositories without durable reservations still serialize their
	// preflight and publish; production uses the cross-process SQLite reservation.
	fallbackReleaseMu.Lock()
	versions, err := s.repo.ListVersions(ctx, version.ProjectID)
	if err == nil {
		filenameExists := false
		for _, old := range versions {
			if domain.CanonicalReleaseKey(old.VersionNumber) == domain.CanonicalReleaseKey(version.VersionNumber) {
				err = &domain.ReleaseConflict{Code: "VERSION_EXISTS"}
				break
			}
			if domain.CanonicalReleaseKey(old.Filename) == domain.CanonicalReleaseKey(version.Filename) {
				filenameExists = true
			}
		}
		if err == nil && filenameExists {
			err = &domain.ReleaseConflict{Code: "FILENAME_EXISTS"}
		}
	}
	if err != nil {
		fallbackReleaseMu.Unlock()
		return nil, err
	}
	return fallbackReleaseMu.Unlock, nil
}

func releaseError(w http.ResponseWriter, err error) {
	if code := domain.ConflictCode(err); code != "" {
		message := "Release version already exists; increment version_number before uploading."
		if code == "FILENAME_EXISTS" {
			message = "Filename already exists in this project; choose a new filename and increment version_number."
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": message, "code": code, "type": code, "suggestion": "Increment version_number and use a new filename; existing files are never overwritten."})
		return
	}
	respondError(w, err)
}

type versionPatch struct {
	Name       *string   `json:"name"`
	Channel    *string   `json:"channel"`
	Changelog  *string   `json:"changelog"`
	MCVersions *[]string `json:"mc_versions"`
	Loaders    *[]string `json:"loaders"`
}

func (p versionPatch) apply(v domain.Version) (domain.Version, error) {
	if p.Name != nil {
		v.Name = *p.Name
	}
	if p.Channel != nil {
		v.Channel = *p.Channel
	}
	if p.Changelog != nil {
		v.Changelog = *p.Changelog
	}
	var ok bool
	if p.MCVersions != nil {
		v.MCVersions, ok = domain.NormalizeCompatibility(*p.MCVersions, false)
		if !ok {
			return v, ErrInvalid
		}
	}
	if p.Loaders != nil {
		v.Loaders, ok = domain.NormalizeCompatibility(*p.Loaders, true)
		if !ok {
			return v, ErrInvalid
		}
	}
	if p.Name != nil && strings.TrimSpace(v.Name) != v.Name || !domain.ValidLabel(v.Name, 200) || !validText(v.Changelog, 64<<10) || (v.Channel != "release" && v.Channel != "beta" && v.Channel != "alpha") {
		return v, ErrInvalid
	}
	return v, nil
}

func (a *SecurityAdapter) patchVersion(ctx context.Context, projectID, versionID string, patch versionPatch) (domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.Version{}, err
	}
	v, err := a.service.UpdateVersionDetails(ctx, actor, projectID, versionID, patch.apply)
	return v, securityError(err)
}

func (s *Server) updateVersion(w http.ResponseWriter, r *http.Request, v domain.Version) {
	var patch versionPatch
	if !decodeJSON(w, r, &patch) {
		return
	}
	repo, ok := s.repo.(interface {
		patchVersion(context.Context, string, string, versionPatch) (domain.Version, error)
	})
	if !ok {
		fail(w, http.StatusServiceUnavailable, "version editing unavailable")
		return
	}
	updated, err := repo.patchVersion(r.Context(), v.ProjectID, v.ID, patch)
	if err != nil {
		releaseError(w, err)
		return
	}
	success(w, http.StatusOK, updated)
}

func (a *SecurityAdapter) releaseDefaults(ctx context.Context, projectID string) (domain.Project, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.Project{}, err
	}
	principal, _ := requestPrincipal(ctx)
	if err := a.service.Authorize(ctx, actor, "versions:write", projectID, principal.ip); err != nil {
		return domain.Project{}, securityError(err)
	}
	p, err := a.store.GetProject(ctx, projectID)
	return p, securityError(err)
}
func (s *Server) releaseDefaults(ctx context.Context, projectID string) (domain.Project, error) {
	if repo, ok := s.repo.(interface {
		releaseDefaults(context.Context, string) (domain.Project, error)
	}); ok {
		return repo.releaseDefaults(ctx, projectID)
	}
	return s.repo.GetProject(ctx, projectID)
}
func projectCompatibilityMatches(p domain.Project, mc, loader string) bool {
	matches := func(values, aggregate []string, value string) bool {
		if value == "" {
			return true
		}
		for _, item := range append(append([]string{}, values...), aggregate...) {
			if strings.EqualFold(item, value) {
				return true
			}
		}
		return false
	}
	return matches(p.MCVersions, p.AggregateMCVersions, mc) && matches(p.Loaders, p.AggregateLoaders, loader)
}
