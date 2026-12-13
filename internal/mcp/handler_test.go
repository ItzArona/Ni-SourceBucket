package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type stubBackend struct {
	calls   []Operation
	failure *ToolError
}

func (b *stubBackend) Execute(_ context.Context, operation Operation) (any, *ToolError) {
	b.calls = append(b.calls, operation)
	if b.failure != nil {
		return nil, b.failure
	}
	return map[string]any{"operation": operation.Kind}, nil
}

func protocolRequest(handler http.Handler, method, body string, headers map[string]string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "/mcp", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-06-18")
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func callBody(t *testing.T, tool string, arguments any) string {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": arguments}})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestProtocolInitializeNotificationListAndCall(t *testing.T) {
	backend := &stubBackend{}
	handler := NewHandler(backend, 1<<20)
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test-client","version":"1.0"}}}`
	response := protocolRequest(handler, http.MethodPost, initialize, nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"protocolVersion":"2025-06-18"`) || !strings.Contains(response.Body.String(), `"tools":{}`) {
		t.Fatalf("initialize: %d %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Mcp-Session-Id") != "" {
		t.Fatal("stateless server leaked a session identifier")
	}
	if response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("not a JSON MCP response: %s", response.Header().Get("Content-Type"))
	}
	notification := protocolRequest(handler, http.MethodPost, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	if notification.Code != http.StatusAccepted || notification.Body.Len() != 0 {
		t.Fatalf("notification: %d %s", notification.Code, notification.Body.String())
	}
	listed := protocolRequest(handler, http.MethodPost, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`, nil)
	type schema struct {
		Type                 string                    `json:"type"`
		Properties           map[string]map[string]any `json:"properties"`
		Required             []string                  `json:"required"`
		AdditionalProperties any                       `json:"additionalProperties"`
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name   string `json:"name"`
				Input  schema `json:"inputSchema"`
				Output schema `json:"outputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(listed.Body.Bytes(), &list); err != nil || len(list.Result.Tools) != 9 {
		t.Fatalf("tools/list: %d %s (%v)", listed.Code, listed.Body.String(), err)
	}
	for i, tool := range list.Result.Tools {
		if !strings.HasPrefix(tool.Name, "sourcebucket_") || tool.Input.Type != "object" || tool.Input.AdditionalProperties != false || tool.Output.Type != "object" || tool.Output.Properties["data"] == nil {
			t.Fatalf("unbounded or unstructured tool: %+v", tool)
		}
		required := tool.Input.Required
		optionalOnly := tool.Name == "sourcebucket_list_projects" || tool.Name == "sourcebucket_workshop_capabilities"
		if required == nil || (len(required) == 0) != optionalOnly {
			t.Errorf("tools[%d] (%s): unexpected inputSchema.required: %#v", i, tool.Name, required)
		}
		for _, field := range required {
			if tool.Input.Properties[field] == nil {
				t.Errorf("%s: required field %q has no schema", tool.Name, field)
			}
		}
	}
	called := protocolRequest(handler, http.MethodPost, callBody(t, "sourcebucket_get_project", map[string]any{"project_id": "project-one"}), nil)
	if called.Code != http.StatusOK || !strings.Contains(called.Body.String(), `"structuredContent":{"data":{"operation":"get_project"},"ok":true}`) || len(backend.calls) != 1 {
		t.Fatalf("tools/call: %d %s calls=%d", called.Code, called.Body.String(), len(backend.calls))
	}
}

func TestProtocolInvalidToolsAndArguments(t *testing.T) {
	backend := &stubBackend{}
	handler := NewHandler(backend, 1024)
	for _, body := range []string{
		callBody(t, "not_a_tool", map[string]any{}),
		callBody(t, "sourcebucket_get_project", map[string]any{}),
		callBody(t, "sourcebucket_get_project", map[string]any{"project_id": "p1", "url": "http://127.0.0.1/secret"}),
		callBody(t, "sourcebucket_get_project", map[string]any{"project_id": "../escape"}),
		callBody(t, "sourcebucket_create_project", map[string]any{"name": "x", "type": "mod", "id": "forged"}),
		callBody(t, "sourcebucket_list_projects", map[string]any{"limit": 101}),
		callBody(t, "sourcebucket_inspect_package", map[string]any{"filename": "x.jar", "file_base64": "eA==", "path": "C:/secret"}),
	} {
		response := protocolRequest(handler, http.MethodPost, body, nil)
		if !strings.Contains(response.Body.String(), `"error"`) || !strings.Contains(response.Body.String(), `-32602`) {
			t.Fatalf("invalid tool/args accepted: %d %s", response.Code, response.Body.String())
		}
	}
	if len(backend.calls) != 0 {
		t.Fatalf("invalid calls reached backend: %+v", backend.calls)
	}
}

func TestProtocolVersionMethodContentAndBodyLimits(t *testing.T) {
	handler := NewHandler(&stubBackend{}, 3)
	for _, method := range []string{http.MethodGet, http.MethodDelete, http.MethodOptions, http.MethodPut} {
		response := protocolRequest(handler, method, "", nil)
		if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != http.MethodPost {
			t.Fatalf("%s: %d %s", method, response.Code, response.Body.String())
		}
	}
	for _, tc := range []struct {
		headers map[string]string
		status  int
	}{
		{map[string]string{"MCP-Protocol-Version": "2099-01-01"}, http.StatusBadRequest},
		{map[string]string{"Content-Type": "text/plain"}, http.StatusUnsupportedMediaType},
		{map[string]string{"Content-Encoding": "gzip"}, http.StatusUnsupportedMediaType},
		{map[string]string{"Accept": "application/json"}, http.StatusBadRequest},
	} {
		response := protocolRequest(handler, http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, tc.headers)
		if response.Code != tc.status {
			t.Fatalf("headers %+v: %d %s", tc.headers, response.Code, response.Body.String())
		}
	}
	tooLarge := protocolRequest(handler, http.MethodPost, strings.Repeat(" ", int(JSONLimit(3)+1)), nil)
	if tooLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: %d %s", tooLarge.Code, tooLarge.Body.String())
	}
	// A forged stateless session is not an authentication mechanism and does
	// not create a retained session. The outer application authenticates it.
	ping := protocolRequest(handler, http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{"Mcp-Session-Id": "forged"})
	if ping.Code != http.StatusOK || ping.Header().Get("Mcp-Session-Id") != "" {
		t.Fatalf("stateless ping: %d %s", ping.Code, ping.Body.String())
	}
}

func TestFileTransportRejectsPathsMalformedBase64AndOversize(t *testing.T) {
	for _, tc := range []struct {
		filename, data string
		limit          int64
	}{
		{"../secret.jar", "eA==", 10}, {"C:\\secret.jar", "eA==", 10},
		{"file.txt", "eA==", 10}, {"file.jar", "data:application/zip;base64,eA==", 100},
		{"file.jar", "eA==\n", 10}, {"file.jar", "eB==", 10},
		{"file.jar", "???", 10}, {"file.jar", "", 10},
		{"file.jar", base64.StdEncoding.EncodeToString([]byte("four")), 3},
	} {
		if _, err := decodeFile(tc.filename, tc.data, tc.limit); err == nil {
			t.Fatalf("unsafe file accepted: %+v", tc)
		}
	}
	if file, err := decodeFile("test.jar", "eA==", 1); err != nil || string(file) != "x" {
		t.Fatalf("valid bounded base64: %q %+v", file, err)
	}
	if FileLimit(1) != 1 || FileLimit(1<<30) != MaxFileBytes || FileLimit(0) != MaxFileBytes {
		t.Fatal("file limit did not respect deployment limit")
	}
}

func TestPublishDelegatesMetadataAndReturnsStructuredConflict(t *testing.T) {
	backend := &stubBackend{failure: &ToolError{Code: "release_conflict", Message: "release already exists", Suggestion: "Increment version_number and rename the artifact; never overwrite."}}
	handler := NewHandler(backend, 1024)
	body := callBody(t, "sourcebucket_publish_release", map[string]any{
		"project_id": "p1", "version_number": "build-2026.12", "mc_versions": []string{"1.21.1"}, "loaders": []string{"fabric"}, "filename": "release.jar", "file_base64": "eA==",
	})
	response := protocolRequest(handler, http.MethodPost, body, nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"isError":true`) || !strings.Contains(response.Body.String(), `"code":"release_conflict"`) || len(backend.calls) != 1 {
		t.Fatalf("duplicate not structured as tool error: %d %s", response.Code, response.Body.String())
	}
	operation := backend.calls[0]
	if operation.Kind != PublishRelease || operation.ProjectID != "p1" || operation.Fields["version_number"] != "build-2026.12" || string(operation.File) != "x" {
		t.Fatalf("metadata was not delegated: %+v", operation)
	}
}
