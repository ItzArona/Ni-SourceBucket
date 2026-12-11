package security

import (
	"errors"
	"time"

	"ni-sourcebucket/internal/domain"
)

var (
	ErrInvalid      = errors.New("invalid input")
	ErrUnauthorized = errors.New("authentication required")
	ErrForbidden    = errors.New("permission denied")
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("already exists or setup completed")
	ErrRateLimited  = errors.New("rate limit exceeded")
)

const (
	ActionProjectsRead   = "projects:read"
	ActionProjectsWrite  = "projects:write"
	ActionProjectsDelete = "projects:delete"
	ActionVersionsRead   = "versions:read"
	ActionVersionsWrite  = "versions:write"
	ActionVersionsDelete = "versions:delete"
	ActionDownload       = "download"
	ActionLinksRead      = "links:read"
	ActionLinksWrite     = "links:write"
	ActionTokensManage   = "tokens:manage"
	ActionSettingsManage = "settings:manage"
	ActionAuditRead      = "audit:read"
)

type AuthSource string

const (
	AuthSession AuthSource = "session"
	AuthAPIKey  AuthSource = "api_key"
)

// Actor can only be constructed by authenticating with a Service. Exported
// display fields do not grant permission; each operation revalidates binding.
type Actor struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Avatar      string `json:"avatar"`
	Role        string `json:"role"`
	IsAPIKey    bool   `json:"is_api_key"`
	SessionID   string `json:"-"`

	service    *Service
	credential [32]byte
	source     AuthSource
	ip         string
}

type User struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Avatar      string `json:"avatar"`
	Role        string `json:"role"`
}

type ProfileInput struct {
	DisplayName *string `json:"display_name"`
	Avatar      *string `json:"avatar"`
}

type BootstrapStatus struct {
	Complete      bool `json:"complete"`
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

type SignedLinkInput struct {
	ExpiresAt int64 `json:"expires_at"`
	MaxUses   int   `json:"max_uses"`
}

// GitHubStatus is safe for API responses. Credentials remain write-only.
type GitHubStatus struct {
	domain.GitHubConfig
	TokenConfigured      bool `json:"token_configured"`
	PrivateKeyConfigured bool `json:"private_key_configured"`
}

// Password bounds are UTF-8 byte bounds; bcrypt never receives truncated input.
const (
	MinPasswordBytes = 12
	MaxPasswordBytes = 72
	SessionTTL       = 24 * time.Hour
)
