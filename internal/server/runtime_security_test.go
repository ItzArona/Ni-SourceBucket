package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"ni-sourcebucket/internal/cloudflare"
	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/security"
)

func TestLegacyRuntimeUpdatesPreserveAccessAndExplicitDisable(t *testing.T) {
	f := newRealFixture(t)
	boundary, err := cloudflare.NewBoundary(f.cfg.Runtime())
	if err != nil {
		t.Fatal(err)
	}
	WithManagement(&realSettingsStore{service: f.security}, nil, boundary)(f.server)
	in := f.cfg.Runtime()
	in.CFRequireTunnel, in.CFAccessRequireMail = true, true
	in.CFAccessTeamDomain, in.CFAccessAudience = "https://test-team.cloudflareaccess.com", "expected-aud"
	in.TrustedProxies = []string{"127.0.0.1/32"}
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if w := f.do(http.MethodPut, "/api/v1/settings/runtime", string(body), "", true); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, suffix := range []string{"", `,"cf_require_tunnel":null,"cf_access_require_email":null,"cf_access_team_domain":null,"cf_access_audience":null`} {
		body := `{"public_url":"https://bucket.example","trusted_proxies":["127.0.0.1/32"],"default_storage":"local","mcp_enabled":true` + suffix + `}`
		if w := f.do(http.MethodPut, "/api/v1/settings/runtime", body, "", true); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		got := f.cfg.Runtime()
		if !got.CFRequireTunnel || !got.CFAccessRequireMail || got.CFAccessTeamDomain != in.CFAccessTeamDomain || got.CFAccessAudience != in.CFAccessAudience || !got.MCPEnabled {
			t.Fatal("basic/MCP settings update silently disabled Access", got)
		}
		persisted, err := f.security.GetRuntime(context.Background(), f.admin)
		if err != nil || persisted.CFAccessTeamDomain != in.CFAccessTeamDomain || !persisted.CFRequireTunnel {
			t.Fatal("Access policy lost from SQLite", persisted, err)
		}
	}
	// Restart with boot defaults: persisted security settings must still win.
	boot := &config.Config{PublicURL: "https://bucket.example", DefaultStorage: "local", MasterKey: f.cfg.MasterKey, SigningSecret: f.cfg.SigningSecret}
	if _, err := security.New(f.store, boot); err != nil {
		t.Fatal(err)
	}
	got := boot.Runtime()
	if !got.CFRequireTunnel || !got.CFAccessRequireMail || got.CFAccessTeamDomain != in.CFAccessTeamDomain || got.CFAccessAudience != in.CFAccessAudience || !got.MCPEnabled {
		t.Fatal("restart silently disabled persisted security settings", got)
	}
	r := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	r.RemoteAddr = "127.0.0.1:1234"
	if _, err := boundary.Check(r); !errors.Is(err, cloudflare.ErrTunnelRequired) {
		t.Fatal("active ingress policy not enforced", err)
	}
	r.Header.Set("CF-Connecting-IP", "203.0.113.8")
	if _, err := boundary.Check(r); !errors.Is(err, cloudflare.ErrAccessDenied) {
		t.Fatal("active Access policy not enforced", err)
	}
	invalid := `{"public_url":"https://bucket.example","trusted_proxies":["127.0.0.1/32"],"default_storage":"local","mcp_enabled":true,"cf_access_team_domain":"https://nested.test-team.cloudflareaccess.com"}`
	if w := f.do(http.MethodPut, "/api/v1/settings/runtime", invalid, "", true); w.Code != http.StatusBadRequest {
		t.Fatal("invalid issuer accepted", w.Code, w.Body.String())
	}
	if f.cfg.Runtime().CFAccessTeamDomain != in.CFAccessTeamDomain {
		t.Fatal("invalid update replaced security snapshot")
	}
	disabled := f.cfg.Runtime()
	disabled.CFRequireTunnel, disabled.CFAccessRequireMail = false, false
	disabled.CFAccessTeamDomain, disabled.CFAccessAudience = "", ""
	body, err = json.Marshal(disabled)
	if err != nil {
		t.Fatal(err)
	}
	if w := f.do(http.MethodPut, "/api/v1/settings/runtime", string(body), "", true); w.Code != http.StatusOK {
		t.Fatal("explicit security disable failed", w.Code, w.Body.String())
	}
	got = f.cfg.Runtime()
	if got.CFRequireTunnel || got.CFAccessRequireMail || got.CFAccessTeamDomain != "" || got.CFAccessAudience != "" {
		t.Fatal("explicit security disable was not applied", got)
	}
	if _, err := boundary.Check(r); err != nil {
		t.Fatal("explicit disable did not update active boundary", err)
	}
}
