package server

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
	"ni-sourcebucket/internal/storage"
)

type replicaTestBlobs struct {
	available                   []string
	data                        []byte
	puts, opens, deletes, signs []string
	failPut, failOpen           map[string]bool
	beforePut                   func()
}

func (b *replicaTestBlobs) AvailableBackends() []string { return b.available }
func (b *replicaTestBlobs) BackendAvailable(backend string) bool {
	for _, item := range b.available {
		if item == backend {
			return true
		}
	}
	return false
}
func (b *replicaTestBlobs) Put(ctx context.Context, backend, key, name, source, project, version string) (domain.StoredObject, error) {
	if b.beforePut != nil {
		b.beforePut()
	}
	if ctx.Err() != nil {
		return domain.StoredObject{}, ctx.Err()
	}
	b.puts = append(b.puts, backend)
	if b.failPut[backend] {
		return domain.StoredObject{}, errors.New("private provider error must not leak")
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return domain.StoredObject{}, err
	}
	b.data = data
	return domain.StoredObject{Backend: backend, Key: key, Size: int64(len(data)), Repo: "private/provider/repo"}, nil
}
func (b *replicaTestBlobs) Open(_ context.Context, o domain.StoredObject) (io.ReadCloser, int64, error) {
	b.opens = append(b.opens, o.Backend)
	if b.failOpen[o.Backend] {
		return nil, 0, errors.New("private authenticated download failed")
	}
	return io.NopCloser(bytes.NewReader(b.data)), int64(len(b.data)), nil
}
func (b *replicaTestBlobs) SignedURL(_ context.Context, o domain.StoredObject) (string, error) {
	b.signs = append(b.signs, o.Backend)
	if b.failOpen[o.Backend] {
		return "", errors.New("private signed provider failure")
	}
	return replicaSignedURL(o.Backend), nil
}
func replicaSignedURL(backend string) string {
	if backend == "github_release" {
		return "https://release-assets.githubusercontent.com/file?signature=private"
	}
	return "https://bucket-123.cos.ap-guangzhou.myqcloud.com/file?signature=private"
}
func (b *replicaTestBlobs) Delete(_ context.Context, o domain.StoredObject) error {
	for _, copy := range o.Objects() {
		b.deletes = append(b.deletes, copy.Backend)
	}
	return nil
}

func replicaVersionResponse(t *testing.T, w *httptest.ResponseRecorder, code int) domain.Version {
	t.Helper()
	if w.Code != code {
		t.Fatal(w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "private/provider") || strings.Contains(w.Body.String(), "replicas") {
		t.Fatal("private storage metadata leaked")
	}
	var response struct {
		Data domain.Version `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response.Data
}

func TestRealUploadAutoSyncAndPriorityFallback(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "replicas")
	blobs := &replicaTestBlobs{available: []string{"local", "github_release", "cnb_release"}, failOpen: map[string]bool{}, failPut: map[string]bool{"github_release": true}}
	f.server.blobs = blobs
	runtime := f.cfg.Runtime()
	runtime.DefaultStorage, runtime.AutoSync, runtime.DownloadPriority = "cnb_release", "all", "cnb"
	f.cfg.ApplyRuntime(runtime)
	w := runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "mod.jar", map[string]string{"version_number": "1.0"}))
	v := replicaVersionResponse(t, w, 201)
	if !reflect.DeepEqual(blobs.puts, []string{"cnb_release", "local", "github_release"}) || !reflect.DeepEqual(v.StorageBackends, []string{"cnb_release", "local"}) || !reflect.DeepEqual(v.SyncFailures, []string{"github_release"}) {
		t.Fatal("auto sync duplicated primary or lost partial success", blobs.puts, v.StorageBackends, v.SyncFailures)
	}
	blobs.failPut = nil
	syncPath := "/api/v1/projects/" + p.ID + "/versions/" + v.ID + "/sync"
	v = replicaVersionResponse(t, f.do("POST", syncPath, `{"backend":"github_release"}`, "", true), 200)
	if len(v.StorageBackends) != 3 {
		t.Fatal("manual sync lost existing copies")
	}
	puts := len(blobs.puts)
	replicaVersionResponse(t, f.do("POST", syncPath, `{"backend":"github_release"}`, "", true), 200)
	if len(blobs.puts) != puts {
		t.Fatal("manual sync repeated existing copy")
	}
	for _, tc := range []struct {
		priority string
		failed   []string
		want     string
	}{
		{"cnb", nil, "cnb_release"}, {"github", nil, "github_release"}, {"local", nil, "local"},
		{"cnb", []string{"cnb_release"}, "github_release"}, {"github", []string{"github_release", "cnb_release"}, "local"},
	} {
		runtime.DownloadPriority = tc.priority
		f.cfg.ApplyRuntime(runtime)
		blobs.failOpen = map[string]bool{}
		for _, backend := range tc.failed {
			blobs.failOpen[backend] = true
		}
		blobs.opens, blobs.signs = nil, nil
		w = f.do("GET", "/api/v1/projects/"+p.ID+"/versions/"+v.ID+"/download", "", "", true)
		if w.Header().Get("X-Storage-Backend") != tc.want {
			t.Fatal("incorrect priority", tc.priority, w.Code, w.Header())
		}
		if tc.want == "local" {
			if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), blobs.data) || w.Header().Get("Location") != "" {
				t.Fatal("local copy not served", w.Code, w.Header())
			}
		} else if w.Code != 307 || w.Header().Get("Location") != replicaSignedURL(tc.want) || w.Body.Len() != 0 {
			t.Fatal("cloud download not redirected", w.Code, w.Header())
		}
		for _, backend := range blobs.opens {
			if backend != "local" {
				t.Fatal("cloud object proxied", blobs.opens)
			}
		}
	}
}

func TestRealSynchronizationAuthorizationIntegrityAndCompensation(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "sync-guards")
	blobs := &replicaTestBlobs{available: []string{"local", "cnb_release"}, data: []byte("file")}
	f.server.blobs = blobs
	w := runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "mod.jar", map[string]string{"version_number": "1.0"}))
	v := replicaVersionResponse(t, w, 201)
	path := "/api/v1/projects/" + p.ID + "/versions/" + v.ID + "/sync"
	for _, scopes := range [][]string{{security.ActionDownload}, {security.ActionVersionsWrite}, {security.ActionVersionsRead}} {
		_, key := f.token(t, p.ID, scopes, 100)
		before := len(blobs.puts)
		w = f.do("POST", path, `{"backend":"cnb_release"}`, key, false)
		if w.Code != 403 || len(blobs.puts) != before {
			t.Fatal("sync bypassed download/write authorization", w.Code)
		}
	}
	if w := f.do("POST", path, `{"backend":"github_release"}`, "", true); w.Code != 400 {
		t.Fatal("unavailable target accepted", w.Code)
	}
	original := bytes.Clone(blobs.data)
	blobs.data[0] ^= 1
	if w := f.do("POST", path, `{"backend":"cnb_release"}`, "", true); w.Code != 502 {
		t.Fatal("corrupt source synchronized", w.Code)
	}
	blobs.data = original
	blobs.beforePut = func() {
		blobs.beforePut = nil
		if err := f.security.DeleteVersion(context.Background(), f.admin, p.ID, v.ID); err != nil {
			t.Fatal(err)
		}
	}
	w = f.do("POST", path, `{"backend":"cnb_release"}`, "", true)
	if w.Code != 404 || !reflect.DeepEqual(blobs.deletes, []string{"cnb_release"}) {
		t.Fatal("deleted row resurrected or orphan replica not cleaned", w.Code, blobs.deletes)
	}
}

func TestRealUploadDisconnectedDefaultFallsBackButExplicitSelectionFails(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "disconnected")
	blobs := &replicaTestBlobs{available: []string{"local"}}
	f.server.blobs = blobs
	runtime := f.cfg.Runtime()
	runtime.DefaultStorage = "cnb_release"
	f.cfg.ApplyRuntime(runtime)
	w := runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "mod.jar", map[string]string{"version_number": "1.0"}))
	v := replicaVersionResponse(t, w, 201)
	if v.Backend != "local" {
		t.Fatal("unavailable default was not adapted")
	}
	w = runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "mod-2.jar", map[string]string{"version_number": "2.0", "backend": "cnb_release"}))
	if w.Code != 400 || len(blobs.puts) != 1 {
		t.Fatal("explicit disconnected target reached provider", w.Code)
	}
}

func (s *realSettingsStore) CNB(ctx context.Context) (domain.CNBConfig, error) {
	actor, err := actorFromContext(ctx)
	if err != nil {
		return domain.CNBConfig{}, err
	}
	if err := s.service.Authorize(ctx, actor, security.ActionSettingsManage, "", "192.0.2.1"); err != nil {
		return domain.CNBConfig{}, securityError(err)
	}
	value, err := s.service.CNBCredentials(ctx)
	return value, securityError(err)
}
func (s *realSettingsStore) SaveCNB(ctx context.Context, value domain.CNBConfig) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	actor, err := actorFromContext(ctx)
	if err != nil {
		return err
	}
	return securityError(s.service.SetCNB(ctx, actor, value))
}

func TestRealCNBSettingsRedactionAvailabilityAndFailureRecovery(t *testing.T) {
	f := newRealFixture(t)
	manager := storage.New(f.cfg.StorageDir, f.cfg.MasterKey)
	f.server.blobs = manager
	settings := &realSettingsStore{service: f.security}
	WithManagement(settings, manager, nil)(f.server)
	for _, body := range []string{
		`{"auth_mode":"pat","token":"cnb-secret-only-on-server","repo":"org/group/private","branch":"main"}`,
		`{"repo":"org/group/other","branch":"main","token":""}`,
	} {
		w := f.do("PUT", "/api/v1/settings/cnb", body, "", true)
		if w.Code != 200 || strings.Contains(w.Body.String(), "cnb-secret") || !strings.Contains(w.Body.String(), `"token_configured":true`) {
			t.Fatal("unsafe CNB response", w.Code, w.Body.String())
		}
		persisted, err := f.security.CNBCredentials(context.Background())
		if err != nil || persisted != manager.CNB() {
			t.Fatal("CNB persistence/runtime split", err)
		}
	}
	w := f.do("GET", "/api/v1/settings/storage", "", "", true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "cnb_release") || strings.Contains(w.Body.String(), "org/group") || strings.Contains(w.Body.String(), "cnb-secret") {
		t.Fatal("unsafe availability", w.Code, w.Body.String())
	}
	p := f.project(t, "storage-options")
	_, key := f.token(t, p.ID, []string{security.ActionVersionsWrite}, 100)
	w = f.do("GET", "/api/v1/settings/storage", "", key, false)
	if w.Code != 200 || strings.Contains(w.Body.String(), "org/group") || strings.Contains(w.Body.String(), "cnb-secret") {
		t.Fatal("publisher cannot read safe storage options", w.Code, w.Body.String())
	}
	if w := f.do("GET", "/api/v1/settings/cnb", "", key, false); w.Code != 403 {
		t.Fatal("publisher accessed credentials", w.Code)
	}
	if w := f.do("GET", "/api/v1/settings/storage", "", "", false); w.Code != 401 {
		t.Fatal("anonymous storage options lookup", w.Code)
	}
	old := manager.CNB()
	settings.saveErr = errors.New("private error must not leak")
	w = f.do("PUT", "/api/v1/settings/cnb", `{"auth_mode":"none"}`, "", true)
	if w.Code != 500 || manager.CNB() != old || strings.Contains(w.Body.String(), "private error") {
		t.Fatal("failed save did not restore credentials", w.Code)
	}
	settings.saveErr = nil
	w = f.do("PUT", "/api/v1/settings/cnb", `{"auth_mode":"none"}`, "", true)
	if w.Code != 200 || manager.CNB().Token != "" {
		t.Fatal("disconnect retained credentials", w.Code)
	}
	w = f.do("GET", "/api/v1/settings/storage", "", "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "cnb_release") {
		t.Fatal("disconnected source still selectable")
	}
}

func TestVersionCopiesDoNotExposePrivateStorageMetadata(t *testing.T) {
	sum := sha512.Sum512([]byte("file"))
	v := domain.Version{Backend: "local", SHA512: hex.EncodeToString(sum[:]), StorageBackends: []string{"local", "cnb_release"}, Storage: domain.StoredObject{Backend: "local", Replicas: []domain.StoredObject{{Backend: "cnb_release", Repo: "private/provider/repo", Tag: "private-release-tag"}}}}
	encoded, err := json.Marshal(v)
	if err != nil || bytes.Contains(encoded, []byte("private")) || bytes.Contains(encoded, []byte("replicas")) || !bytes.Contains(encoded, []byte("storage_backends")) {
		t.Fatal("private storage leaked into version DTO", err)
	}
}
