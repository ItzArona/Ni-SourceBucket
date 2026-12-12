package config

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Config contains boot-time secrets and a lock-protected runtime snapshot.
type Config struct {
	mu                      sync.RWMutex
	EnvFilePath             string
	Host                    string
	Port                    int
	PublicURL               string
	DataDir                 string
	DBPath                  string
	StorageDir              string
	MaxUploadBytes          int64
	MasterKey               []byte
	SigningSecret           []byte
	SetupToken              string
	GeneratedBoot           bool
	InitAdminUser           string
	InitAdminPass           string
	ResetAdminUser          string
	ResetAdminPass          string
	TrustedProxies          []string
	CFRequireTunnel         bool
	CFAccessRequireMail     bool
	CFAccessTeamDomain      string
	CFAccessAudience        string
	DefaultStorage          string
	DownloadPriority        string
	AutoSync                string
	CNBAuthMode             string
	CNBToken                string
	CNBRepo                 string
	CNBBranch               string
	MCPEnabled              bool
	GitHubAuthMode          string
	GitHubToken             string
	GitHubRepo              string
	GitHubBranch            string
	GitHubAppID             string
	GitHubInstallationID    string
	GitHubAppPrivateKeyPath string
}

type Runtime struct {
	PublicURL           string   `json:"public_url"`
	TrustedProxies      []string `json:"trusted_proxies"`
	CFRequireTunnel     bool     `json:"cf_require_tunnel"`
	CFAccessRequireMail bool     `json:"cf_access_require_email"`
	CFAccessTeamDomain  string   `json:"cf_access_team_domain"`
	CFAccessAudience    string   `json:"cf_access_audience"`
	DefaultStorage      string   `json:"default_storage"`
	DownloadPriority    string   `json:"download_priority"`
	AutoSync            string   `json:"auto_sync"`
	MCPEnabled          bool     `json:"mcp_enabled"`
}

func Load(envPath string) (*Config, error) {
	if envPath == "" {
		envPath = ".env"
	}
	fileVals, err := ParseDotEnvFile(envPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read env: %w", err)
	}
	get := func(key, fallback string) string {
		if v, ok := os.LookupEnv(key); ok {
			return v
		}
		if v, ok := fileVals[key]; ok {
			return v
		}
		return fallback
	}
	value := func(key, fallback string) string {
		if v := strings.TrimSpace(get(key, fallback)); v != "" {
			return v
		}
		return fallback
	}
	port, err := strconv.Atoi(value("NSB_PORT", "8480"))
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("NSB_PORT must be between 1 and 65535")
	}
	dataDir := value("NSB_DATA_DIR", "./data")
	cfg := &Config{
		EnvFilePath: envPath, Host: value("NSB_HOST", "127.0.0.1"), Port: port,
		DataDir: dataDir, DBPath: value("NSB_DB_PATH", filepath.Join(dataDir, "sourcebucket.db")),
		StorageDir:    value("NSB_STORAGE_DIR", filepath.Join(dataDir, "blobs")),
		InitAdminUser: strings.TrimSpace(get("NSB_INIT_ADMIN_USER", "")), InitAdminPass: get("NSB_INIT_ADMIN_PASS", ""),
		ResetAdminUser: strings.TrimSpace(get("NSB_RESET_ADMIN_USER", "")), ResetAdminPass: get("NSB_RESET_ADMIN_PASS", ""),
		GitHubAuthMode: value("NSB_GITHUB_AUTH_MODE", "none"), GitHubToken: get("NSB_GITHUB_TOKEN", ""),
		GitHubRepo: get("NSB_GITHUB_REPO", ""), GitHubBranch: value("NSB_GITHUB_BRANCH", "main"),
		GitHubAppID: get("NSB_GITHUB_APP_ID", ""), GitHubInstallationID: get("NSB_GITHUB_INSTALLATION_ID", ""),
		GitHubAppPrivateKeyPath: get("NSB_GITHUB_APP_PRIVATE_KEY_PATH", ""),
		CNBAuthMode:             value("NSB_CNB_AUTH_MODE", "none"), CNBToken: get("NSB_CNB_TOKEN", ""),
		CNBRepo: get("NSB_CNB_REPO", ""), CNBBranch: value("NSB_CNB_BRANCH", "main"),
		DownloadPriority: value("NSB_DOWNLOAD_PRIORITY", "local"), AutoSync: value("NSB_AUTO_SYNC", "off"),
	}
	cfg.MaxUploadBytes, err = strconv.ParseInt(value("NSB_MAX_UPLOAD_MB", "512"), 10, 64)
	if err != nil || cfg.MaxUploadBytes < 1 || cfg.MaxUploadBytes > 2048 {
		return nil, errors.New("NSB_MAX_UPLOAD_MB must be between 1 and 2048")
	}
	cfg.MaxUploadBytes *= 1024 * 1024
	cfg.PublicURL = strings.TrimRight(value("NSB_PUBLIC_URL", "http://"+net.JoinHostPort(cfg.Host, strconv.Itoa(port))), "/")
	cfg.DefaultStorage = value("NSB_DEFAULT_STORAGE", "local")
	cfg.TrustedProxies = []string{}
	for _, p := range strings.Split(get("NSB_TRUSTED_PROXIES", ""), ",") {
		if p = strings.TrimSpace(p); p != "" {
			cfg.TrustedProxies = append(cfg.TrustedProxies, p)
		}
	}
	for key, target := range map[string]*bool{"NSB_CF_REQUIRE_TUNNEL": &cfg.CFRequireTunnel, "NSB_CF_ACCESS_REQUIRE_EMAIL": &cfg.CFAccessRequireMail} {
		*target, err = strconv.ParseBool(value(key, "false"))
		if err != nil {
			return nil, fmt.Errorf("%s must be true or false", key)
		}
	}
	cfg.CFAccessTeamDomain = strings.TrimRight(get("NSB_CF_ACCESS_TEAM_DOMAIN", ""), "/")
	cfg.CFAccessAudience = get("NSB_CF_ACCESS_AUDIENCE", "")
	if err := ValidateRuntime(cfg.Runtime()); err != nil {
		return nil, err
	}
	if (cfg.InitAdminUser == "") != (cfg.InitAdminPass == "") {
		return nil, errors.New("both NSB_INIT_ADMIN_USER and NSB_INIT_ADMIN_PASS are required for headless setup")
	}
	if cfg.ResetAdminUser != "" && cfg.ResetAdminPass == "" {
		return nil, errors.New("NSB_RESET_ADMIN_PASS is required when NSB_RESET_ADMIN_USER is set")
	}
	for _, dir := range []string{cfg.DataDir, filepath.Dir(cfg.DBPath), cfg.StorageDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create runtime directory: %w", err)
		}
	}
	seedPath := filepath.Join(dataDir, ".vault_keys")
	seeds, err := ParseDotEnvFile(seedPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read vault keys: %w", err)
	}
	masterRaw, signingRaw := get("NSB_MASTER_KEY", ""), get("NSB_SIGNING_SECRET", "")
	if masterRaw == "" {
		masterRaw = seeds["NSB_MASTER_KEY"]
	}
	if signingRaw == "" {
		signingRaw = seeds["NSB_SIGNING_SECRET"]
	}
	cfg.MasterKey, err = decodeOrGenerateKey(masterRaw, 32)
	if err != nil {
		return nil, fmt.Errorf("NSB_MASTER_KEY: %w", err)
	}
	cfg.SigningSecret, err = decodeOrGenerateKey(signingRaw, 32)
	if err != nil {
		return nil, fmt.Errorf("NSB_SIGNING_SECRET: %w", err)
	}
	// Never start with an unpersisted key: that would silently destroy access after restart.
	if masterRaw == "" || signingRaw == "" {
		if err := WriteDotEnvUpdates(seedPath, map[string]string{"NSB_MASTER_KEY": hex.EncodeToString(cfg.MasterKey), "NSB_SIGNING_SECRET": hex.EncodeToString(cfg.SigningSecret)}); err != nil {
			return nil, fmt.Errorf("persist vault keys: %w", err)
		}
	}
	cfg.SetupToken = get("NSB_SETUP_TOKEN", "")
	if cfg.SetupToken == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		cfg.SetupToken = "nsb-setup-" + hex.EncodeToString(b)
		cfg.GeneratedBoot = true
	} else if len(cfg.SetupToken) < 20 {
		return nil, errors.New("NSB_SETUP_TOKEN must contain at least 20 characters")
	}
	return cfg, nil
}

func decodeOrGenerateKey(raw string, size int) ([]byte, error) {
	if raw != "" {
		b, err := hex.DecodeString(raw)
		if err != nil || len(b) != size {
			return nil, fmt.Errorf("expected exactly %d hexadecimal characters; invalid keys are never regenerated", size*2)
		}
		return b, nil
	}
	b := make([]byte, size)
	_, err := rand.Read(b)
	return b, err
}

func ValidateRuntime(r Runtime) error {
	u, err := url.Parse(r.PublicURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return errors.New("public_url must be an HTTP(S) origin without a path, query or credentials")
	}
	if strings.ContainsAny(r.PublicURL, "\r\n") {
		return errors.New("invalid public_url")
	}
	if !ValidBackend(r.DefaultStorage) {
		return errors.New("unsupported default_storage")
	}
	if r.DownloadPriority != "" && r.DownloadPriority != "local" && r.DownloadPriority != "github" && r.DownloadPriority != "cnb" {
		return errors.New("unsupported download_priority")
	}
	switch r.AutoSync {
	case "", "off", "all", "cloud", "local", "github", "cnb":
	default:
		return errors.New("unsupported auto_sync")
	}
	if r.AutoSync != "" && r.AutoSync != "off" && r.AutoSync == storageSource(r.DefaultStorage) {
		return errors.New("auto_sync must not target the default storage source")
	}
	for _, p := range r.TrustedProxies {
		if _, err := netip.ParsePrefix(p); err != nil {
			return fmt.Errorf("invalid trusted proxy CIDR: %s", p)
		}
	}
	if r.CFAccessTeamDomain != "" {
		u, err := url.Parse(r.CFAccessTeamDomain)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !strings.HasSuffix(u.Hostname(), ".cloudflareaccess.com") || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("Access team domain must be https://TEAM.cloudflareaccess.com")
		}
	}
	if (r.CFAccessTeamDomain == "") != (r.CFAccessAudience == "") {
		return errors.New("Access team domain and audience must be configured together")
	}
	if r.CFAccessRequireMail && r.CFAccessTeamDomain == "" {
		return errors.New("requiring Access email also requires JWT team domain and audience validation")
	}
	return nil
}

func ValidBackend(b string) bool {
	switch b {
	case "local", "github_release", "github_contents", "github_gist", "cnb_repo", "cnb_release":
		return true
	}
	return false
}

func storageSource(backend string) string {
	if strings.HasPrefix(backend, "github_") {
		return "github"
	}
	if strings.HasPrefix(backend, "cnb_") {
		return "cnb"
	}
	return "local"
}

func ParseDotEnvFile(path string) (map[string]string, error) {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 4096), 1024*1024)
	for s.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(s.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		i := strings.IndexByte(line, '=')
		if i <= 0 {
			return nil, errors.New("malformed .env assignment")
		}
		k, v := strings.TrimSpace(line[:i]), strings.TrimSpace(line[i+1:])
		if strings.HasPrefix(v, "\"") {
			v, err = strconv.Unquote(v)
			if err != nil {
				return nil, fmt.Errorf("invalid quoted value for %s", k)
			}
		} else if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
			v = v[1 : len(v)-1]
		} else if i := strings.Index(v, " #"); i >= 0 {
			v = strings.TrimSpace(v[:i])
		}
		out[k] = v
	}
	return out, s.Err()
}

// WriteDotEnvUpdates atomically merges values, preserves comments, and tightens file permissions.
func WriteDotEnvUpdates(path string, updates map[string]string) error {
	lines := []string{"# Ni-SourceBucket configuration", ""}
	data, err := os.ReadFile(path)
	if err == nil {
		lines = strings.Split(strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"), "\n")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	seen := map[string]bool{}
	result := []string{}
	for _, line := range lines {
		clean := strings.TrimPrefix(strings.TrimSpace(line), "export ")
		if !strings.HasPrefix(clean, "#") {
			if i := strings.IndexByte(clean, '='); i > 0 {
				k := strings.TrimSpace(clean[:i])
				if v, ok := updates[k]; ok {
					if !seen[k] {
						result = append(result, k+"="+strconv.Quote(v))
						seen[k] = true
					}
					continue
				}
			}
		}
		result = append(result, line)
	}
	keys := []string{}
	for k := range updates {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.ContainsAny(k, "\r\n= \t") {
			return errors.New("invalid env key")
		}
		result = append(result, k+"="+strconv.Quote(updates[k]))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".nsb-env-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(strings.Join(result, "\n") + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Config) Runtime() Runtime {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Runtime{
		PublicURL: c.PublicURL, TrustedProxies: append([]string{}, c.TrustedProxies...),
		CFRequireTunnel: c.CFRequireTunnel, CFAccessRequireMail: c.CFAccessRequireMail,
		CFAccessTeamDomain: c.CFAccessTeamDomain, CFAccessAudience: c.CFAccessAudience,
		DefaultStorage: c.DefaultStorage, DownloadPriority: c.DownloadPriority, AutoSync: c.AutoSync, MCPEnabled: c.MCPEnabled,
	}
}

func (c *Config) ApplyRuntime(r Runtime) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.PublicURL = strings.TrimRight(r.PublicURL, "/")
	c.TrustedProxies = append([]string{}, r.TrustedProxies...)
	c.CFRequireTunnel, c.CFAccessRequireMail = r.CFRequireTunnel, r.CFAccessRequireMail
	c.CFAccessTeamDomain, c.CFAccessAudience = r.CFAccessTeamDomain, r.CFAccessAudience
	c.DefaultStorage = r.DefaultStorage
	c.DownloadPriority, c.AutoSync = r.DownloadPriority, r.AutoSync
	c.MCPEnabled = r.MCPEnabled
}

func (c *Config) ExportSafeEnvMap(includeSecrets bool) map[string]string {
	r := c.Runtime()
	m := map[string]string{
		"NSB_HOST": c.Host, "NSB_PORT": strconv.Itoa(c.Port), "NSB_PUBLIC_URL": r.PublicURL,
		"NSB_DATA_DIR": c.DataDir, "NSB_DB_PATH": c.DBPath, "NSB_STORAGE_DIR": c.StorageDir,
		"NSB_MAX_UPLOAD_MB":   strconv.FormatInt(c.MaxUploadBytes/(1024*1024), 10),
		"NSB_TRUSTED_PROXIES": strings.Join(r.TrustedProxies, ","), "NSB_DEFAULT_STORAGE": r.DefaultStorage,
		"NSB_CF_REQUIRE_TUNNEL": strconv.FormatBool(r.CFRequireTunnel), "NSB_CF_ACCESS_REQUIRE_EMAIL": strconv.FormatBool(r.CFAccessRequireMail),
		"NSB_CF_ACCESS_TEAM_DOMAIN": r.CFAccessTeamDomain, "NSB_CF_ACCESS_AUDIENCE": r.CFAccessAudience,
	}
	if includeSecrets {
		m["NSB_MASTER_KEY"] = hex.EncodeToString(c.MasterKey)
		m["NSB_SIGNING_SECRET"] = hex.EncodeToString(c.SigningSecret)
	}
	return m
}
