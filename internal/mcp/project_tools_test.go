package mcp

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestProjectToolsForwardCompatibilityDefaults(t *testing.T) {
	for _, kind := range []string{CreateProject, UpdateProject} {
		t.Run(kind, func(t *testing.T) {
			backend := &stubBackend{}
			handler := NewHandler(backend, 1024)
			arguments := map[string]any{"mc_versions": []string{">=1.21 <1.22"}, "loaders": []string{"fabric", "quilt"}}
			if kind == CreateProject {
				arguments["name"], arguments["type"] = "Compatibility defaults", "mod"
			} else {
				arguments["project_id"] = "project-one"
			}
			response := protocolRequest(handler, http.MethodPost, callBody(t, "sourcebucket_"+kind, arguments), nil)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"ok":true`) || len(backend.calls) != 1 {
				t.Fatalf("compatibility defaults rejected: %d %s calls=%d", response.Code, response.Body.String(), len(backend.calls))
			}
			operation := backend.calls[0]
			if operation.Kind != kind || !reflect.DeepEqual(operation.Fields["mc_versions"], []any{">=1.21 <1.22"}) || !reflect.DeepEqual(operation.Fields["loaders"], []any{"fabric", "quilt"}) {
				t.Fatalf("compatibility defaults lost: %+v", operation)
			}
			if kind == UpdateProject && operation.ProjectID != "project-one" {
				t.Fatalf("project binding lost: %+v", operation)
			}
		})
	}
}

func TestProjectUpdatePreservesOmittedAndEmptyDefaults(t *testing.T) {
	for _, clear := range []bool{false, true} {
		backend := &stubBackend{}
		handler := NewHandler(backend, 1024)
		arguments := map[string]any{"project_id": "project-one", "summary": "Edited summary"}
		if clear {
			arguments["mc_versions"], arguments["loaders"] = []string{}, []string{}
		}
		response := protocolRequest(handler, http.MethodPost, callBody(t, "sourcebucket_update_project", arguments), nil)
		if !strings.Contains(response.Body.String(), `"ok":true`) || len(backend.calls) != 1 {
			t.Fatalf("clear=%t: %d %s", clear, response.Code, response.Body.String())
		}
		for _, field := range []string{"mc_versions", "loaders"} {
			value, exists := backend.calls[0].Fields[field]
			if exists != clear || clear && !reflect.DeepEqual(value, []any{}) {
				t.Fatalf("clear=%t field=%s exists=%t value=%#v", clear, field, exists, value)
			}
		}
	}
}

func TestProjectCompatibilitySchemasAreBoundedAndStrict(t *testing.T) {
	backend := &stubBackend{}
	handler := NewHandler(backend, 1024)
	response := protocolRequest(handler, http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`, nil)
	var list struct {
		Result struct {
			Tools []struct {
				Name   string `json:"name"`
				Schema struct {
					Properties           map[string]json.RawMessage `json:"properties"`
					AdditionalProperties bool                       `json:"additionalProperties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tool := range list.Result.Tools {
		if tool.Name != "sourcebucket_create_project" && tool.Name != "sourcebucket_update_project" {
			continue
		}
		found++
		if tool.Schema.AdditionalProperties {
			t.Fatalf("%s allows unknown properties", tool.Name)
		}
		for field, bounds := range map[string][2]int{"mc_versions": {128, 200}, "loaders": {16, 100}} {
			var schema struct {
				Type        string `json:"type"`
				MaxItems    int    `json:"maxItems"`
				UniqueItems bool   `json:"uniqueItems"`
				Items       struct {
					Type      string `json:"type"`
					MaxLength int    `json:"maxLength"`
				} `json:"items"`
			}
			if err := json.Unmarshal(tool.Schema.Properties[field], &schema); err != nil || schema.Type != "array" || schema.MaxItems != bounds[0] || !schema.UniqueItems || schema.Items.Type != "string" || schema.Items.MaxLength != bounds[1] {
				t.Fatalf("%s %s schema=%+v err=%v", tool.Name, field, schema, err)
			}
		}
	}
	if found != 2 {
		t.Fatalf("found %d project tools", found)
	}
	for _, kind := range []string{CreateProject, UpdateProject} {
		for _, invalid := range []map[string]any{
			{"mc_versions": "1.21.1"},
			{"loaders": []any{1}},
			{"mc_versions": []string{"1.21.1", "1.21.1"}},
			{"loaders": []string{strings.Repeat("x", 101)}},
			{"mc_versions": []string{"1.21.1"}, "loaders": []string{"fabric"}, "path": "C:/secret"},
		} {
			if kind == CreateProject {
				invalid["name"], invalid["type"] = "Invalid", "mod"
			} else {
				invalid["project_id"] = "project-one"
			}
			response := protocolRequest(handler, http.MethodPost, callBody(t, "sourcebucket_"+kind, invalid), nil)
			if !strings.Contains(response.Body.String(), `-32602`) {
				t.Fatalf("invalid %s arguments accepted: %s", kind, response.Body.String())
			}
		}
	}
	if len(backend.calls) != 0 {
		t.Fatalf("invalid defaults reached backend: %+v", backend.calls)
	}
}
