package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/minecraft"
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,99}$`)
var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}$`)

// Project JSON includes a base64-encoded image up to the existing 2 MiB media
// limit plus bounded metadata. Other JSON endpoints keep the 1 MiB default.
const projectJSONBodyLimit = int64(3 << 20)

type projectInput struct {
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Type        string   `json:"type"`
	Icon        string   `json:"icon"`
	Tags        []string `json:"tags"`
	MCVersions  []string `json:"mc_versions"`
	Loaders     []string `json:"loaders"`
}

func (s *Server) projectsRoute(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/projects"), "/")
	if len(parts) == 2 && parts[1] == "inspect" {
		if _, _, ok := s.authorize(w, r, "projects:write", ""); !ok {
			return
		}
		if !method(w, r, http.MethodPost) {
			return
		}
		s.inspectProjectArchive(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "inspect-ticket" {
		if _, _, ok := s.authorize(w, r, "projects:write", ""); !ok {
			return
		}
		if !method(w, r, http.MethodPost) {
			return
		}
		s.createInspectTicket(w, r)
		return
	}
	if len(parts) == 4 && parts[2] == "versions" && parts[3] == "upload-ticket" {
		if !identifier.MatchString(parts[1]) {
			fail(w, http.StatusBadRequest, "invalid project ID")
			return
		}
		if _, _, ok := s.authorize(w, r, "versions:write", parts[1]); !ok {
			return
		}
		if !method(w, r, http.MethodPost) {
			return
		}
		s.createPublishTicket(w, r, parts[1])
		return
	}
	if len(parts) >= 4 && parts[2] == "versions" {
		s.nestedVersionRoute(w, r, parts)
		return
	}
	projectID := ""
	if len(parts) > 1 {
		projectID = parts[1]
	}
	isIcon := len(parts) == 3 && parts[2] == "icon"
	action := "projects:read"
	if len(parts) == 3 && parts[2] == "versions" {
		action = "versions:read"
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPatch || r.Method == http.MethodPut {
		action = "projects:write"
		if len(parts) == 3 && parts[2] == "versions" {
			action = "versions:write"
		}
	}
	if r.Method == http.MethodDelete {
		if isIcon {
			action = "projects:write"
		} else {
			action = "projects:delete"
		}
	}
	if _, _, ok := s.authorize(w, r, action, projectID); !ok {
		return
	}
	if s.repo == nil {
		fail(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			projects, err := s.repo.ListProjects(r.Context())
			if err != nil {
				respondError(w, err)
				return
			}
			if filterType := strings.TrimSpace(r.URL.Query().Get("type")); filterType != "" {
				filtered := make([]domain.Project, 0, len(projects))
				for _, p := range projects {
					if p.Type == filterType {
						filtered = append(filtered, p)
					}
				}
				projects = filtered
			}
			if loader, mc := r.URL.Query().Get("loader"), r.URL.Query().Get("mc_version"); loader != "" || mc != "" {
				filtered := make([]domain.Project, 0, len(projects))
				for _, p := range projects {
					if projectCompatibilityMatches(p, mc, loader) {
						filtered = append(filtered, p)
					}
				}
				projects = filtered
			}
			if projects == nil {
				projects = []domain.Project{}
			}
			success(w, http.StatusOK, projects)
		case http.MethodPost:
			s.createProject(w, r)
		default:
			allowedMethods(w, "GET, POST")
		}
		return
	}
	if !identifier.MatchString(projectID) {
		fail(w, http.StatusBadRequest, "invalid project ID")
		return
	}
	if isIcon {
		s.projectIconRoute(w, r, projectID)
		return
	}
	if len(parts) == 3 && parts[2] == "versions" {
		switch r.Method {
		case http.MethodGet:
			versions, err := s.repo.ListVersions(r.Context(), projectID)
			if err != nil {
				respondError(w, err)
				return
			}
			if versions == nil {
				versions = []domain.Version{}
			}
			success(w, http.StatusOK, versions)
		case http.MethodPost:
			s.uploadVersion(w, r, projectID)
		default:
			allowedMethods(w, "GET, POST")
		}
		return
	}
	if len(parts) != 2 {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		project, err := s.repo.GetProject(r.Context(), projectID)
		if err != nil {
			respondError(w, err)
			return
		}
		success(w, http.StatusOK, project)
	case http.MethodPut, http.MethodPatch:
		s.updateProject(w, r, projectID)
	case http.MethodDelete:
		versions, err := s.repo.DeleteProject(r.Context(), projectID)
		if err != nil {
			respondError(w, err)
			return
		}
		for _, version := range versions {
			s.cleanupObject(version.Storage)
		}
		success(w, http.StatusOK, map[string]bool{"deleted": true})
	default:
		allowedMethods(w, "GET, PUT, PATCH, DELETE")
	}
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var input projectInput
	if !decodeJSONLimit(w, r, &input, projectJSONBodyLimit) {
		return
	}
	id, err := newID()
	if err != nil {
		respondError(w, err)
		return
	}
	if input.Slug == "" {
		input.Slug = "project-" + id[:8]
	}
	if input.Type == "" {
		input.Type = "mod"
	}
	project := domain.Project{ID: id, Slug: input.Slug, Name: input.Name, Summary: input.Summary, Description: input.Description, Type: input.Type, Icon: input.Icon, Tags: input.Tags, MCVersions: input.MCVersions, Loaders: input.Loaders}
	if !validProject(project) {
		fail(w, http.StatusBadRequest, "invalid project fields")
		return
	}
	project, err = s.repo.CreateProject(r.Context(), project)
	if err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusCreated, project)
}

type projectPatch struct {
	Slug        *string   `json:"slug"`
	Name        *string   `json:"name"`
	Summary     *string   `json:"summary"`
	Description *string   `json:"description"`
	Type        *string   `json:"type"`
	Icon        *string   `json:"icon"`
	Tags        *[]string `json:"tags"`
	MCVersions  *[]string `json:"mc_versions"`
	Loaders     *[]string `json:"loaders"`
}

func (patch projectPatch) apply(project domain.Project) (domain.Project, error) {
	if patch.Slug != nil {
		project.Slug = *patch.Slug
	}
	if patch.Name != nil {
		project.Name = *patch.Name
	}
	if patch.Summary != nil {
		project.Summary = *patch.Summary
	}
	if patch.Description != nil {
		project.Description = *patch.Description
	}
	if patch.Type != nil {
		project.Type = *patch.Type
	}
	if patch.Icon != nil {
		project.Icon = *patch.Icon
	}
	if patch.Tags != nil {
		project.Tags = *patch.Tags
	}
	if patch.MCVersions != nil {
		project.MCVersions = *patch.MCVersions
	}
	if patch.Loaders != nil {
		project.Loaders = *patch.Loaders
	}
	if !validProject(project) {
		return domain.Project{}, ErrInvalid
	}
	return project, nil
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request, id string) {
	var patch projectPatch
	if !decodeJSONLimit(w, r, &patch, projectJSONBodyLimit) {
		return
	}
	var project domain.Project
	var err error
	if repo, ok := s.repo.(interface {
		patchProject(context.Context, string, projectPatch) (domain.Project, error)
	}); ok {
		project, err = repo.patchProject(r.Context(), id, patch)
	} else {
		project, err = s.repo.GetProject(r.Context(), id)
		if err == nil {
			project, err = patch.apply(project)
		}
		if err == nil {
			project, err = s.repo.UpdateProject(r.Context(), project)
		}
	}
	if err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusOK, project)
}

func validProject(p domain.Project) bool {
	if _, ok := domain.NormalizeCompatibility(p.MCVersions, false); !ok {
		return false
	}
	if _, ok := domain.NormalizeCompatibility(p.Loaders, true); !ok {
		return false
	}
	if !slugPattern.MatchString(p.Slug) || strings.TrimSpace(p.Name) == "" || !validText(p.Name, 200) || !validText(p.Summary, 2000) || !validText(p.Description, 64<<10) || !validIcon(p.Icon) || !validList(p.Tags, 32, 80) {
		return false
	}
	switch p.Type {
	case "mod", "modpack", "resourcepack", "shader", "datapack":
		return true
	}
	return false
}

func (s *Server) uploadVersion(w http.ResponseWriter, r *http.Request, projectID string) {
	if s.blobs == nil {
		fail(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	limit := int64(512 << 20)
	dir := ""
	if s.cfg != nil {
		if s.cfg.MaxUploadBytes > 0 {
			limit = s.cfg.MaxUploadBytes
		}
		dir = s.cfg.DataDir
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+(128<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, http.StatusUnsupportedMediaType, "multipart/form-data required")
		return
	}
	tmpDir, err := os.MkdirTemp(dir, ".nsb-upload-")
	if err != nil {
		respondError(w, err)
		return
	}
	defer os.RemoveAll(tmpDir)
	fields := make(map[string]string)
	filename, source := "", filepath.Join(tmpDir, "archive")
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			uploadBodyError(w, err)
			return
		}
		if count >= 16 {
			part.Close()
			fail(w, http.StatusBadRequest, "too many multipart parts")
			return
		}
		_, disposition, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil {
			part.Close()
			fail(w, http.StatusBadRequest, "invalid multipart disposition")
			return
		}
		name := part.FormName()
		if name == "file" {
			if filename != "" || !validFilename(disposition["filename"]) {
				part.Close()
				fail(w, http.StatusBadRequest, "exactly one safe archive file required")
				return
			}
			filename, _ = domain.NormalizeFilename(disposition["filename"])
			file, err := os.OpenFile(source, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				part.Close()
				respondError(w, err)
				return
			}
			n, copyErr := io.Copy(file, io.LimitReader(part, limit+1))
			closeErr := file.Close()
			part.Close()
			if n > limit {
				fail(w, http.StatusRequestEntityTooLarge, "upload too large")
				return
			}
			if copyErr != nil {
				uploadBodyError(w, copyErr)
				return
			}
			if closeErr != nil {
				respondError(w, closeErr)
				return
			}
			continue
		}
		switch name {
		case "name", "version_number", "channel", "changelog", "backend", "loaders", "mc_versions":
		default:
			part.Close()
			fail(w, http.StatusBadRequest, "unknown upload field")
			return
		}
		if _, exists := fields[name]; exists {
			part.Close()
			fail(w, http.StatusBadRequest, "duplicate upload field")
			return
		}
		value, err := io.ReadAll(io.LimitReader(part, (64<<10)+1))
		part.Close()
		if err != nil {
			uploadBodyError(w, err)
			return
		}
		if len(value) > 64<<10 {
			fail(w, http.StatusRequestEntityTooLarge, "upload field too large")
			return
		}
		fields[name] = string(value)
	}
	if filename == "" {
		fail(w, http.StatusBadRequest, "file required")
		return
	}
	s.publishFromArchive(w, r, projectID, filename, source, fields)
}

// publishFromArchive validates and creates a release from an already-received
// archive on disk, shared by the normal multipart upload and by a completed
// upload-ticket transfer. The caller is responsible for authorization: this
// runs after both the generic route's authorize() and a ticket's own
// re-authorized creator have already approved versions:write for projectID.
func (s *Server) publishFromArchive(w http.ResponseWriter, r *http.Request, projectID, filename, source string, fields map[string]string) {
	metadata, err := minecraft.Parse(source, filename)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid Minecraft archive")
		return
	}
	versionNumber := strings.TrimSpace(fields["version_number"])
	if versionNumber == "" {
		versionNumber = strings.TrimSpace(metadata.Version)
	}
	versionNumber, validVersion := domain.NormalizeReleaseVersion(versionNumber)
	if !validVersion {
		fail(w, http.StatusBadRequest, "valid version_number required (max 100 bytes; increment it for every release)")
		return
	}
	name := fields["name"]
	if name == "" {
		name = metadata.Name
	}
	channel := fields["channel"]
	if channel == "" {
		channel = "release"
	}
	if (channel != "release" && channel != "beta" && channel != "alpha") || !validText(versionNumber, 100) || !validText(name, 200) || !validText(fields["changelog"], 64<<10) {
		fail(w, http.StatusBadRequest, "invalid version fields")
		return
	}
	loaders, mcVersions := append([]string{}, metadata.Loaders...), append([]string{}, metadata.MCVersions...)
	defaults, err := s.releaseDefaults(r.Context(), projectID)
	if err != nil {
		releaseError(w, err)
		return
	}
	if len(loaders) == 0 {
		loaders = defaults.Loaders
	}
	if len(mcVersions) == 0 {
		mcVersions = defaults.MCVersions
	}
	if value, exists := fields["loaders"]; exists {
		if !strings.HasPrefix(strings.TrimSpace(value), "[") || json.Unmarshal([]byte(value), &loaders) != nil || !validList(loaders, 16, 100) {
			fail(w, http.StatusBadRequest, "invalid loaders")
			return
		}
	}
	if value, exists := fields["mc_versions"]; exists {
		if !strings.HasPrefix(strings.TrimSpace(value), "[") || json.Unmarshal([]byte(value), &mcVersions) != nil || !validList(mcVersions, 128, 200) {
			fail(w, http.StatusBadRequest, "invalid mc_versions")
			return
		}
	}
	var validCompatibility bool
	loaders, validCompatibility = domain.NormalizeCompatibility(loaders, true)
	if !validCompatibility {
		fail(w, http.StatusBadRequest, "invalid loaders")
		return
	}
	mcVersions, validCompatibility = domain.NormalizeCompatibility(mcVersions, false)
	if !validCompatibility {
		fail(w, http.StatusBadRequest, "invalid mc_versions; retain declared ranges or enter confirmed versions")
		return
	}
	backend := fields["backend"]
	if backend == "" && s.cfg != nil {
		backend = s.cfg.Runtime().DefaultStorage
	}
	if backend == "" {
		backend = "local"
	}
	if !config.ValidBackend(backend) {
		fail(w, http.StatusBadRequest, "unsupported backend")
		return
	}
	if !s.backendAvailable(backend) {
		if fields["backend"] != "" {
			fail(w, 400, "storage backend is not connected")
			return
		}
		backend = "local"
	}
	id, err := newID()
	if err != nil {
		respondError(w, err)
		return
	}
	reserved := domain.Version{ID: id, ProjectID: projectID, VersionNumber: versionNumber, Filename: filename}
	release, err := s.reserveRelease(r.Context(), reserved)
	if err != nil {
		releaseError(w, err)
		return
	}
	defer release()
	object, err := s.blobs.Put(r.Context(), backend, id, filename, source, projectID, versionNumber)
	if err != nil {
		storageWriteFailure(w, err, "storage upload failed")
		return
	}
	object, syncFailures := s.autoSyncUpload(r.Context(), object, filename, source, projectID, versionNumber)
	version := domain.Version{ID: id, ProjectID: projectID, Name: name, VersionNumber: versionNumber, Channel: channel, Changelog: fields["changelog"], Filename: filename, Size: metadata.Size, SHA1: metadata.SHA1, SHA512: metadata.SHA512, Loaders: loaders, MCVersions: mcVersions, Metadata: metadata, Storage: object, Backend: object.Backend}
	published, err := s.repo.PublishVersion(r.Context(), version)
	if err != nil {
		s.cleanupObject(object)
		releaseError(w, err)
		return
	}
	published.StorageBackends = object.Backends()
	published.SyncFailures = syncFailures
	success(w, http.StatusCreated, published)
}

func (s *Server) versionsRoute(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authorize(w, r, "", ""); !ok {
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/versions/"), "/")
	id := parts[0]
	if !identifier.MatchString(id) {
		fail(w, http.StatusBadRequest, "invalid version ID")
		return
	}
	download := len(parts) == 2 && parts[1] == "download"
	if len(parts) != 1 && !download {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	if download {
		if !method(w, r, http.MethodGet) {
			return
		}
	} else if r.Method != http.MethodGet && r.Method != http.MethodDelete {
		allowedMethods(w, "GET, DELETE")
		return
	}
	if s.repo == nil {
		fail(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	version, err := s.repo.GetVersion(r.Context(), id)
	if err != nil {
		respondError(w, err)
		return
	}
	action := "versions:read"
	if download {
		action = "download"
	} else if r.Method == http.MethodDelete {
		action = "versions:delete"
	}
	if _, _, ok := s.authorize(w, r, action, version.ProjectID); !ok {
		return
	}
	if download {
		s.download(w, r, version)
		return
	}
	if r.Method == http.MethodGet {
		success(w, http.StatusOK, version)
		return
	}
	removed, err := s.repo.DeleteVersion(r.Context(), id)
	if err != nil {
		respondError(w, err)
		return
	}
	s.cleanupObject(removed.Storage)
	success(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) projectIconRoute(w http.ResponseWriter, r *http.Request, id string) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		project, err := s.repo.GetProject(r.Context(), id)
		if err != nil {
			respondError(w, err)
			return
		}
		if project.Icon == "" {
			fail(w, http.StatusNotFound, "project icon not set")
			return
		}
		serveDataURLImage(w, r, project.Icon, project.Slug+"-icon")
	case http.MethodPost:
		dataURL, ok := readUploadedImageDataURL(w, r, "file", "icon")
		if !ok {
			return
		}
		s.applyProjectIconPatch(w, r, id, dataURL)
	case http.MethodDelete:
		s.applyProjectIconPatch(w, r, id, "")
	default:
		allowedMethods(w, "GET, HEAD, POST, DELETE")
	}
}

func (s *Server) applyProjectIconPatch(w http.ResponseWriter, r *http.Request, id, icon string) {
	patch := projectPatch{Icon: &icon}
	var project domain.Project
	var err error
	if repo, ok := s.repo.(interface {
		patchProject(context.Context, string, projectPatch) (domain.Project, error)
	}); ok {
		project, err = repo.patchProject(r.Context(), id, patch)
	} else {
		project, err = s.repo.GetProject(r.Context(), id)
		if err == nil {
			project, err = patch.apply(project)
		}
		if err == nil {
			project, err = s.repo.UpdateProject(r.Context(), project)
		}
	}
	if err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusOK, project)
}

func (s *Server) inspectProjectArchive(w http.ResponseWriter, r *http.Request) {
	limit := int64(512 << 20)
	dir := ""
	if s.cfg != nil {
		if s.cfg.MaxUploadBytes > 0 {
			limit = s.cfg.MaxUploadBytes
		}
		dir = s.cfg.DataDir
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+(128<<10))
	reader, err := r.MultipartReader()
	if err != nil {
		fail(w, http.StatusUnsupportedMediaType, "multipart/form-data required")
		return
	}
	tmpDir, err := os.MkdirTemp(dir, ".nsb-inspect-")
	if err != nil {
		respondError(w, err)
		return
	}
	defer os.RemoveAll(tmpDir)
	filename, source := "", filepath.Join(tmpDir, "archive")
	for count := 0; ; count++ {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			uploadBodyError(w, err)
			return
		}
		if count >= 8 {
			part.Close()
			fail(w, http.StatusBadRequest, "too many multipart parts")
			return
		}
		_, disposition, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil {
			part.Close()
			fail(w, http.StatusBadRequest, "invalid multipart disposition")
			return
		}
		if part.FormName() != "file" {
			part.Close()
			fail(w, http.StatusBadRequest, "unexpected upload field")
			return
		}
		if filename != "" || !validFilename(disposition["filename"]) {
			part.Close()
			fail(w, http.StatusBadRequest, "exactly one safe archive file required")
			return
		}
		filename = disposition["filename"]
		file, err := os.OpenFile(source, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			part.Close()
			respondError(w, err)
			return
		}
		n, copyErr := io.Copy(file, io.LimitReader(part, limit+1))
		closeErr := file.Close()
		part.Close()
		if n > limit {
			fail(w, http.StatusRequestEntityTooLarge, "upload too large")
			return
		}
		if copyErr != nil {
			uploadBodyError(w, copyErr)
			return
		}
		if closeErr != nil {
			respondError(w, closeErr)
			return
		}
	}
	if filename == "" {
		fail(w, http.StatusBadRequest, "file required")
		return
	}
	s.inspectArchiveResult(w, filename, source)
}

// inspectArchiveResult parses an already-received archive on disk and writes
// the same inspection shape, shared by the normal multipart upload and by a
// completed upload-ticket transfer. Pure read: it never writes to the
// database, so unlike publishFromArchive it needs no actor at all.
func (s *Server) inspectArchiveResult(w http.ResponseWriter, filename, source string) {
	meta, err := minecraft.Parse(source, filename)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid Minecraft archive")
		return
	}
	slug := slugify(meta.ModID)
	if slug == "" {
		slug = slugify(meta.Name)
	}
	if slug == "" {
		slug = slugify(strings.TrimSuffix(filename, filepath.Ext(filename)))
	}
	success(w, http.StatusOK, map[string]any{
		"name":          meta.Name,
		"slug":          slug,
		"summary":       meta.Summary,
		"description":   meta.Summary,
		"type":          meta.Type,
		"icon":          meta.Icon,
		"version":       meta.Version,
		"mod_id":        meta.ModID,
		"loaders":       meta.Loaders,
		"mc_versions":   meta.MCVersions,
		"authors":       meta.Authors,
		"license":       meta.License,
		"warnings":      meta.Warnings,
		"compatibility": meta.Compatibility,
	})
}

func slugify(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 80 {
			break
		}
	}
	out := strings.Trim(b.String(), "-_")
	if !slugPattern.MatchString(out) {
		return ""
	}
	return out
}

func (s *Server) download(w http.ResponseWriter, r *http.Request, version domain.Version) {
	if guard, ok := s.repo.(interface {
		ValidateDownload(context.Context, domain.Version) error
	}); ok {
		if err := guard.ValidateDownload(r.Context(), version); err != nil {
			respondError(w, err)
			return
		}
	}
	s.streamVersion(w, r, version, true)
}

type downloadRecorder struct {
	http.ResponseWriter
	status  int
	written int64
}

func (d *downloadRecorder) WriteHeader(code int) {
	if d.status == 0 {
		d.status = code
	}
	d.ResponseWriter.WriteHeader(code)
}

func (d *downloadRecorder) Write(p []byte) (int, error) {
	if d.status == 0 {
		d.status = http.StatusOK
	}
	n, err := d.ResponseWriter.Write(p)
	d.written += int64(n)
	return n, err
}

func (s *Server) streamVersion(w http.ResponseWriter, r *http.Request, version domain.Version, count bool) {
	w.Header().Set("Cache-Control", "private, no-store, no-transform")
	w.Header().Set("CDN-Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if s.blobs == nil {
		fail(w, http.StatusServiceUnavailable, "storage unavailable")
		return
	}
	target, err := s.resolveVersionDownload(r.Context(), version)
	if err != nil {
		fail(w, http.StatusBadGateway, "storage download failed")
		return
	}
	w.Header().Set("X-Storage-Backend", target.backend)
	if target.url != "" {
		// Count URL issuance: Bucket cannot observe a completed transfer from the provider CDN.
		if count {
			if err := s.repo.RecordDownload(r.Context(), version.ID); err != nil {
				respondError(w, err)
				return
			}
		}
		w.Header().Set("Location", target.url)
		w.WriteHeader(http.StatusTemporaryRedirect)
		return
	}
	reader, size := target.reader, target.size
	defer reader.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": version.Filename}))
	if version.SHA1 != "" {
		w.Header().Set("ETag", `"sha1:`+version.SHA1+`"`)
	}
	if rs, ok := reader.(io.ReadSeeker); ok {
		w.Header().Set("Accept-Ranges", "bytes")
		rec := &downloadRecorder{ResponseWriter: w}
		modTime := time.Time{}
		if version.CreatedAt > 0 {
			modTime = time.Unix(version.CreatedAt, 0).UTC()
		}
		http.ServeContent(rec, r, version.Filename, modTime, rs)
		if count && rec.status == http.StatusOK && rec.written == size {
			_ = s.repo.RecordDownload(r.Context(), version.ID)
		}
		return
	}
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.WriteHeader(http.StatusOK)
	written, err := io.CopyN(w, reader, size)
	if count && err == nil && written == size {
		_ = s.repo.RecordDownload(r.Context(), version.ID)
	}
}

func (s *Server) cleanupObject(object domain.StoredObject) {
	if s.blobs == nil {
		return
	}
	// Compensation must survive cancellation of the upload request.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = s.blobs.Delete(ctx, object)
}

func uploadBodyError(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "upload too large")
		return
	}
	fail(w, http.StatusBadRequest, "invalid multipart body")
}
func allowedMethods(w http.ResponseWriter, methods string) {
	w.Header().Set("Allow", methods)
	fail(w, http.StatusMethodNotAllowed, "method not allowed")
}
func newID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	bytes[6], bytes[8] = (bytes[6]&15)|64, (bytes[8]&63)|128
	h := hex.EncodeToString(bytes[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}
func validText(value string, max int) bool {
	return len(value) <= max && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}
func validList(values []string, max, length int) bool {
	if len(values) > max {
		return false
	}
	for _, value := range values {
		if !validText(value, length) {
			return false
		}
	}
	return true
}
func validIcon(value string) bool {
	if value == "" {
		return true
	}
	_, _, ok := decodeImageDataURL(value)
	return ok
}
func validFilename(value string) bool {
	_, ok := domain.NormalizeFilename(value)
	return ok
}

// nestedVersionRoute supports the management UI while enforcing both URL IDs.
func (s *Server) nestedVersionRoute(w http.ResponseWriter, r *http.Request, parts []string) {
	if _, _, ok := s.authorize(w, r, "", ""); !ok {
		return
	}
	if len(parts) < 4 || len(parts) > 5 || !identifier.MatchString(parts[1]) || !identifier.MatchString(parts[3]) {
		fail(w, http.StatusBadRequest, "invalid project or version ID")
		return
	}
	action := "versions:read"
	if len(parts) == 5 {
		switch parts[4] {
		case "download":
			if !method(w, r, http.MethodGet) {
				return
			}
			action = "download"
		case "publish":
			if !method(w, r, http.MethodPost) {
				return
			}
			action = "versions:write"
		case "sync":
			if !method(w, r, http.MethodPost) {
				return
			}
			action = "versions:write"
		default:
			fail(w, http.StatusNotFound, "not found")
			return
		}
	} else if r.Method == http.MethodDelete {
		action = "versions:delete"
	} else if r.Method == http.MethodPatch {
		action = "versions:write"
	} else if r.Method != http.MethodGet {
		allowedMethods(w, "GET, PATCH, DELETE")
		return
	}
	if s.repo == nil {
		fail(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	version, err := s.repo.GetVersion(r.Context(), parts[3])
	if err != nil {
		respondError(w, err)
		return
	}
	if version.ProjectID != parts[1] {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	if _, _, ok := s.authorize(w, r, action, version.ProjectID); !ok {
		return
	}
	if len(parts) == 5 {
		if parts[4] == "download" {
			s.download(w, r, version)
			return
		}
		if parts[4] == "sync" {
			s.syncVersion(w, r, version)
			return
		}
		// Publish the existing row through the service: repeated confirmation is
		// idempotent and a stored draft can recover without recreating its blob.
		if publisher, ok := s.repo.(interface {
			publishExistingVersion(context.Context, domain.Version) (domain.Version, error)
		}); ok {
			version, err = publisher.publishExistingVersion(r.Context(), version)
			if err != nil {
				respondError(w, err)
				return
			}
		}
		success(w, http.StatusOK, version)
		return
	}
	if r.Method == http.MethodGet {
		success(w, http.StatusOK, version)
		return
	}
	if r.Method == http.MethodPatch {
		s.updateVersion(w, r, version)
		return
	}
	removed, err := s.repo.DeleteVersion(r.Context(), version.ID)
	if err != nil {
		respondError(w, err)
		return
	}
	s.cleanupObject(removed.Storage)
	success(w, http.StatusOK, map[string]bool{"deleted": true})
}
