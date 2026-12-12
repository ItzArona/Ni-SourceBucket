package config

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccessBootDefaultsAndExplicitSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NSB_DATA_DIR", dir)
	t.Setenv("NSB_DB_PATH", filepath.Join(dir, "test.db"))
	t.Setenv("NSB_STORAGE_DIR", filepath.Join(dir, "blobs"))
	t.Setenv("NSB_PUBLIC_URL", "https://bucket.example")
	t.Setenv("NSB_MASTER_KEY", strings.Repeat("1", 64))
	t.Setenv("NSB_SIGNING_SECRET", strings.Repeat("2", 64))
	t.Setenv("NSB_TRUSTED_PROXIES", "")
	t.Setenv("NSB_CF_REQUIRE_TUNNEL", "false")
	t.Setenv("NSB_CF_ACCESS_REQUIRE_EMAIL", "false")
	t.Setenv("NSB_CF_ACCESS_TEAM_DOMAIN", "")
	t.Setenv("NSB_CF_ACCESS_AUDIENCE", "")
	cfg, err := Load(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	r := cfg.Runtime()
	if r.CFRequireTunnel || r.CFAccessRequireMail || r.CFAccessTeamDomain != "" || r.CFAccessAudience != "" || r.MCPEnabled || len(r.TrustedProxies) != 0 {
		t.Fatalf("security policy unexpectedly enabled by default: %+v", r)
	}
	t.Setenv("NSB_CF_REQUIRE_TUNNEL", "true")
	t.Setenv("NSB_CF_ACCESS_REQUIRE_EMAIL", "true")
	t.Setenv("NSB_CF_ACCESS_TEAM_DOMAIN", "https://test-team.cloudflareaccess.com")
	t.Setenv("NSB_CF_ACCESS_AUDIENCE", "expected-aud")
	cfg, err = Load(filepath.Join(dir, ".env"))
	if err != nil {
		t.Fatal(err)
	}
	r = cfg.Runtime()
	if !r.CFRequireTunnel || !r.CFAccessRequireMail || r.CFAccessTeamDomain != "https://test-team.cloudflareaccess.com" || r.CFAccessAudience != "expected-aud" {
		t.Fatalf("explicit security policy lost: %+v", r)
	}
	cfg.ApplyRuntime(r)
	encoded, err := json.Marshal(cfg.Runtime())
	if err != nil {
		t.Fatal(err)
	}
	var restored Runtime
	if err := json.Unmarshal(encoded, &restored); err != nil || !restored.CFRequireTunnel || !restored.CFAccessRequireMail || restored.CFAccessAudience != r.CFAccessAudience {
		t.Fatalf("security fields lost on JSON roundtrip: %s (%v)", encoded, err)
	}
	env := cfg.ExportSafeEnvMap(false)
	if env["NSB_CF_REQUIRE_TUNNEL"] != "true" || env["NSB_CF_ACCESS_REQUIRE_EMAIL"] != "true" || env["NSB_CF_ACCESS_TEAM_DOMAIN"] != r.CFAccessTeamDomain || env["NSB_CF_ACCESS_AUDIENCE"] != r.CFAccessAudience {
		t.Fatal("safe env snapshot lost boundary settings", env)
	}
	t.Setenv("NSB_CF_REQUIRE_TUNNEL", "not-a-boolean")
	if _, err := Load(filepath.Join(dir, ".env")); err == nil {
		t.Fatal("invalid ingress flag silently disabled the policy")
	}
}

func TestAccessRuntimeRejectsIncompletePolicy(t *testing.T) {
	for _, tc := range []struct {
		name   string
		domain string
		aud    string
		mail   bool
	}{
		{name: "audience without issuer", aud: "expected-aud"},
		{name: "issuer without audience", domain: "https://test-team.cloudflareaccess.com"},
		{name: "email without issuer", mail: true},
		{name: "non-HTTPS issuer", domain: "http://test-team.cloudflareaccess.com", aud: "expected-aud"},
		{name: "arbitrary issuer", domain: "https://example.test", aud: "expected-aud"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := Runtime{PublicURL: "https://bucket.example", DefaultStorage: "local", CFAccessTeamDomain: tc.domain, CFAccessAudience: tc.aud, CFAccessRequireMail: tc.mail}
			if ValidateRuntime(in) == nil {
				t.Fatal("invalid Access policy accepted", in)
			}
		})
	}
}
