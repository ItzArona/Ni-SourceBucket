package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
)

func TestAppOldSnapshotCannotRepopulateClearedCache(t *testing.T) {
	c, _ := appTestConfig(t)
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("stale App config reached API")
	})
	if err := m.SetGitHub(c); err != nil {
		t.Fatal(err)
	}
	old := m.githubSettings()
	if err := m.SetGitHub(domain.GitHubConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.installationToken(context.Background(), old, false); err == nil || !strings.Contains(err.Error(), "configuration changed") {
		t.Fatalf("old credential snapshot accepted: %v", err)
	}
	if len(m.tokens) != 0 {
		t.Fatal("old snapshot repopulated cleared App cache")
	}
}

func TestAppInFlightExchangeCannotRepopulateClearedCache(t *testing.T) {
	c, _ := appTestConfig(t)
	entered, release := make(chan struct{}), make(chan struct{})
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/installation":
			writeJSON(t, w, http.StatusOK, installationJSON("write"))
		case "/app/installations/456/access_tokens":
			close(entered)
			<-release
			writeJSON(t, w, http.StatusCreated, appTokenJSON("write", time.Now().Add(time.Hour)))
		default:
			t.Error("stale exchange token used for repository API")
			w.WriteHeader(http.StatusForbidden)
		}
	})
	if err := m.SetGitHub(c); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := m.ValidateGitHub(context.Background(), c)
		result <- err
	}()
	<-entered
	setErr := m.SetGitHub(domain.GitHubConfig{})
	close(release)
	exchangeErr := <-result
	if setErr != nil || exchangeErr == nil || !strings.Contains(exchangeErr.Error(), "configuration changed") {
		t.Fatalf("set=%v exchange=%v", setErr, exchangeErr)
	}
	if len(m.tokens) != 0 {
		t.Fatal("in-flight exchange repopulated cleared App cache")
	}
}

func TestReleaseCanceledUploadStillCompensates(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cleaned := false
	m := New(t.TempDir(), testMasterKey())
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/owner/repo":
			writeJSON(t, w, http.StatusOK, repoJSON(true, true, "owner/repo"))
		case "GET /repos/owner/repo/commits/main":
			writeJSON(t, w, http.StatusOK, map[string]string{"sha": testSHA})
		case "POST /repos/owner/repo/releases":
			writeJSON(t, w, http.StatusCreated, map[string]int{"id": 101})
		case "POST /repos/owner/repo/releases/101/assets":
			cancel()
			return nil, context.Canceled
		case "DELETE /repos/owner/repo/releases/101":
			if r.Context().Err() != nil {
				t.Error("cleanup inherited canceled upload context")
			}
			if _, hasDeadline := r.Context().Deadline(); !hasDeadline {
				t.Error("cleanup has no timeout")
			}
			cleaned = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected cleanup request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
		return w.Result(), nil
	})}
	if err := m.SetGitHub(patConfig()); err != nil {
		t.Fatal(err)
	}
	_, err := m.Put(ctx, "github_release", testKey, "mod.jar", testSource(t, []byte("x")), "p", "v")
	if !errors.Is(err, context.Canceled) || !cleaned {
		t.Fatalf("canceled upload cleanup: %v, cleaned=%v", err, cleaned)
	}
}

func TestReleaseRedirectChainRechecksEveryHop(t *testing.T) {
	requests := 0
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch r.URL.Host {
		case "api.github.com":
			requirePAT(t, r)
			w.Header().Set("Location", "https://objects.githubusercontent.com/asset?signature=one")
		case "objects.githubusercontent.com":
			if r.Header.Get("Authorization") != "" {
				t.Error("cross-host redirect retained Authorization")
			}
			w.Header().Set("Location", "https://attacker.invalid/steal?signature=private")
		default:
			t.Error("untrusted second redirect followed")
		}
		w.WriteHeader(http.StatusFound)
	})
	m.SetGitHub(patConfig())
	o := domain.StoredObject{Backend: "github_release", Key: testKey, Repo: "owner/repo", AssetID: 202, ReleaseID: 101, Size: 1}
	if _, _, err := m.Open(context.Background(), o); err == nil || requests != 2 || strings.Contains(err.Error(), "attacker.invalid") || strings.Contains(err.Error(), "signature=private") {
		t.Fatalf("redirect chain validation: %v, requests=%d", err, requests)
	}
}

func TestCreatePrivateRepoWithAppOrganization(t *testing.T) {
	c, key := appTestConfig(t)
	c.Repo = "owner/new-repo"
	created := false
	exchanges := 0
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /app/installations/456":
			requireAppJWT(t, r, key)
			installation := installationJSON("write")
			installation["repository_selection"] = "all"
			installation["permissions"] = map[string]string{"contents": "write", "administration": "write"}
			writeJSON(t, w, http.StatusOK, installation)
		case "GET /repos/owner/new-repo/installation":
			requireAppJWT(t, r, key)
			writeJSON(t, w, http.StatusOK, installationJSON("write"))
		case "POST /app/installations/456/access_tokens":
			requireAppJWT(t, r, key)
			var payload struct {
				Repositories []string          `json:"repositories"`
				Permissions  map[string]string `json:"permissions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			exchanges++
			if exchanges == 1 {
				if len(payload.Repositories) != 0 || payload.Permissions["administration"] != "write" || payload.Permissions["contents"] != "write" {
					t.Fatal("App repo creation token missing admin/contents write")
				}
				writeJSON(t, w, http.StatusCreated, map[string]any{"token": "create-token", "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "permissions": map[string]string{"contents": "write", "administration": "write"}})
			} else {
				if len(payload.Repositories) != 1 || payload.Repositories[0] != "new-repo" || len(payload.Permissions) != 1 || payload.Permissions["contents"] != "write" {
					t.Fatal("normal App token retained repo-creation privileges")
				}
				response := appTokenJSON("write", time.Now().Add(time.Hour))
				response["repositories"] = []map[string]any{{"id": 321, "full_name": "owner/new-repo"}}
				writeJSON(t, w, http.StatusCreated, response)
			}
		case "POST /orgs/owner/repos":
			if r.Header.Get("Authorization") != "Bearer create-token" {
				t.Fatal("App create endpoint used wrong token")
			}
			var request struct {
				Name     string `json:"name"`
				Private  bool   `json:"private"`
				AutoInit bool   `json:"auto_init"`
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Name != "new-repo" || !request.Private || !request.AutoInit {
				t.Fatal("App repo was not explicitly private and auto_init")
			}
			created = true
			writeJSON(t, w, http.StatusCreated, repoJSON(true, false, "owner/new-repo"))
		case "GET /repos/owner/new-repo":
			if r.Header.Get("Authorization") != "Bearer ghs_PRIVATE_INSTALLATION_TOKEN" {
				t.Fatal("created repository not validated with scoped token")
			}
			writeJSON(t, w, http.StatusOK, repoJSON(true, false, "owner/new-repo"))
		default:
			t.Errorf("unexpected App repo creation request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	info, err := m.CreatePrivateRepo(context.Background(), c, "new-repo")
	if err != nil || !created || exchanges != 2 || info.FullName != "owner/new-repo" || !info.Private || !info.CanPush {
		t.Fatalf("App create: %#v, %v", info, err)
	}
}

func TestCreatePrivateRepoRejectsSelectedAppInstallation(t *testing.T) {
	c, key := appTestConfig(t)
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		requireAppJWT(t, r, key)
		if r.Method != http.MethodGet || r.URL.Path != "/app/installations/456" {
			t.Error("selected installation unexpectedly granted creation token or mutated repo")
		}
		installation := installationJSON("write")
		installation["repository_selection"] = "selected"
		installation["permissions"] = map[string]string{"contents": "write", "administration": "write"}
		writeJSON(t, w, http.StatusOK, installation)
	})
	if _, err := m.CreatePrivateRepo(context.Background(), c, "new-repo"); err == nil || !strings.Contains(err.Error(), "all-repository") {
		t.Fatalf("selected App installation creation: %v", err)
	}
}

func TestResponseStreamCancellationAndErrorRedaction(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "3")
		w.Write([]byte("mod"))
	})
	m.SetGitHub(patConfig())
	o := domain.StoredObject{Backend: "github_release", Key: testKey, Repo: "owner/repo", AssetID: 202, ReleaseID: 101, Size: 3}
	body, _, err := m.Open(ctx, o)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cancel()
	if _, err = io.ReadAll(body); !errors.Is(err, context.Canceled) {
		t.Fatalf("stream cancellation: %v", err)
	}
	body.Close()
	streamCtx, streamCancel := context.WithCancel(context.Background())
	defer streamCancel()
	unsafe := &safeResponseBody{ReadCloser: failingResponseBody{}, ctx: streamCtx, cancel: streamCancel, operation: "download release asset"}
	if _, err := unsafe.Read(make([]byte, 1)); err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "signature") {
		t.Fatalf("unsafe stream error: %v", err)
	}
}

type failingResponseBody struct{}

func (failingResponseBody) Read([]byte) (int, error) {
	return 0, fmt.Errorf("%s https://private.invalid/?signature=private", testToken)
}
func (failingResponseBody) Close() error { return nil }

func TestContentSizeBoundaryAccepted(t *testing.T) {
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/owner/repo" {
			writeJSON(t, w, http.StatusOK, repoJSON(true, true, "owner/repo"))
			return
		}
		if r.Method != http.MethodPut {
			t.Fatal("unexpected Contents boundary method")
		}
		var payload struct {
			Content string `json:"content"`
		}
		if json.NewDecoder(r.Body).Decode(&payload) != nil || int64(len(payload.Content)) != ((contentsLimit+2)/3)*4 {
			t.Fatal("Contents 10 MiB boundary was not base64 encoded")
		}
		writeJSON(t, w, http.StatusCreated, map[string]any{"content": map[string]string{"sha": testSHA, "path": "nsb/p/" + testKey + "/mod.jar"}})
	})
	m.SetGitHub(patConfig())
	if _, err := m.Put(context.Background(), "github_contents", testKey, "mod.jar", testSource(t, bytes.Repeat([]byte{1}, int(contentsLimit))), "p", "v"); err != nil {
		t.Fatalf("exact Contents boundary rejected: %v", err)
	}
}

func TestContentsDownloadUsesSavedImmutableSHA(t *testing.T) {
	original, replaced := []byte("original"), []byte("replaced")
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		requirePAT(t, r)
		if r.URL.Path == "/repos/owner/repo/git/blobs/"+testSHA {
			w.Header().Set("Content-Length", fmt.Sprint(len(original)))
			w.Write(original)
			return
		}
		if strings.Contains(r.URL.Path, "/contents/") {
			t.Error("immutable Contents object read via mutable branch/path")
			w.Header().Set("Content-Length", fmt.Sprint(len(replaced)))
			w.Write(replaced)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	m.SetGitHub(patConfig())
	o := domain.StoredObject{Backend: "github_contents", Key: testKey, Repo: "owner/repo", Branch: "main", Path: "nsb/p/" + testKey + "/mod.jar", SHA: testSHA, Size: int64(len(original))}
	if !bytes.Equal(readObject(t, m, o), original) {
		t.Fatal("repository file edit changed a stored version")
	}
}

type cancelOnSecondErrContext struct {
	context.Context
	calls int
}

func (c *cancelOnSecondErrContext) Err() error {
	c.calls++
	if c.calls >= 2 {
		return context.Canceled
	}
	return nil
}

func TestLocalDeleteRechecksCancellationBeforeRemove(t *testing.T) {
	m := New(t.TempDir(), testMasterKey())
	o, err := m.Put(context.Background(), "local", testKey, "mod.jar", testSource(t, []byte("keep")), "p", "v")
	if err != nil {
		t.Fatal(err)
	}
	ctx := &cancelOnSecondErrContext{Context: context.Background()}
	if err := m.deleteLocal(ctx, o); !errors.Is(err, context.Canceled) {
		t.Fatalf("local deletion ignored cancellation: %v", err)
	}
	if string(readObject(t, m, o)) != "keep" {
		t.Fatal("local object removed after context cancellation")
	}
}
