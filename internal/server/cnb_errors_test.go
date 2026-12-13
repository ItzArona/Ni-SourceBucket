package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/storage"
)

type failedProviderStorage struct {
	*replicaTestBlobs
	err error
}

func (b *failedProviderStorage) Put(context.Context, string, string, string, string, string, string) (domain.StoredObject, error) {
	return domain.StoredObject{}, b.err
}

func TestCNBPublishReportsOnlySafeStage(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "cnb-stage")
	blobs := &failedProviderStorage{replicaTestBlobs: &replicaTestBlobs{available: []string{"cnb_release"}}}
	f.server.blobs = blobs
	for _, tc := range []struct {
		err  error
		want string
	}{
		{fmt.Errorf("%w: private upstream URL", storage.ErrCNBRelease), "CNB release creation failed"},
		{fmt.Errorf("%w: private upstream response", storage.ErrCNBConfirm), "CNB asset confirmation failed"},
		{errors.New("private provider detail"), "storage upload failed"},
	} {
		blobs.err = tc.err
		req := releaseUploadRequest(t, f, p.ID, "artifact.jar", map[string]string{"backend": "cnb_release", "version_number": "1.0"})
		w := runReleaseRequest(f.server, req)
		var response map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusBadGateway || len(response) != 1 || response["error"] != tc.want {
			t.Fatalf("unsafe or incorrect upload error: %d %s", w.Code, w.Body.String())
		}
	}
}

type syncFailureCase struct {
	err  error
	want string
}

func TestCNBSyncReportsOnlySafeStageAndKeepsSource(t *testing.T) {
	checkSyncFailures(t, "cnb_release", []syncFailureCase{
		{fmt.Errorf("%w: private repository", storage.ErrCNBRepository), "CNB repository validation failed"},
		{fmt.Errorf("%w: private URL", storage.ErrCNBUploadURL), "CNB upload URL request failed"},
		{fmt.Errorf("%w: private response", storage.ErrCNBUpload), "CNB asset upload failed"},
		{fmt.Errorf("%w: private token", storage.ErrCNBConfirm), "CNB asset confirmation failed"},
		{fmt.Errorf("%w: private filename", storage.ErrCNBReadback), "CNB asset verification failed"},
		{errors.New("private provider detail"), "storage synchronization failed"},
	})
}

func TestGitHubSyncReportsOnlySafeStageAndKeepsSource(t *testing.T) {
	checkSyncFailures(t, "github_release", []syncFailureCase{
		{fmt.Errorf("%w: private repository", storage.ErrGitHubRepository), "GitHub repository validation failed"},
		{fmt.Errorf("%w: private branch", storage.ErrGitHubBranch), "GitHub branch validation failed"},
		{fmt.Errorf("%w: private tag", storage.ErrGitHubRelease), "GitHub release creation failed"},
		{errors.Join(storage.ErrGitHubUpload, errors.New("private cleanup detail")), "GitHub asset upload failed"},
		{fmt.Errorf("%w: private URL", storage.ErrGitHubAsset), "GitHub asset verification failed"},
		{errors.New("GitHub asset upload failed: private response"), "storage synchronization failed"},
	})
}

func checkSyncFailures(t *testing.T, backend string, cases []syncFailureCase) {
	t.Helper()
	f := newRealFixture(t)
	p := f.project(t, "sync-stage")
	blobs := &replicaTestBlobs{available: []string{"local", backend}}
	f.server.blobs = blobs
	req := releaseUploadRequest(t, f, p.ID, "artifact.jar", map[string]string{"backend": "local", "version_number": "1.0"})
	v := replicaVersionResponse(t, runReleaseRequest(f.server, req), http.StatusCreated)
	path := "/api/v1/projects/" + p.ID + "/versions/" + v.ID
	for _, tc := range cases {
		f.server.blobs = &failedProviderStorage{replicaTestBlobs: blobs, err: tc.err}
		w := f.do(http.MethodPost, path+"/sync", fmt.Sprintf(`{"backend":%q}`, backend), "", true)
		var response map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusBadGateway || len(response) != 1 || response["error"] != tc.want {
			t.Fatalf("unsafe or incorrect sync error: %d %s", w.Code, w.Body.String())
		}
	}
	got := replicaVersionResponse(t, f.do(http.MethodGet, path, "", "", true), http.StatusOK)
	if len(blobs.deletes) != 0 || len(got.StorageBackends) != 1 || got.StorageBackends[0] != "local" || got.SHA512 != v.SHA512 {
		t.Fatal("failed sync changed the local source or recorded a missing replica")
	}
}
