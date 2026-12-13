package server

import (
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/storage"
)

type backendAvailability interface {
	AvailableBackends() []string
	BackendAvailable(string) bool
}

func storageWriteFailure(w http.ResponseWriter, err error, fallback string) {
	for _, stage := range []error{
		storage.ErrGitHubRepository, storage.ErrGitHubBranch, storage.ErrGitHubRelease,
		storage.ErrGitHubUpload, storage.ErrGitHubAsset,
		storage.ErrCNBRepository, storage.ErrCNBRelease, storage.ErrCNBUploadURL,
		storage.ErrCNBUpload, storage.ErrCNBConfirm, storage.ErrCNBReadback,
	} {
		if errors.Is(err, stage) {
			fail(w, http.StatusBadGateway, stage.Error())
			return
		}
	}
	fail(w, http.StatusBadGateway, fallback)
}

func (s *Server) availableBackends() []string {
	if provider, ok := s.blobs.(backendAvailability); ok {
		return provider.AvailableBackends()
	}
	return []string{"local"}
}

func (s *Server) backendAvailable(backend string) bool {
	if provider, ok := s.blobs.(backendAvailability); ok {
		return provider.BackendAvailable(backend)
	}
	return s.blobs != nil
}

func (s *Server) storageOptions(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodGet) {
		return
	}
	backends := s.availableBackends()
	selected := "local"
	if s.cfg != nil {
		selected = s.cfg.Runtime().DefaultStorage
	}
	if !s.backendAvailable(selected) {
		selected = "local"
	}
	success(w, 200, map[string]any{"backends": backends, "default_storage": selected})
}

func (s *Server) openVersion(ctx context.Context, v domain.Version) (io.ReadCloser, int64, string, error) {
	priority := "local"
	if s.cfg != nil {
		priority = s.cfg.Runtime().DownloadPriority
	}
	for _, object := range storage.OrderedObjects(v.Storage, priority) {
		if ctx.Err() != nil {
			return nil, 0, "", ctx.Err()
		}
		reader, size, err := s.blobs.Open(ctx, object)
		if err == nil && size == v.Size && size >= 0 {
			return reader, size, object.Backend, nil
		}
		if reader != nil {
			reader.Close()
		}
	}
	return nil, 0, "", errors.New("no available storage copy")
}

// downloadTarget contains either a local reader or a provider-signed URL, never a cloud stream.
type downloadTarget struct {
	backend string
	url     string
	reader  io.ReadCloser
	size    int64
}

func (s *Server) resolveVersionDownload(ctx context.Context, v domain.Version) (downloadTarget, error) {
	priority := "local"
	if s.cfg != nil {
		priority = s.cfg.Runtime().DownloadPriority
	}
	for _, object := range storage.OrderedObjects(v.Storage, priority) {
		if err := ctx.Err(); err != nil {
			return downloadTarget{}, err
		}
		switch object.Backend {
		case "local":
			reader, size, err := s.blobs.Open(ctx, object)
			if err == nil && reader != nil && size == v.Size && size >= 0 {
				return downloadTarget{backend: "local", reader: reader, size: size}, nil
			}
			if reader != nil {
				reader.Close()
			}
		case "github_release", "cnb_release":
			location, err := s.blobs.SignedURL(ctx, object)
			if err == nil && storage.ValidSignedURL(object.Backend, location) {
				return downloadTarget{backend: object.Backend, url: location}, nil
			}
		}
	}
	return downloadTarget{}, errors.New("no available download source")
}

func (s *Server) autoSyncUpload(ctx context.Context, object domain.StoredObject, filename, source, projectID, version string) (domain.StoredObject, []string) {
	policy := "off"
	if s.cfg != nil {
		policy = s.cfg.Runtime().AutoSync
	}
	failures := []string{}
	for _, backend := range domain.AutoSyncTargets(policy, object.Backend, s.availableBackends()) {
		key, err := newID()
		if err != nil {
			failures = append(failures, backend)
			continue
		}
		replica, err := s.blobs.Put(ctx, backend, key, filename, source, projectID, version)
		if err != nil {
			failures = append(failures, backend)
			continue
		}
		object.Replicas = append(object.Replicas, replica)
	}
	return object, failures
}

func (a *SecurityAdapter) addVersionReplica(ctx context.Context, v domain.Version, replica domain.StoredObject) (domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.Version{}, err
	}
	updated, err := a.service.AddVersionReplica(ctx, actor, v.ProjectID, v.ID, replica)
	return updated, securityError(err)
}

func (s *Server) syncVersion(w http.ResponseWriter, r *http.Request, v domain.Version) {
	if _, _, ok := s.authorize(w, r, "download", v.ProjectID); !ok {
		return
	}
	var input struct {
		Backend string `json:"backend"`
	}
	if !decodeJSON(w, r, &input) {
		return
	}
	if !s.backendAvailable(input.Backend) {
		fail(w, 400, "storage backend is not connected")
		return
	}
	for _, backend := range v.Storage.Backends() {
		if backend == input.Backend {
			success(w, 200, v)
			return
		}
	}
	repo, ok := s.repo.(interface {
		addVersionReplica(context.Context, domain.Version, domain.StoredObject) (domain.Version, error)
	})
	if !ok || s.blobs == nil {
		fail(w, 503, "storage synchronization unavailable")
		return
	}
	dir := ""
	if s.cfg != nil {
		dir = s.cfg.DataDir
	}
	file, err := os.CreateTemp(dir, ".nsb-sync-*")
	if err != nil {
		respondError(w, err)
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	reader, _, _, err := s.openVersion(r.Context(), v)
	if err != nil {
		fail(w, 502, "storage download failed")
		return
	}
	hash := sha512.New()
	n, copyErr := io.Copy(io.MultiWriter(file, hash), io.LimitReader(reader, v.Size+1))
	reader.Close()
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil || n != v.Size || v.SHA512 != "" && hex.EncodeToString(hash.Sum(nil)) != v.SHA512 {
		fail(w, 502, "storage integrity check failed")
		return
	}
	key, err := newID()
	if err != nil {
		respondError(w, err)
		return
	}
	replica, err := s.blobs.Put(r.Context(), input.Backend, key, v.Filename, file.Name(), v.ProjectID, v.VersionNumber)
	if err != nil {
		storageWriteFailure(w, err, "storage synchronization failed")
		return
	}
	updated, err := repo.addVersionReplica(r.Context(), v, replica)
	if err != nil {
		s.cleanupObject(replica)
		respondError(w, err)
		return
	}
	success(w, 200, updated)
}
