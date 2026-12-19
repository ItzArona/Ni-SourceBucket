package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"ni-sourcebucket/internal/security"
)

// uploadTicketMaxDeclaredBytes mirrors the normal multipart upload ceiling:
// a ticket can never promise more than the deployment already allows.
func (s *Server) uploadLimit() int64 {
	limit := int64(512 << 20)
	if s.cfg != nil && s.cfg.MaxUploadBytes > 0 {
		limit = s.cfg.MaxUploadBytes
	}
	return limit
}

type inspectTicketInput struct {
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

type publishTicketInput struct {
	VersionNumber string   `json:"version_number"`
	MCVersions    []string `json:"mc_versions"`
	Loaders       []string `json:"loaders"`
	Filename      string   `json:"filename"`
	SHA256        string   `json:"sha256"`
	Size          int64    `json:"size"`
	Name          string   `json:"name,omitempty"`
	Channel       string   `json:"channel,omitempty"`
	Changelog     string   `json:"changelog,omitempty"`
	Backend       string   `json:"backend,omitempty"`
}

func (s *Server) ticketUploadURL(id string) string {
	return s.curseForgeLocalURL("/api/v1/uploads/" + id)
}

// createInspectTicket mints a ticket for a client that will stream the archive
// itself (e.g. an AI agent with terminal access running curl/Invoke-WebRequest)
// instead of base64-encoding it into a tool call. authorize() already ran for
// "projects:write" on the generic route before this is reached.
func (s *Server) createInspectTicket(w http.ResponseWriter, r *http.Request) {
	if s.capabilities == nil {
		fail(w, http.StatusServiceUnavailable, "upload tickets unavailable")
		return
	}
	var in inspectTicketInput
	if !decodeJSON(w, r, &in) {
		return
	}
	id, token, expiresAt, err := s.capabilities.CreateUploadTicket(r.Context(), security.UploadTicketInput{
		Purpose: "inspect", Filename: in.Filename, SHA256: in.SHA256, Size: in.Size, MaxBytes: s.uploadLimit(),
	})
	if err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusCreated, map[string]any{
		"ticket_id": id, "upload_url": s.ticketUploadURL(token), "method": "PUT", "expires_at": expiresAt,
	})
}

// createPublishTicket mints a ticket for a release. Every business field is
// supplied now, exactly like the multipart/MCP paths require; only the bytes
// are deferred to the later PUT. Deep validation (version_number format,
// loaders/mc_versions normalization, duplicate detection) still happens once,
// inside publishFromArchive, when the archive is actually available.
func (s *Server) createPublishTicket(w http.ResponseWriter, r *http.Request, projectID string) {
	if s.capabilities == nil {
		fail(w, http.StatusServiceUnavailable, "upload tickets unavailable")
		return
	}
	var in publishTicketInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.VersionNumber) == "" || len(in.MCVersions) == 0 {
		fail(w, http.StatusBadRequest, "version_number and at least one mc_versions entry are required; loaders may be empty only for project types that do not use a loader")
		return
	}
	loadersJSON, err := json.Marshal(in.Loaders)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid loaders")
		return
	}
	mcVersionsJSON, err := json.Marshal(in.MCVersions)
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid mc_versions")
		return
	}
	payload := map[string]string{
		"version_number": in.VersionNumber, "name": in.Name, "channel": in.Channel,
		"changelog": in.Changelog, "backend": in.Backend, "loaders": string(loadersJSON), "mc_versions": string(mcVersionsJSON),
	}
	id, token, expiresAt, err := s.capabilities.CreateUploadTicket(r.Context(), security.UploadTicketInput{
		Purpose: "publish", ProjectID: projectID, Filename: in.Filename, SHA256: in.SHA256, Size: in.Size, MaxBytes: s.uploadLimit(), Payload: payload,
	})
	if err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusCreated, map[string]any{
		"ticket_id": id, "upload_url": s.ticketUploadURL(token), "method": "PUT", "expires_at": expiresAt,
	})
}

// consumeUploadTicket is deliberately not behind the normal X-API-Key
// middleware: the signed, single-use token in the URL is itself the
// capability, scoped and re-authorized exactly as a download signed link is.
// Claiming happens before any byte is read so a slow transfer never holds the
// single SQLite connection open; a hash/size mismatch after claiming burns
// the ticket rather than racing a second attempt against it.
func (s *Server) consumeUploadTicket(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("CDN-Cache-Control", "no-store")
	if !method(w, r, http.MethodPut) {
		return
	}
	if s.capabilities == nil || s.blobs == nil {
		fail(w, http.StatusServiceUnavailable, "upload tickets unavailable")
		return
	}
	token := strings.TrimPrefix(r.URL.Path, "/api/v1/uploads/")
	if token == "" || strings.Contains(token, "/") {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	record, principal, err := s.capabilities.ConsumeUploadTicket(r.Context(), token, clientIP(r))
	if err != nil {
		respondError(w, err)
		return
	}
	dir := ""
	if s.cfg != nil {
		dir = s.cfg.DataDir
	}
	tmpDir, err := os.MkdirTemp(dir, ".nsb-ticket-")
	if err != nil {
		respondError(w, err)
		return
	}
	defer os.RemoveAll(tmpDir)
	source := filepath.Join(tmpDir, "archive")
	file, err := os.OpenFile(source, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		respondError(w, err)
		return
	}
	hasher := sha256.New()
	// The ticket already fixed the exact byte length; a +1 cap only needs to
	// detect an oversized body, never to silently truncate a legitimate one.
	limited := http.MaxBytesReader(w, r.Body, record.Size+1)
	written, copyErr := io.Copy(io.MultiWriter(file, hasher), limited)
	closeErr := file.Close()
	if copyErr != nil {
		uploadBodyError(w, copyErr)
		return
	}
	if closeErr != nil {
		respondError(w, closeErr)
		return
	}
	if written != record.Size || hex.EncodeToString(hasher.Sum(nil)) != record.SHA256 {
		fail(w, http.StatusBadRequest, "uploaded content did not match the ticket's declared size/sha256; the ticket is now consumed, mint a new one and retry")
		return
	}
	ctx := context.WithValue(r.Context(), principalContextKey{}, principal)
	authorized := r.Clone(ctx)
	if record.Purpose == "inspect" {
		s.inspectArchiveResult(w, record.Filename, source)
		return
	}
	s.publishFromArchive(w, authorized, record.ProjectID, record.Filename, source, record.Payload)
}
