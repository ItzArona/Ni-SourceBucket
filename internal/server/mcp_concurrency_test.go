package server

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"ni-sourcebucket/internal/security"
)

func TestMCPConcurrentRequestsDoNotSharePrincipals(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	first := f.project(t, "mcp-first-principal")
	second := f.project(t, "mcp-second-principal")
	_, firstKey := f.token(t, first.ID, []string{security.ActionProjectsRead}, 100)
	_, secondKey := f.token(t, second.ID, []string{security.ActionProjectsRead}, 100)
	body := mcpCall(t, "list_projects", map[string]any{})
	failures := make(chan error, 20)
	var group sync.WaitGroup
	for i := 0; i < 20; i++ {
		key, ownID, otherID := firstKey, first.ID, second.ID
		if i%2 == 1 {
			key, ownID, otherID = secondKey, second.ID, first.ID
		}
		group.Add(1)
		go func() {
			defer group.Done()
			response := mcpHTTP(f.server, http.MethodPost, "/mcp", body, key, map[string]string{"Mcp-Session-Id": "same-untrusted-id"}, nil)
			if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), ownID) || strings.Contains(response.Body.String(), otherID) {
				failures <- fmt.Errorf("request principal isolation failed: %d %s", response.Code, response.Body.String())
			}
		}()
	}
	group.Wait()
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
}
