package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestOptionalTokenExpiryAndFirstMCPProject(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	const path = "/api/v1/tokens"
	type tokenResult struct {
		ID        string `json:"id"`
		ExpiresAt *int64 `json:"expires_at"`
	}
	deadlines := make(map[string]int64)
	create := func(scope, expiry string, want int64) (string, string) {
		t.Helper()
		body := `{"name":"MCP","actions":["projects:write"],"rate_limit":60,"project_ids":` + scope + expiry + `}`
		w := f.do(http.MethodPost, path, body, "", true)
		var result struct {
			Data struct {
				Token  tokenResult `json:"token"`
				Secret string      `json:"secret"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusCreated {
			t.Fatalf("create token: status=%d err=%v", w.Code, err)
		}
		token := result.Data.Token
		if token.ID == "" || result.Data.Secret == "" || token.ExpiresAt == nil || *token.ExpiresAt != want {
			t.Fatalf("missing token or unexpected expiry (want %d)", want)
		}
		deadlines[token.ID] = want
		return token.ID, result.Data.Secret
	}

	id, key := create(`["*"]`, "", 0)
	create(`["*"]`, `,"expires_at":0`, 0)
	_, empty := create(`[]`, `,"expires_at":0`, 0)
	future := time.Now().Add(time.Hour).Unix()
	create(`["*"]`, `,"expires_at":`+timeInt(future), future)
	w := f.do(http.MethodGet, path, "", "", true)
	var list struct {
		Data []tokenResult `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK || len(list.Data) != len(deadlines) {
		t.Fatalf("list tokens: status=%d err=%v count=%d", w.Code, err, len(list.Data))
	}
	for _, token := range list.Data {
		want, ok := deadlines[token.ID]
		if !ok || token.ExpiresAt == nil || *token.ExpiresAt != want {
			t.Fatalf("listed token has wrong deadline, want %d", want)
		}
		delete(deadlines, token.ID)
	}

	call := mcpCall(t, "create_project", map[string]any{"name": "First project", "type": "mod"})
	denied := mcpHTTP(f.server, http.MethodPost, "/mcp", call, empty, nil, nil)
	if denied.Code != http.StatusOK || !strings.Contains(denied.Body.String(), `"code":"forbidden"`) {
		t.Fatal("empty scope must not allow project creation")
	}
	created := mcpHTTP(f.server, http.MethodPost, "/mcp", call, key, nil, nil)
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), `"ok":true`) {
		t.Fatalf("failed to create first MCP project: status=%d", created.Code)
	}
	if w := f.do(http.MethodDelete, path+"/"+id, "", "", true); w.Code != http.StatusOK {
		t.Fatalf("revoke permanent token: status=%d", w.Code)
	}
	if w := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpList, key, nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked token: status=%d", w.Code)
	}
}

func TestTokenCreationRejectsInvalidDeadlinesAndAdminActions(t *testing.T) {
	f := newRealFixture(t)
	check := func(action, expiry, scope string) {
		t.Helper()
		body := `{"name":"invalid","actions":["` + action + `"],"rate_limit":60,"project_ids":` + scope + `,"expires_at":` + expiry + `}`
		if w := f.do(http.MethodPost, "/api/v1/tokens", body, "", true); w.Code != http.StatusBadRequest {
			t.Fatalf("action=%q expiry=%s scope=%s: status=%d", action, expiry, scope, w.Code)
		}
	}
	now := time.Now().Unix()
	for _, expiry := range []string{"-1", timeInt(now - 1), timeInt(now), "9223372036854775807"} {
		check("projects:write", expiry, `["*"]`)
	}
	for _, action := range []string{"tokens:manage", "settings:manage", "audit:read"} {
		check(action, "0", `["*"]`)
	}
	project := f.project(t, "scoped")
	check("projects:write", "0", `["*","`+project.ID+`"]`)
}
