package server

import (
	"context"
	"errors"
	"io"
	"net/http"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
)

var (
	ErrUnauthenticated = errors.New("authentication required")
	ErrForbidden       = errors.New("permission denied")
	ErrNotFound        = errors.New("resource not found")
	ErrConflict        = errors.New("resource conflict")
	ErrInvalid         = errors.New("invalid request")
	ErrRateLimited     = errors.New("rate limit exceeded")
	ErrUnavailable     = errors.New("service unavailable")
)

// Actor and Credential are adapter types; credential values never enter JSON.
type Actor struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	TokenID  string `json:"-"`
}

type Credential struct {
	Value string
	Kind  string
}

type Session struct {
	Actor     Actor
	Value     string
	ExpiresAt int64
}

type BootstrapStatus struct {
	Initialized   bool `json:"initialized"`
	SetupRequired bool `json:"setup_required"`
}

type BootstrapInput struct {
	SetupToken string `json:"setup_token"`
	Username   string `json:"username"`
	Password   string `json:"password"`
}

type TokenInput struct {
	Name        string   `json:"name"`
	Actions     []string `json:"actions"`
	ProjectIDs  []string `json:"project_ids"`
	IPAllowlist []string `json:"ip_allowlist"`
	RateLimit   int      `json:"rate_limit"`
	ExpiresAt   int64    `json:"expires_at"`
}

type LinkInput struct {
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
	ExpiresAt int64  `json:"expires_at"`
	MaxUses   int    `json:"max_uses"`
}

// Service keeps HTTP handlers independent of SQL and security implementation.
// Bootstrap must perform its once-only state transition in a database transaction.
type Service interface {
	BootstrapStatus(context.Context) (BootstrapStatus, error)
	Bootstrap(context.Context, BootstrapInput, string, string) (Session, error)
	Login(context.Context, string, string, string, string) (Session, error)
	Authenticate(context.Context, Credential, string) (Actor, error)
	Logout(context.Context, Actor, Credential) error
	Authorize(context.Context, Actor, string, string, string) error

	ListProjects(context.Context, Actor) ([]domain.Project, error)
	GetProject(context.Context, Actor, string) (domain.Project, error)
	CreateProject(context.Context, Actor, domain.Project) (domain.Project, error)
	UpdateProject(context.Context, Actor, string, domain.Project) (domain.Project, error)
	DeleteProject(context.Context, Actor, string) error
	ListVersions(context.Context, Actor, string) ([]domain.Version, error)
	GetVersion(context.Context, Actor, string, string) (domain.Version, error)
	CreateVersion(context.Context, Actor, string, domain.Version) (domain.Version, error)
	PublishVersion(context.Context, Actor, string, string) (domain.Version, error)
	DeleteVersion(context.Context, Actor, string, string) error
	RecordDownload(context.Context, string, string) error

	ListTokens(context.Context, Actor) ([]domain.Token, error)
	CreateToken(context.Context, Actor, TokenInput) (domain.Token, string, error)
	RevokeToken(context.Context, Actor, string) error
	ListSignedLinks(context.Context, Actor) ([]domain.SignedLink, error)
	CreateSignedLink(context.Context, Actor, LinkInput) (domain.SignedLink, string, error)
	ResolveSignedLink(context.Context, string, string) (domain.Version, error)
	RevokeSignedLink(context.Context, Actor, string) error

	LoadGitHub(context.Context, Actor) (domain.GitHubConfig, error)
	SaveGitHub(context.Context, Actor, domain.GitHubConfig) error
	SaveRuntime(context.Context, Actor, config.Runtime) error
}

// BlobStore matches storage.Manager. No upstream URL is returned to clients.
type BlobStore interface {
	Put(context.Context, string, string, string, string, string, string) (domain.StoredObject, error)
	Open(context.Context, domain.StoredObject) (io.ReadCloser, int64, error)
	Delete(context.Context, domain.StoredObject) error
	GitHub() domain.GitHubConfig
	SetGitHub(domain.GitHubConfig) error
}

type Boundary interface {
	Middleware(http.Handler) http.Handler
	Update(config.Runtime) error
}

type Options struct {
	Boundary Boundary
	ClientIP func(*http.Request) string
}
