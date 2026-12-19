package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/security"
)

func TestMCPReleaseDuplicatesBeforeStorageAndProjectScoped(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	project := f.project(t, "mcp-atomic")
	other := f.project(t, "mcp-other")
	_, key := f.token(t, project.ID, []string{security.ActionVersionsWrite}, 50)
	_, otherKey := f.token(t, other.ID, []string{security.ActionVersionsWrite}, 50)
	blobs := &trackingBlobs{}
	f.server.blobs = blobs
	first := runReleaseRequest(f.server, releaseUploadRequest(t, f, project.ID, "caf\u00e9.JAR", map[string]string{"version_number": " V1.0 ", "mc_versions": `["1.21"]`}))
	if first.Code != http.StatusCreated {
		t.Fatal(first.Code, first.Body.String())
	}
	publish := func(projectID, secret, version, filename string) *httptest.ResponseRecorder {
		return publishViaMCPTicket(t, f.server, projectID, secret, version, filename)
	}
	for _, tc := range []struct{ version, filename, code string }{
		{"v1.0", "different.jar", "VERSION_EXISTS"},
		{"V2.0", "CAFE\u0301.jar", "FILENAME_EXISTS"},
		{" V1.0 ", "caf\u00e9.JAR", "VERSION_EXISTS"},
	} {
		w := publish(project.ID, key, tc.version, tc.filename)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
			t.Fatal("MCP disagrees with REST conflict contract", w.Code, w.Body.String())
		}
		if blobs.put != 1 || blobs.delete != 0 {
			t.Fatal("MCP conflict reached storage or deleted an existing release", blobs)
		}
	}
	for _, tc := range []struct{ project, key, version, filename string }{
		{project.ID, key, "V2.0", "new.jar"},
		{other.ID, otherKey, "v1.0", "caf\u00e9.jar"},
	} {
		w := publish(tc.project, tc.key, tc.version, tc.filename)
		if w.Code != http.StatusCreated {
			t.Fatal("same game compatibility or distinct project incorrectly conflicts", w.Code, w.Body.String())
		}
	}
	if blobs.put != 3 || blobs.delete != 0 {
		t.Fatal("unexpected provider side effects", blobs)
	}
}

func TestRESTAndMCPShareReservationAcrossStoresBeforePut(t *testing.T) {
	f := newRealFixture(t)
	enableMCP(f)
	project := f.project(t, "rest-mcp-race")
	_, key := f.token(t, project.ID, []string{security.ActionVersionsWrite}, 50)
	db, err := database.Open(filepath.Join(f.cfg.DataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	service, err := security.New(db, f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	adapter := NewSecurityAdapter(service, db, f.cfg)
	blobs := &blockingReleaseBlobs{entered: make(chan struct{}, 1), proceed: make(chan struct{})}
	defer close(blobs.proceed)
	f.server.blobs = blobs
	second := New(f.cfg, adapter, WithRepository(adapter), WithStorage(blobs), WithCapabilities(adapter))
	request := releaseUploadRequest(t, f, project.ID, "reserved.jar", map[string]string{"version_number": "1.0"})
	finished := make(chan *httptest.ResponseRecorder, 1)
	go func() { finished <- runReleaseRequest(f.server, request) }()
	select {
	case <-blobs.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("REST publisher never reached storage")
	}
	loser := publishViaMCPTicket(t, second, project.ID, key, "2.0", "RESERVED.JAR")
	if loser.Code != http.StatusConflict || !strings.Contains(loser.Body.String(), `"code":"FILENAME_EXISTS"`) || blobs.puts.Load() != 1 {
		t.Fatal("MCP bypassed REST's durable reservation", loser.Code, loser.Body.String(), blobs.puts.Load())
	}
	blobs.proceed <- struct{}{}
	select {
	case winner := <-finished:
		if winner.Code != http.StatusCreated || blobs.puts.Load() != 1 {
			t.Fatal("REST winner failed or duplicate reached provider", winner.Code, winner.Body.String(), blobs.puts.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("REST winner did not finalize")
	}
}
