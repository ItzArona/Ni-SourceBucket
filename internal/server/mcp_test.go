package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

const mcpInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test-client","version":"1.0"}}}`
const mcpList = `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`

func mcpCall(t *testing.T, name string, arguments any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": "sourcebucket_" + name, "arguments": arguments}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func mcpHTTP(handler http.Handler, method, target, body, key string, headers map[string]string, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if key != "" {
		request.Header.Set("Apikey", key)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func enableMCP(f *realFixture) {
	runtime := f.cfg.Runtime()
	runtime.MCPEnabled = true
	f.cfg.ApplyRuntime(runtime)
}

func TestMCPDisabledIsUniformAndPrivate(t *testing.T) {
	server := testServer()
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete, http.MethodOptions, http.MethodTrace} {
		for _, key := range []string{"", "bad-key", "api-secret"} {
			response := mcpHTTP(server, method, "/mcp", mcpInitialize, key, nil, &http.Cookie{Name: sessionCookie, Value: "session-secret"})
			if response.Code != http.StatusNotFound || strings.TrimSpace(response.Body.String()) != `{"error":"MCP not available"}` {
				t.Fatalf("disabled %s key=%q: %d %s", method, key, response.Code, response.Body.String())
			}
			if response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("CDN-Cache-Control") != "no-store" {
				t.Fatalf("disabled response can be cached: %+v", response.Header())
			}
		}
	}
}

func TestMCPOversizedRequestAuthenticatesAndDisabledRemainsUniform(t *testing.T) {
	server := testServer()
	longTarget := "/mcp?ignored=" + strings.Repeat("x", 4100)
	for _, tc := range []struct {
		name   string
		key    string
		status int
	}{
		{"disabled without key", "", http.StatusNotFound},
		{"disabled with key", "api-secret", http.StatusNotFound},
	} {
		response := mcpHTTP(server, http.MethodPost, longTarget, mcpInitialize, tc.key, nil, nil)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), "MCP not available") {
			t.Fatalf("%s: %d %s", tc.name, response.Code, response.Body.String())
		}
	}
	runtime := server.cfg.Runtime()
	runtime.MCPEnabled = true
	server.cfg.ApplyRuntime(runtime)
	response := mcpHTTP(server, http.MethodPost, longTarget, mcpInitialize, "", nil, nil)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("oversized URI bypassed mandatory header validation: %d %s", response.Code, response.Body.String())
	}
	response = mcpHTTP(server, http.MethodPost, longTarget, mcpInitialize, "api-secret", nil, nil)
	if response.Code != http.StatusRequestURITooLong {
		t.Fatalf("authenticated oversized URI not rejected: %d %s", response.Code, response.Body.String())
	}
}

func TestMCPRequiresUnambiguousApikeyOnEveryMessage(t *testing.T) {
	server := testServer()
	runtime := server.cfg.Runtime()
	runtime.MCPEnabled = true
	server.cfg.ApplyRuntime(runtime)
	bodies := []string{mcpInitialize, mcpList, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, mcpCall(t, "workshop_capabilities", map[string]any{})}
	for _, body := range bodies {
		for _, tc := range []struct {
			key     string
			target  string
			headers map[string]string
		}{
			{"", "/mcp", nil},
			{"bad-key", "/mcp", nil},
			{"", "/mcp?Apikey=api-secret&api_key=api-secret", nil},
			{"", "/mcp", map[string]string{"X-API-Key": "api-secret"}},
			{"", "/mcp", map[string]string{"Authorization": "Bearer api-secret"}},
			{"api-secret,api-secret", "/mcp", nil},
			{" api-secret", "/mcp", nil},
			{"api-secret ", "/mcp", nil},
		} {
			response := mcpHTTP(server, http.MethodPost, tc.target, body, tc.key, tc.headers, &http.Cookie{Name: sessionCookie, Value: "session-secret"})
			if response.Code != http.StatusUnauthorized || strings.Contains(response.Body.String(), "protocolVersion") {
				t.Fatalf("missing/invalid Apikey accepted with session: %d %s", response.Code, response.Body.String())
			}
		}
	}
	request := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(mcpInitialize))
	request.Header.Add("Apikey", "api-secret")
	request.Header.Add("Apikey", "api-secret")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate Apikey headers accepted: %d %s", response.Code, response.Body.String())
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodOptions, http.MethodTrace} {
		if response := mcpHTTP(server, method, "/mcp", "", "", nil, nil); response.Code != http.StatusUnauthorized {
			t.Fatalf("%s bypassed API key authentication: %d %s", method, response.Code, response.Body.String())
		}
	}
}

func TestMCPRealAPIKeyRateScopesRevocationAndDisable(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	allowed := f.project(t, "mcp-allowed")
	private := f.project(t, "mcp-private")
	_, limited := f.token(t, allowed.ID, []string{security.ActionProjectsRead}, 1)
	read := mcpCall(t, "get_project", map[string]any{"project_id": allowed.ID})
	response := mcpHTTP(f.server, http.MethodPost, "/mcp", read, limited, nil, nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"ok":true`) {
		t.Fatalf("shared backend double-charged API key: %d %s", response.Code, response.Body.String())
	}
	if response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpList, limited, nil, nil); response.Code != http.StatusTooManyRequests {
		t.Fatalf("MCP discovery did not charge auth quota: %d %s", response.Code, response.Body.String())
	}
	token, key := f.token(t, allowed.ID, []string{security.ActionProjectsRead}, 50)
	listed := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpCall(t, "list_projects", map[string]any{}), key, nil, nil)
	if !strings.Contains(listed.Body.String(), allowed.ID) || strings.Contains(listed.Body.String(), private.ID) {
		t.Fatalf("project-scoped MCP list leaked: %d %s", listed.Code, listed.Body.String())
	}
	for _, body := range []string{
		mcpCall(t, "get_project", map[string]any{"project_id": private.ID}),
		mcpCall(t, "update_project", map[string]any{"project_id": allowed.ID, "name": "not-allowed"}),
	} {
		response := mcpHTTP(f.server, http.MethodPost, "/mcp", body, key, nil, nil)
		if !strings.Contains(response.Body.String(), `"isError":true`) || !strings.Contains(response.Body.String(), `"code":"forbidden"`) {
			t.Fatalf("MCP bypassed normal permissions: %d %s", response.Code, response.Body.String())
		}
	}
	initialized := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpInitialize, key, nil, nil)
	if initialized.Code != http.StatusOK {
		t.Fatal(initialized.Code, initialized.Body.String())
	}
	runtime := f.cfg.Runtime()
	runtime.MCPEnabled = false
	f.cfg.ApplyRuntime(runtime)
	if response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpList, key, map[string]string{"Mcp-Session-Id": "forged"}, nil); response.Code != http.StatusNotFound {
		t.Fatalf("disable did not invalidate initialized client: %d %s", response.Code, response.Body.String())
	}
	enableMCP(f)
	if err := f.security.RevokeToken(context.Background(), f.admin, token.ID); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{mcpInitialize, mcpList, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, read} {
		if response := mcpHTTP(f.server, http.MethodPost, "/mcp", body, key, map[string]string{"Mcp-Session-Id": "forged"}, f.cookie); response.Code != http.StatusUnauthorized {
			t.Fatalf("revoked key reused with initialized session: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestMCPRejectsExpiredAndIPRestrictedKeysAndForeignOrigin(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	project := f.project(t, "mcp-auth")
	token, key := f.token(t, project.ID, []string{security.ActionProjectsRead}, 20)
	if _, err := f.store.DB().Exec("UPDATE api_tokens SET created_at=?, expires_at=? WHERE id=?", time.Now().Add(-2*time.Hour).Unix(), time.Now().Add(-time.Hour).Unix(), token.ID); err != nil {
		t.Fatal(err)
	}
	if response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpInitialize, key, nil, f.cookie); response.Code != http.StatusUnauthorized {
		t.Fatalf("expired MCP key accepted: %d %s", response.Code, response.Body.String())
	}
	_, restricted, err := f.security.CreateToken(context.Background(), f.admin, security.TokenInput{Name: "IP restricted", Actions: []string{security.ActionProjectsRead}, ProjectIDs: []string{project.ID}, RateLimit: 10, ExpiresAt: time.Now().Add(time.Hour).Unix(), IPAllowlist: []string{"203.0.113.0/24"}})
	if err != nil {
		t.Fatal(err)
	}
	if response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpList, restricted, nil, nil); response.Code != http.StatusForbidden {
		t.Fatalf("IP-restricted MCP key accepted: %d %s", response.Code, response.Body.String())
	}
	_, valid := f.token(t, project.ID, []string{security.ActionProjectsRead}, 20)
	response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpInitialize, valid, map[string]string{"Origin": "https://evil.example"}, nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin MCP allowed: %d %s", response.Code, response.Body.String())
	}
}

func TestMCPGetReleaseChecksActualProjectAndVersionReadScope(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	allowed := f.project(t, "mcp-release-one")
	private := f.project(t, "mcp-release-two")
	version := domain.Version{ID: "mcp-private-release", ProjectID: private.ID, VersionNumber: "1.0", Filename: "private.jar", Name: "Private Release", Channel: "release"}
	created, err := f.security.CreateVersion(context.Background(), f.admin, private.ID, version)
	if err != nil {
		t.Fatal(err)
	}
	_, key := f.token(t, allowed.ID, []string{security.ActionVersionsRead}, 20)
	for _, projectID := range []string{allowed.ID, private.ID} {
		response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpCall(t, "get_release", map[string]any{"project_id": projectID, "version_id": created.ID}), key, nil, nil)
		if !strings.Contains(response.Body.String(), `"isError":true`) || strings.Contains(response.Body.String(), "Private Release") || strings.Contains(response.Body.String(), "private.jar") {
			t.Fatalf("MCP raw release lookup escaped authorization: %d %s", response.Code, response.Body.String())
		}
	}
	_, downloadOnly := f.token(t, private.ID, []string{security.ActionDownload}, 20)
	response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpCall(t, "get_release", map[string]any{"project_id": private.ID, "version_id": created.ID}), downloadOnly, nil, nil)
	if !strings.Contains(response.Body.String(), `"code":"forbidden"`) || strings.Contains(response.Body.String(), "Private Release") {
		t.Fatalf("download-only key read metadata via MCP: %d %s", response.Code, response.Body.String())
	}
}

func TestMCPAdminRuntimeTogglePersistsAndAPIKeyCannotChangeIt(t *testing.T) {
	f := newRealFixture(t)
	WithManagement(&realSettingsStore{service: f.security}, nil, nil)(f.server)
	response := f.do(http.MethodGet, "/api/v1/settings/runtime", "", "", true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"mcp_enabled":false`) {
		t.Fatalf("MCP is not disabled by default: %d %s", response.Code, response.Body.String())
	}
	value := f.cfg.Runtime()
	value.MCPEnabled = true
	body, _ := json.Marshal(value)
	response = f.do(http.MethodPut, "/api/v1/settings/runtime", string(body), "", true)
	if response.Code != http.StatusOK || !f.cfg.Runtime().MCPEnabled {
		t.Fatalf("admin toggle did not apply: %d %s", response.Code, response.Body.String())
	}
	persisted, err := f.security.GetRuntime(context.Background(), f.admin)
	if err != nil || !persisted.MCPEnabled {
		t.Fatalf("toggle not persisted: %+v %v", persisted, err)
	}
	project := f.project(t, "mcp-settings")
	_, key := f.token(t, project.ID, []string{security.ActionProjectsRead}, 20)
	if response := f.do(http.MethodPut, "/api/v1/settings/runtime", string(body), key, false); response.Code != http.StatusForbidden {
		t.Fatalf("API key modified workshop settings: %d %s", response.Code, response.Body.String())
	}
	for _, body := range []string{
		mcpCall(t, "settings", map[string]any{}),
		mcpCall(t, "list_keys", map[string]any{}),
		mcpCall(t, "workshop_capabilities", map[string]any{"admin": true}),
	} {
		response := mcpHTTP(f.server, http.MethodPost, "/mcp", body, key, nil, nil)
		if !strings.Contains(response.Body.String(), `"error"`) || strings.Contains(response.Body.String(), string(f.cfg.MasterKey)) {
			t.Fatalf("unsafe MCP tool exposed: %d %s", response.Code, response.Body.String())
		}
	}
}

func TestMCPReleaseConflictIsActionableAndNeverOverwrites(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	project := f.project(t, "mcp-publish")
	_, key := f.token(t, project.ID, []string{security.ActionVersionsWrite, security.ActionVersionsRead}, 50)
	publish := func(version, filename string) *httptest.ResponseRecorder {
		return publishViaMCPTicket(t, f.server, project.ID, key, version, filename)
	}
	first := publish("1.0.0", "mod-1.0.0.jar")
	if first.Code != http.StatusCreated {
		t.Fatalf("publish failed: %d %s", first.Code, first.Body.String())
	}
	for _, values := range [][2]string{{"1.0.0", "mod-renamed.jar"}, {"2.0.0", "mod-1.0.0.jar"}} {
		response := publish(values[0], values[1])
		if response.Code != http.StatusConflict || !strings.Contains(strings.ToLower(response.Body.String()), "increment version_number") {
			t.Fatalf("duplicate accepted or not actionable: %d %s", response.Code, response.Body.String())
		}
	}
	versions, err := f.store.ListVersions(context.Background(), project.ID)
	if err != nil || len(versions) != 1 || versions[0].VersionNumber != "1.0.0" || versions[0].Filename != "mod-1.0.0.jar" {
		t.Fatalf("duplicate overwrote existing release: %+v %v", versions, err)
	}
	// A different release targeting the same game version is a valid update.
	if response := publish("2.0.0", "mod-2.0.0.jar"); response.Code != http.StatusCreated {
		t.Fatalf("valid same-Minecraft-version update denied: %d %s", response.Code, response.Body.String())
	}
}

// publishViaMCPTicket mints a publish upload ticket through the real MCP tool
// call (exactly as an agent would), then streams the fixture archive to the
// returned upload_url exactly like curl/Invoke-WebRequest would from a
// terminal, with no base64 and no archive bytes inside the tool call. The
// returned response is the PUT's own plain REST result, which is where a
// release conflict is now detected: it was always deferred until the archive
// was actually available, the same as the REST multipart path.
func publishViaMCPTicket(t *testing.T, server *Server, projectID, key, version, filename string) *httptest.ResponseRecorder {
	t.Helper()
	archive := archiveFixture(t)
	sum := sha256.Sum256(archive)
	minted := mcpHTTP(server, http.MethodPost, "/mcp", mcpCall(t, "publish_release", map[string]any{
		"project_id": projectID, "version_number": version, "filename": filename,
		"sha256": hex.EncodeToString(sum[:]), "size": len(archive), "mc_versions": []string{"1.21"}, "loaders": []string{"fabric"},
	}), key, nil, nil)
	if minted.Code != http.StatusOK || !strings.Contains(minted.Body.String(), `"ok":true`) {
		return minted
	}
	var envelope struct {
		Result struct {
			StructuredContent struct {
				Data struct {
					UploadURL string `json:"upload_url"`
				} `json:"data"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	if err := json.Unmarshal(minted.Body.Bytes(), &envelope); err != nil || envelope.Result.StructuredContent.Data.UploadURL == "" {
		t.Fatalf("ticket response missing upload_url: %s", minted.Body.String())
	}
	const origin = "https://bucket.example"
	uploadPath := strings.TrimPrefix(envelope.Result.StructuredContent.Data.UploadURL, origin)
	w := httptest.NewRecorder()
	server.ServeHTTP(w, httptest.NewRequest(http.MethodPut, uploadPath, bytes.NewReader(archive)))
	return w
}
