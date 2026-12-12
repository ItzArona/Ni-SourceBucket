package server

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

func TestMCPProjectCompatibilityDefaultsPersist(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	_, key := f.token(t, "*", []string{security.ActionProjectsWrite, security.ActionProjectsRead}, 20)
	call := func(name string, arguments map[string]any) domain.Project {
		t.Helper()
		response := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpCall(t, name, arguments), key, nil, nil)
		var body struct {
			Result struct {
				IsError    bool `json:"isError"`
				Structured struct {
					OK   bool           `json:"ok"`
					Data domain.Project `json:"data"`
				} `json:"structuredContent"`
			} `json:"result"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK || body.Result.IsError || !body.Result.Structured.OK {
			t.Fatalf("%s: %d %s err=%v", name, response.Code, response.Body.String(), err)
		}
		return body.Result.Structured.Data
	}
	assertPersisted := func(project domain.Project, versions, loaders []string) {
		t.Helper()
		response := f.do(http.MethodGet, "/api/v1/projects/"+project.ID, "", "", true)
		var body struct {
			Data domain.Project `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || response.Code != http.StatusOK {
			t.Fatalf("read shared project: %d %s err=%v", response.Code, response.Body.String(), err)
		}
		for _, actual := range []domain.Project{project, body.Data} {
			if !reflect.DeepEqual(actual.MCVersions, versions) || !reflect.DeepEqual(actual.Loaders, loaders) {
				t.Fatalf("project defaults not persisted: versions=%#v loaders=%#v want=%#v/%#v", actual.MCVersions, actual.Loaders, versions, loaders)
			}
		}
	}
	project := call("create_project", map[string]any{
		"name": "MCP defaults", "type": "mod", "mc_versions": []string{"1.21.1"}, "loaders": []string{"fabric"},
	})
	assertPersisted(project, []string{"1.21.1"}, []string{"fabric"})
	project = call("update_project", map[string]any{
		"project_id": project.ID, "mc_versions": []string{"1.21.4"}, "loaders": []string{"neoforge"},
	})
	assertPersisted(project, []string{"1.21.4"}, []string{"neoforge"})
	project = call("update_project", map[string]any{"project_id": project.ID, "summary": "Keep compatibility defaults"})
	assertPersisted(project, []string{"1.21.4"}, []string{"neoforge"})
	project = call("update_project", map[string]any{"project_id": project.ID, "mc_versions": []string{}, "loaders": []string{}})
	assertPersisted(project, []string{}, []string{})

	_, readOnly := f.token(t, project.ID, []string{security.ActionProjectsRead}, 5)
	denied := mcpHTTP(f.server, http.MethodPost, "/mcp", mcpCall(t, "update_project", map[string]any{
		"project_id": project.ID, "mc_versions": []string{"1.21.1"}, "loaders": []string{"fabric"},
	}), readOnly, nil, nil)
	if !strings.Contains(denied.Body.String(), `"isError":true`) || !strings.Contains(denied.Body.String(), `"code":"forbidden"`) {
		t.Fatalf("defaults update bypassed projects:write: %d %s", denied.Code, denied.Body.String())
	}
}
