package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	protocol "ni-sourcebucket/internal/mcp"
)

func TestMCPPreservesSpecificSharedReleaseConflict(t *testing.T) {
	for _, code := range []string{"VERSION_EXISTS", "FILENAME_EXISTS"} {
		encoded, _ := json.Marshal(map[string]any{"error": "conflict from shared service", "code": code, "internal_path": "must-not-leak", "secret": "must-not-leak"})
		result := mcpBusinessError(http.StatusConflict, encoded, protocol.PublishRelease)
		if result.Code != "release_conflict" || result.DetailCode != code || result.Retryable || result.Suggestion == "" {
			t.Fatalf("specific conflict lost: %+v", result)
		}
		visible, _ := json.Marshal(result)
		if strings.Contains(string(visible), "must-not-leak") || strings.Contains(string(visible), "internal_path") {
			t.Fatalf("backend internal fields leaked: %s", visible)
		}
		if code == "FILENAME_EXISTS" && !strings.Contains(result.Message, "filename already exists") {
			t.Fatalf("filename conflict not actionable: %+v", result)
		}
		if code == "VERSION_EXISTS" && !strings.Contains(result.Message, "version_number already exists") {
			t.Fatalf("version conflict not actionable: %+v", result)
		}
	}
}

func TestMCPRedactsUnexpectedBackendDetails(t *testing.T) {
	for _, tc := range []struct {
		status int
		kind   string
		body   string
		want   string
	}{
		{http.StatusInternalServerError, protocol.PublishRelease, `{"error":"secret=private; C:/storage/token","code":"INTERNAL"}`, "unavailable"},
		{http.StatusForbidden, protocol.GetRelease, `{"error":"forbidden","code":"FILENAME_EXISTS"}`, "forbidden"},
		{http.StatusConflict, protocol.CreateProject, `{"error":"resource conflict","code":"VERSION_EXISTS"}`, "conflict"},
	} {
		result := mcpBusinessError(tc.status, []byte(tc.body), tc.kind)
		if result.Code != tc.want || result.DetailCode != "" || strings.Contains(result.Message, "secret=") {
			t.Fatalf("unexpected backend error passthrough: %+v", result)
		}
	}
}
