package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

// SecurityAdapter preserves the Service's opaque actor and credential binding.
// No actor is synthesized from display fields, and none is cached across requests.
type SecurityAdapter struct {
	service *security.Service
	store   *database.Store
	signing []byte
}

func NewSecurityAdapter(service *security.Service, store *database.Store, cfg *config.Config) *SecurityAdapter {
	return &SecurityAdapter{service: service, store: store, signing: append([]byte(nil), cfg.SigningSecret...)}
}

func (a *SecurityAdapter) Initialized(ctx context.Context) (bool, error) {
	status, err := a.service.BootstrapStatus(ctx)
	return status.Complete, securityError(err)
}
func (a *SecurityAdapter) Bootstrap(ctx context.Context, token, user, password, ip string) error {
	_, raw, err := a.service.Bootstrap(ctx, security.BootstrapInput{SetupToken: token, Username: user, Password: password}, ip)
	if err != nil {
		return securityError(err)
	}
	// Bootstrap returns a session, but this API requires an explicit login. Revoke
	// the otherwise undisclosed capability instead of leaving a live orphan.
	actor, err := a.service.Authenticate(ctx, raw, security.AuthSession, ip)
	if err != nil {
		return securityError(err)
	}
	return securityError(a.service.Logout(ctx, actor, raw))
}
func (a *SecurityAdapter) Login(ctx context.Context, user, password, ip, userAgent string) (Session, error) {
	identity, raw, err := a.service.Login(ctx, user, password, ip, userAgent)
	if err != nil {
		return Session{}, securityError(err)
	}
	return Session{Token: raw, CSRF: a.csrf(raw), Username: identity.Username, DisplayName: identity.DisplayName, Avatar: identity.Avatar, ExpiresAt: time.Now().Add(24 * time.Hour)}, nil
}

func (a *SecurityAdapter) recordLoginAudit(ctx context.Context, ip string, status int) error {
	action := "login.failure"
	if status == 429 {
		action = "login.rate_limit"
	}
	return securityError(a.service.RecordAudit(ctx, domain.Audit{Actor: "anonymous", Action: action, Resource: "auth/login", IP: ip, Status: status}))
}
func (a *SecurityAdapter) Authenticate(ctx context.Context, c Credentials) (Principal, error) {
	raw, source := c.APIKey, security.AuthAPIKey
	if c.Session != "" {
		raw, source = c.Session, security.AuthSession
	}
	actor, err := a.service.Authenticate(ctx, raw, source, c.IP)
	if err != nil {
		return Principal{}, securityError(err)
	}
	principal := Principal{Name: actor.Username, DisplayName: actor.DisplayName, Avatar: actor.Avatar, Session: source == security.AuthSession, identity: actor, ip: c.IP}
	if principal.Session {
		principal.CSRF = a.csrf(raw)
	}
	return principal, nil
}

func (a *SecurityAdapter) UpdateProfile(ctx context.Context, p Principal, displayName, avatar *string) (Principal, error) {
	actor, ok := p.identity.(security.Actor)
	if !ok {
		return Principal{}, ErrUnauthorized
	}
	updated, err := a.service.UpdateProfile(ctx, actor, security.ProfileInput{DisplayName: displayName, Avatar: avatar})
	if err != nil {
		return Principal{}, securityError(err)
	}
	p.Name = updated.Username
	p.DisplayName = updated.DisplayName
	p.Avatar = updated.Avatar
	return p, nil
}
func (a *SecurityAdapter) Authorize(ctx context.Context, p Principal, action, projectID, ip string) error {
	actor, ok := p.identity.(security.Actor)
	if !ok {
		return ErrUnauthorized
	}
	// Session collections are owner-filtered by ListProjects. API tokens must
	// still prove the read action and a nonempty scope, including catalog routes.
	if action == security.ActionProjectsRead && projectID == "" && p.Session {
		_, err := a.service.Me(ctx, actor)
		return securityError(err)
	}
	return securityError(a.service.Authorize(ctx, actor, action, projectID, ip))
}
func (a *SecurityAdapter) Logout(ctx context.Context, p Principal, raw string) error {
	actor, ok := p.identity.(security.Actor)
	if !ok {
		return ErrUnauthorized
	}
	return securityError(a.service.Logout(ctx, actor, raw))
}
func (a *SecurityAdapter) csrf(raw string) string {
	mac := hmac.New(sha256.New, a.signing)
	_, _ = mac.Write([]byte("sourcebucket-csrf-v1\x00"))
	_, _ = mac.Write([]byte(raw))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
func actorFromContext(ctx context.Context) (security.Actor, error) {
	principal, ok := requestPrincipal(ctx)
	if !ok {
		return security.Actor{}, ErrUnauthorized
	}
	actor, ok := principal.identity.(security.Actor)
	if !ok {
		return security.Actor{}, ErrUnauthorized
	}
	return actor, nil
}
func securityError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, security.ErrUnauthorized):
		return ErrUnauthorized
	case errors.Is(err, security.ErrForbidden):
		return ErrForbidden
	case errors.Is(err, security.ErrInvalid):
		return ErrInvalid
	case errors.Is(err, security.ErrNotFound), errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case errors.Is(err, security.ErrConflict):
		return ErrConflict
	case errors.Is(err, security.ErrRateLimited):
		return ErrRateLimited
	default:
		return err
	}
}

func (a *SecurityAdapter) ListProjects(ctx context.Context) ([]domain.Project, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return nil, err
	}
	v, err := a.service.ListProjects(ctx, actor)
	return v, securityError(err)
}
func (a *SecurityAdapter) GetProject(ctx context.Context, id string) (domain.Project, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.Project{}, err
	}
	v, err := a.service.GetProject(ctx, actor, id)
	return v, securityError(err)
}
func (a *SecurityAdapter) CreateProject(ctx context.Context, p domain.Project) (domain.Project, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return p, err
	}
	v, err := a.service.CreateProject(ctx, actor, p)
	return v, securityError(err)
}

// patchProject is a write operation, not a read capability. The internal merge
// never escapes before UpdateProject revalidates the actor and audits the write.
func (a *SecurityAdapter) patchProject(ctx context.Context, id string, patch projectPatch) (domain.Project, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.Project{}, err
	}
	principal, _ := requestPrincipal(ctx)
	if err := a.service.Authorize(ctx, actor, security.ActionProjectsWrite, id, principal.ip); err != nil {
		return domain.Project{}, securityError(err)
	}
	project, err := a.store.GetProject(ctx, id)
	if err != nil {
		return domain.Project{}, securityError(err)
	}
	project, err = patch.apply(project)
	if err != nil {
		return domain.Project{}, err
	}
	updated, err := a.service.UpdateProject(ctx, actor, id, project)
	if err != nil {
		return domain.Project{}, securityError(err)
	}
	return updated, nil
}
func (a *SecurityAdapter) UpdateProject(ctx context.Context, p domain.Project) (domain.Project, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return p, err
	}
	v, err := a.service.UpdateProject(ctx, actor, p.ID, p)
	return v, securityError(err)
}
func (a *SecurityAdapter) DeleteProject(ctx context.Context, id string) ([]domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return nil, err
	}
	principal, _ := requestPrincipal(ctx)
	if err := a.service.Authorize(ctx, actor, security.ActionProjectsDelete, id, principal.ip); err != nil {
		return nil, securityError(err)
	}
	// Only internally resolve storage cleanup after project-delete authorization.
	versions, err := a.store.ListVersions(ctx, id)
	if err != nil {
		return nil, securityError(err)
	}
	if err := a.service.DeleteProject(ctx, actor, id); err != nil {
		return nil, securityError(err)
	}
	return versions, nil
}
func (a *SecurityAdapter) ListVersions(ctx context.Context, id string) ([]domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return nil, err
	}
	v, err := a.service.ListVersions(ctx, actor, id)
	return v, securityError(err)
}

func (a *SecurityAdapter) ListPublishedVersions(ctx context.Context, id string) ([]domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return nil, err
	}
	versions, err := a.service.ListPublishedVersions(ctx, actor, id)
	return versions, securityError(err)
}

func (a *SecurityAdapter) GetVersion(ctx context.Context, id string) (domain.Version, error) {
	// Internal lookup is never returned before the route authorizes the actual
	// project binding. Download-only tokens must not require metadata-read scope.
	if _, err := actorFromContext(ctx); err != nil {
		return domain.Version{}, err
	}
	v, err := a.store.GetVersion(ctx, id)
	return v, securityError(err)
}
func (a *SecurityAdapter) PublishVersion(ctx context.Context, v domain.Version) (domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return v, err
	}
	created, err := a.service.CreateVersion(ctx, actor, v.ProjectID, v)
	if err != nil {
		return v, securityError(err)
	}
	published, err := a.service.PublishVersion(ctx, actor, created.ProjectID, created.ID)
	if err != nil {
		// The draft was created by this upload only. Remove it even when a later
		// publish failed so the caller's storage compensation cannot leave a dead row.
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = a.store.DeleteVersion(cleanup, created.ProjectID, created.ID)
		return v, securityError(err)
	}
	return published, nil
}

func (a *SecurityAdapter) publishExistingVersion(ctx context.Context, version domain.Version) (domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.Version{}, err
	}
	published, err := a.service.PublishVersion(ctx, actor, version.ProjectID, version.ID)
	if err != nil {
		return domain.Version{}, securityError(err)
	}
	return published, nil
}
func (a *SecurityAdapter) DeleteVersion(ctx context.Context, id string) (domain.Version, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.Version{}, err
	}
	v, err := a.store.GetVersion(ctx, id)
	if err != nil {
		return v, securityError(err)
	}
	if err := a.service.DeleteVersion(ctx, actor, v.ProjectID, id); err != nil {
		return domain.Version{}, securityError(err)
	}
	return v, nil
}
func (a *SecurityAdapter) RecordDownload(ctx context.Context, id string) error {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return err
	}
	v, err := a.store.GetVersion(ctx, id)
	if err != nil {
		return securityError(err)
	}
	principal, _ := requestPrincipal(ctx)
	return securityError(a.service.RecordDownload(ctx, actor, v.ProjectID, id, principal.ip))
}

// CreateUploadTicket and ConsumeUploadTicket let a caller stream an archive to
// a scoped, single-use URL instead of embedding it in a tool call. Both defer
// to the Service for every authorization and storage decision; this adapter
// only bridges the server's request-scoped actor into it.
func (a *SecurityAdapter) CreateUploadTicket(ctx context.Context, in security.UploadTicketInput) (string, string, int64, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return "", "", 0, err
	}
	id, token, expiresAt, err := a.service.CreateUploadTicket(ctx, actor, in)
	return id, token, expiresAt, securityError(err)
}
func (a *SecurityAdapter) ConsumeUploadTicket(ctx context.Context, raw, ip string) (security.UploadTicketRecord, Principal, error) {
	record, actor, err := a.service.ConsumeUploadTicket(ctx, raw, ip)
	if err != nil {
		return security.UploadTicketRecord{}, Principal{}, securityError(err)
	}
	return record, Principal{Name: actor.Username, DisplayName: actor.DisplayName, Avatar: actor.Avatar, Session: !actor.IsAPIKey, identity: actor, ip: ip}, nil
}

// ValidateDownload is called before opening storage, not after bytes escaped.
func (a *SecurityAdapter) ValidateDownload(ctx context.Context, v domain.Version) error {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return err
	}
	principal, _ := requestPrincipal(ctx)
	if err := a.service.Authorize(ctx, actor, security.ActionDownload, v.ProjectID, principal.ip); err != nil {
		return securityError(err)
	}
	return securityError(a.store.IsPublishedVersion(ctx, v.ProjectID, v.ID))
}

var _ AuthService = (*SecurityAdapter)(nil)
var _ Repository = (*SecurityAdapter)(nil)
