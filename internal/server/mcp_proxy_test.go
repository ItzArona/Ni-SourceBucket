package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ni-sourcebucket/internal/cloudflare"
	"ni-sourcebucket/internal/domain"
)

// Only a real listener supplies http.LocalAddrContextKey to the MCP transport.
func TestMCPBehindLoopbackProxy(t *testing.T) {
	f := newRealFixture(t)
	_, key := f.token(t, "*", []string{
		"projects:read", "projects:write", "projects:delete", "versions:read", "versions:write",
		"versions:delete", "download", "links:read", "links:write",
	}, 60)
	runtime := f.cfg.Runtime()
	runtime.MCPEnabled = true
	runtime.TrustedProxies = []string{"127.0.0.1/32", "::1/128"}
	f.cfg.ApplyRuntime(runtime)
	boundary, err := cloudflare.NewBoundary(runtime)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(boundary.Middleware(f.server))
	defer srv.Close()
	const host = "bucket.example"
	post := func(authority, origin, body string, status int) []byte {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = authority
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", host)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Apikey", key)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if body != mcpInitialize {
			req.Header.Set("MCP-Protocol-Version", "2025-06-18")
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatalf("Host %q: got %d, want %d: %.150s (%v)", authority, resp.StatusCode, status, data, err)
		}
		return data
	}
	init := post(host, "", mcpInitialize, http.StatusOK)
	if !strings.Contains(string(init), `"protocolVersion":"2025-06-18"`) {
		t.Fatal("missing negotiated version")
	}
	post(host, "", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, http.StatusAccepted)
	list := post(host, runtime.PublicURL, mcpList, http.StatusOK)
	for _, name := range []string{"create_project", "update_project", "get_project", "list_projects"} {
		if !strings.Contains(string(list), `"name":"sourcebucket_`+name+`"`) {
			t.Fatalf("missing project tool %s", name)
		}
	}
	call := func(name string, args map[string]any) domain.Project {
		t.Helper()
		data := post(host, "", mcpCall(t, name, args), http.StatusOK)
		var reply struct {
			Result struct {
				StructuredContent struct {
					OK   bool
					Data domain.Project
				}
			}
		}
		if err := json.Unmarshal(data, &reply); err != nil || !reply.Result.StructuredContent.OK {
			t.Fatalf("%s failed: %.250s (%v)", name, data, err)
		}
		return reply.Result.StructuredContent.Data
	}
	p := call("create_project", map[string]any{"name": "First project", "type": "mod"})
	call("update_project", map[string]any{"project_id": p.ID, "name": "Updated"})
	if got := call("get_project", map[string]any{"project_id": p.ID}); got.ID == "" || got.ID != p.ID || got.Name != "Updated" {
		t.Fatal("project edit did not persist")
	}
	post(host, "https://other.example", mcpInitialize, http.StatusForbidden)
	post("other.example", "", mcpInitialize, http.StatusForbidden)
	post(host+":9443", "", mcpInitialize, http.StatusForbidden)
	post(srv.Listener.Addr().String(), "", mcpInitialize, http.StatusOK)
	// The proxy still reports HTTPS, but the configured public scheme no longer matches.
	runtime.PublicURL = "http://" + host
	f.cfg.ApplyRuntime(runtime)
	post(host, "", mcpInitialize, http.StatusForbidden)
	runtime.PublicURL = "https://other.example:9443"
	f.cfg.ApplyRuntime(runtime)
	post(host, "", mcpInitialize, http.StatusForbidden)
	post("other.example:9443", runtime.PublicURL, mcpInitialize, http.StatusOK)
	runtime.TrustedProxies = nil
	if err := boundary.Update(runtime); err != nil {
		t.Fatal(err)
	}
	post("other.example:9443", "", mcpInitialize, http.StatusForbidden)
}
