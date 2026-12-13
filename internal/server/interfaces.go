package server

import (
	"context"
	"errors"
	"io"
	"time"

	"ni-sourcebucket/internal/domain"
)

var (
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	ErrConflict     = errors.New("conflict")
	ErrNotFound     = errors.New("not found")
	ErrInvalid      = errors.New("invalid request")
	ErrRateLimited  = errors.New("rate limited")
)

// AuthService isolates HTTP concerns from the security package's persistence API.
// Implementations must verify credentials, expiry, revocation and token scope.
type AuthService interface {
	Initialized(context.Context) (bool, error)
	Bootstrap(context.Context, string, string, string, string) error
	Login(context.Context, string, string, string, string) (Session, error)
	Authenticate(context.Context, Credentials) (Principal, error)
	Authorize(context.Context, Principal, string, string, string) error
	Logout(context.Context, Principal, string) error
}

type Session struct {
	Token       string
	CSRF        string
	Username    string
	DisplayName string
	Avatar      string
	ExpiresAt   time.Time
}

type Credentials struct {
	Session   string
	APIKey    string
	IP        string
	Action    string
	ProjectID string
}

type Principal struct {
	Name        string `json:"username"`
	DisplayName string `json:"display_name"`
	Avatar      string `json:"avatar"`
	CSRF        string `json:"-"`
	Session     bool   `json:"-"`
	identity    any
	ip          string
}

type principalContextKey struct{}

// requestPrincipal preserves the authenticated security actor, never a name-only
// reconstruction, across the HTTP/auth and service/repository adapter boundary.
func requestPrincipal(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(Principal)
	return principal, ok
}

// Repository publishes versions only after the storage object has been committed.
// DeleteProject returns the removed versions so storage cleanup cannot erase live data.
type Repository interface {
	ListProjects(context.Context) ([]domain.Project, error)
	GetProject(context.Context, string) (domain.Project, error)
	CreateProject(context.Context, domain.Project) (domain.Project, error)
	UpdateProject(context.Context, domain.Project) (domain.Project, error)
	DeleteProject(context.Context, string) ([]domain.Version, error)
	ListVersions(context.Context, string) ([]domain.Version, error)
	GetVersion(context.Context, string) (domain.Version, error)
	PublishVersion(context.Context, domain.Version) (domain.Version, error)
	DeleteVersion(context.Context, string) (domain.Version, error)
	RecordDownload(context.Context, string) error
}

// BlobStore separates internal replication reads from client-facing signed downloads.
type BlobStore interface {
	Put(context.Context, string, string, string, string, string, string) (domain.StoredObject, error)
	Open(context.Context, domain.StoredObject) (io.ReadCloser, int64, error)
	SignedURL(context.Context, domain.StoredObject) (string, error)
	Delete(context.Context, domain.StoredObject) error
}
