package domain

// JSON models are shared by the HTTP API, persistence layer, and storage engines.
type Metadata struct {
	Type          string            `json:"type"`
	Name          string            `json:"name"`
	Summary       string            `json:"summary"`
	Version       string            `json:"version"`
	ModID         string            `json:"mod_id"`
	Loaders       []string          `json:"loaders"`
	MCVersions    []string          `json:"mc_versions"`
	Dependencies  map[string]string `json:"dependencies"`
	Environment   string            `json:"environment"`
	License       string            `json:"license"`
	Authors       []string          `json:"authors"`
	Icon          string            `json:"icon"`
	SHA1          string            `json:"sha1"`
	SHA512        string            `json:"sha512"`
	Size          int64             `json:"size"`
	Warnings      []string          `json:"warnings"`
	Compatibility Compatibility     `json:"compatibility"`
}

// Hints never assert exact compatibility; only mc_versions carries declarations.
type CompatibilityHint struct {
	Source    string `json:"source"`
	Kind      string `json:"kind"`
	Value     string `json:"value"`
	Uncertain bool   `json:"uncertain"`
}

type Compatibility struct {
	RequiresConfirmation bool                `json:"requires_confirmation"`
	Sources              []string            `json:"sources"`
	Hints                []CompatibilityHint `json:"hints"`
	PackFormat           any                 `json:"pack_format,omitempty"`
	SupportedFormats     any                 `json:"supported_formats,omitempty"`
}

type Project struct {
	ID                  string   `json:"id"`
	Slug                string   `json:"slug"`
	Name                string   `json:"name"`
	Summary             string   `json:"summary"`
	Description         string   `json:"description"`
	Type                string   `json:"type"`
	Icon                string   `json:"icon"`
	Tags                []string `json:"tags"`
	MCVersions          []string `json:"mc_versions"`
	Loaders             []string `json:"loaders"`
	AggregateMCVersions []string `json:"aggregate_mc_versions"`
	AggregateLoaders    []string `json:"aggregate_loaders"`
	CreatedAt           int64    `json:"created_at"`
	UpdatedAt           int64    `json:"updated_at"`
	VersionCount        int      `json:"version_count"`
	Downloads           int64    `json:"downloads"`
}

type StoredObject struct {
	Backend    string         `json:"backend"`
	Key        string         `json:"key"`
	Repo       string         `json:"repo,omitempty"`
	Branch     string         `json:"branch,omitempty"`
	Path       string         `json:"path,omitempty"`
	AssetID    int64          `json:"asset_id,omitempty"`
	ReleaseID  int64          `json:"release_id,omitempty"`
	AssetRef   string         `json:"asset_ref,omitempty"`
	ReleaseRef string         `json:"release_ref,omitempty"`
	Tag        string         `json:"tag,omitempty"`
	GistID     string         `json:"gist_id,omitempty"`
	SHA        string         `json:"sha,omitempty"`
	Encrypted  bool           `json:"encrypted"`
	Size       int64          `json:"size"`
	Replicas   []StoredObject `json:"replicas,omitempty"`
}

type Version struct {
	ID              string       `json:"id"`
	ProjectID       string       `json:"project_id"`
	Name            string       `json:"name"`
	VersionNumber   string       `json:"version_number"`
	Channel         string       `json:"channel"`
	Changelog       string       `json:"changelog"`
	Filename        string       `json:"filename"`
	Size            int64        `json:"size"`
	SHA1            string       `json:"sha1"`
	SHA512          string       `json:"sha512"`
	Loaders         []string     `json:"loaders"`
	MCVersions      []string     `json:"mc_versions"`
	Metadata        Metadata     `json:"metadata"`
	Storage         StoredObject `json:"-"`
	Backend         string       `json:"backend"`
	StorageBackends []string     `json:"storage_backends"`
	SyncFailures    []string     `json:"sync_failures,omitempty"`
	CreatedAt       int64        `json:"created_at"`
	Downloads       int64        `json:"downloads"`
}

type Token struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Prefix      string   `json:"prefix"`
	Hash        string   `json:"-"`
	Actions     []string `json:"actions"`
	ProjectIDs  []string `json:"project_ids"`
	IPAllowlist []string `json:"ip_allowlist"`
	RateLimit   int      `json:"rate_limit"`
	ExpiresAt   int64    `json:"expires_at"`
	CreatedAt   int64    `json:"created_at"`
	LastUsedAt  int64    `json:"last_used_at"`
	Revoked     bool     `json:"revoked"`
}

type SignedLink struct {
	ID        string `json:"id"`
	VersionID string `json:"version_id"`
	ProjectID string `json:"project_id"`
	CreatedBy string `json:"created_by"`
	ExpiresAt int64  `json:"expires_at"`
	MaxUses   int    `json:"max_uses"`
	Uses      int    `json:"uses"`
	CreatedAt int64  `json:"created_at"`
	Revoked   bool   `json:"revoked"`
	URL       string `json:"url,omitempty"`
}

type Audit struct {
	ID        int64  `json:"id"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	IP        string `json:"ip"`
	Status    int    `json:"status"`
	CreatedAt int64  `json:"created_at"`
}

type GitHubConfig struct {
	AuthMode       string `json:"auth_mode"`
	Token          string `json:"token,omitempty"`
	Repo           string `json:"repo"`
	Branch         string `json:"branch"`
	AppID          string `json:"app_id"`
	InstallationID string `json:"installation_id"`
	PrivateKey     string `json:"private_key,omitempty"`
}

type RepositoryInfo struct {
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	CanPush       bool   `json:"can_push"`
	AuthMode      string `json:"auth_mode"`
}
