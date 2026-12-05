package storage

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
)

const testToken = "ghp_DO_NOT_LEAK_PRIVATE_TOKEN"
const testSHA = "0123456789abcdef0123456789abcdef01234567"
const testGistID = "0123456789abcdef0123456789abcdef"

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fakeManager(t *testing.T, handler http.HandlerFunc) *Manager {
	t.Helper()
	m := New(filepath.Join(t.TempDir(), "objects"), testMasterKey())
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		recorder := httptest.NewRecorder()
		handler(recorder, r)
		response := recorder.Result()
		response.Request = r
		return response, nil
	})}
	return m
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Error(err)
	}
}

func repoJSON(private, push bool, name string) map[string]any {
	return map[string]any{"id": 123, "full_name": name, "private": private, "default_branch": "main", "permissions": map[string]bool{"push": push}}
}

func patConfig() domain.GitHubConfig {
	return domain.GitHubConfig{AuthMode: "pat", Token: testToken, Repo: "owner/repo", Branch: "main"}
}

func requirePAT(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Header.Get("Authorization") != "Bearer "+testToken {
		t.Errorf("missing PAT Authorization on %s", r.URL.Path)
	}
	if strings.Contains(r.URL.String(), testToken) {
		t.Error("PAT in request URL")
	}
}

func TestSetGitHubSyntaxAndConfigCopy(t *testing.T) {
	m := New(t.TempDir(), testMasterKey())
	c := patConfig()
	c.PrivateKey = "unused-private-key-not-to-redact"
	if err := m.SetGitHub(c); err != nil {
		t.Fatal(err)
	}
	copy := m.GitHub()
	if copy != c {
		t.Fatal("storage changed or redacted GitHub config")
	}
	copy.Token, copy.Repo = "changed", "other/repo"
	if m.GitHub() != c {
		t.Fatal("GitHub did not return a value copy")
	}
	m.tokens["stale"] = cachedAppToken{token: "stale"}
	for _, invalid := range []domain.GitHubConfig{
		{AuthMode: "unknown", Token: testToken},
		{AuthMode: "pat", Token: "bad\r\n"},
		{AuthMode: "pat", Token: testToken, Repo: "https://github.com/owner/repo"},
		{AuthMode: "pat", Token: testToken, Repo: "owner/../repo"},
		{AuthMode: "pat", Token: testToken, Branch: "../main"},
		{AuthMode: "app", AppID: "no", InstallationID: "1", PrivateKey: "SECRET-INVALID-PEM"},
		{AuthMode: "app", AppID: "1", InstallationID: "2", PrivateKey: "SECRET-INVALID-PEM"},
	} {
		err := m.SetGitHub(invalid)
		if err == nil {
			t.Errorf("accepted invalid config: %s", invalid.AuthMode)
		}
		if err != nil && (strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "SECRET-INVALID-PEM")) {
			t.Fatal("credentials in configuration error")
		}
		if m.GitHub() != c {
			t.Fatal("invalid config changed current config")
		}
	}
	if err := m.SetGitHub(domain.GitHubConfig{}); err != nil {
		t.Fatal(err)
	}
	if m.GitHub().AuthMode != "none" || len(m.tokens) != 0 {
		t.Fatal("empty auth mode did not disconnect and clear token cache")
	}
	if err := m.SetGitHub(domain.GitHubConfig{AuthMode: "pat", Token: testToken}); err != nil {
		t.Fatal("PAT-only Gist config should not require a repository")
	}
}

func TestValidatePATRequiresPrivateAndPush(t *testing.T) {
	for _, tc := range []struct {
		name          string
		private, push bool
		wantErr       bool
	}{
		{"private writable", true, true, false},
		{"public writable", false, true, true},
		{"private read only", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				requirePAT(t, r)
				if r.Method != http.MethodGet || r.URL.Host != "api.github.com" || r.URL.Scheme != "https" || r.URL.Path != "/repos/owner/repo" {
					t.Errorf("unexpected validation request: %s %s", r.Method, r.URL)
				}
				writeJSON(t, w, http.StatusOK, repoJSON(tc.private, tc.push, "owner/repo"))
			})
			info, err := m.ValidateGitHub(context.Background(), patConfig())
			if (err != nil) != tc.wantErr {
				t.Fatalf("validation error: %v", err)
			}
			if err == nil && (!info.Private || !info.CanPush || info.AuthMode != "pat" || info.FullName != "owner/repo") {
				t.Fatalf("repository info: %#v", info)
			}
			if requests != 1 || m.GitHub().AuthMode != "none" {
				t.Fatal("validation mutated config or repository")
			}
		})
	}
}

func TestRemotePutChecksRepositoryBeforeWriting(t *testing.T) {
	for _, backend := range []string{"github_release", "github_contents"} {
		for _, private := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/private=%v", backend, private), func(t *testing.T) {
				requests := 0
				m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
					requests++
					if r.Method != http.MethodGet || r.URL.Path != "/repos/owner/repo" {
						t.Fatal("remote Put attempted a write before private/write validation")
					}
					writeJSON(t, w, http.StatusOK, repoJSON(private, !private, "owner/repo"))
				})
				if err := m.SetGitHub(patConfig()); err != nil {
					t.Fatal(err)
				}
				if _, err := m.Put(context.Background(), backend, testKey, "mod.jar", testSource(t, []byte("bytes")), "project-1", "1"); err == nil {
					t.Fatal("remote Put accepted public or read-only repository")
				}
				if requests != 1 {
					t.Fatalf("requests: %d", requests)
				}
			})
		}
	}
}

func TestAPIErrorsDoNotExposeCredentialsOrBody(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusInternalServerError} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				fmt.Fprint(w, testToken+" SECRET-RSA-PEM upstream-private-body")
			})
			_, err := m.ValidateGitHub(context.Background(), patConfig())
			if err == nil || !strings.Contains(err.Error(), fmt.Sprint(status)) || !strings.Contains(err.Error(), "validate repository") {
				t.Fatalf("status/operation not retained: %v", err)
			}
			for _, secret := range []string{testToken, "SECRET-RSA-PEM", "upstream-private-body"} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("secret in API error: %v", err)
				}
			}
		})
	}
	m := New(t.TempDir(), testMasterKey())
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New(testToken + " SECRET-RSA-PEM https://private.invalid/?signature=private")
	})}
	if _, err := m.ValidateGitHub(context.Background(), patConfig()); err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "private.invalid") || strings.Contains(err.Error(), "SECRET-RSA") {
		t.Fatalf("unsafe network error: %v", err)
	}
}

func TestReleaseUploadDownloadAndObjectOnlyDelete(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		t.Run(fmt.Sprintf("redirect=%v", redirect), func(t *testing.T) {
			data := []byte("binary Minecraft release\x00\xff")
			uploaded, downloaded, deleted, assets := false, false, false, 0
			m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Host == "release-assets.githubusercontent.com" {
					assets++
					if r.Header.Get("Authorization") != "" || r.URL.Scheme != "https" || r.URL.Query().Get("signature") != "private-signature" {
						t.Fatal("asset redirect leaked Authorization or lost signature")
					}
					w.Header().Set("Content-Length", fmt.Sprint(len(data)))
					w.Write(data)
					return
				}
				requirePAT(t, r)
				switch r.Method + " " + r.URL.Path {
				case "GET /repos/owner/repo":
					writeJSON(t, w, http.StatusOK, repoJSON(true, true, "owner/repo"))
				case "GET /repos/owner/repo/commits/main":
					writeJSON(t, w, http.StatusOK, map[string]string{"sha": testSHA})
				case "POST /repos/owner/repo/releases":
					var request struct {
						Tag    string `json:"tag_name"`
						Target string `json:"target_commitish"`
						Name   string `json:"name"`
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Fatal(err)
					}
					if request.Tag != "nsb-project-1-"+testKey || request.Target != "main" || request.Name != "1.2.3" {
						t.Fatalf("release payload: %#v", request)
					}
					writeJSON(t, w, http.StatusCreated, map[string]any{"id": 101, "upload_url": "https://attacker.invalid/upload"})
				case "POST /repos/owner/repo/releases/101/assets":
					if r.URL.Host != "uploads.github.com" || r.Header.Get("Content-Type") != "application/octet-stream" || r.ContentLength != int64(len(data)) || r.URL.Query().Get("name") != "mod file.jar" {
						t.Fatalf("binary upload request invalid: %s %#v", r.URL, r.Header)
					}
					body, err := io.ReadAll(r.Body)
					if err != nil || !bytes.Equal(body, data) {
						t.Fatal("release binary stream changed")
					}
					uploaded = true
					writeJSON(t, w, http.StatusCreated, map[string]any{"id": 202, "size": len(data), "state": "uploaded", "browser_download_url": "https://attacker.invalid/raw"})
				case "GET /repos/owner/repo/releases/assets/202":
					if r.URL.Host != "api.github.com" || r.Header.Get("Accept") != "application/octet-stream" {
						t.Fatal("release download did not use authenticated octet-stream API")
					}
					downloaded = true
					if redirect {
						w.Header().Set("Location", "https://release-assets.githubusercontent.com/file?signature=private-signature")
						w.WriteHeader(http.StatusFound)
					} else {
						w.Header().Set("Content-Length", fmt.Sprint(len(data)))
						w.Write(data)
					}
				case "DELETE /repos/owner/repo/releases/assets/202":
					deleted = true
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected API request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			m.client.CheckRedirect = func(*http.Request, []*http.Request) error {
				t.Error("caller redirect policy bypassed storage redirect validation")
				return nil
			}
			if err := m.SetGitHub(patConfig()); err != nil {
				t.Fatal(err)
			}
			o, err := m.Put(context.Background(), "github_release", testKey, "mod file.jar", testSource(t, data), "project-1", "1.2.3")
			if err != nil {
				t.Fatal(err)
			}
			if o.AssetID != 202 || o.ReleaseID != 101 || o.Repo != "owner/repo" || o.Size != int64(len(data)) {
				t.Fatalf("release object: %#v", o)
			}
			config := m.GitHub()
			config.Repo = "other/newrepo"
			if err := m.SetGitHub(config); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(readObject(t, m, o), data) {
				t.Fatal("release roundtrip changed bytes")
			}
			if err = m.Delete(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			if !uploaded || !downloaded || !deleted || (redirect && assets != 1) || (!redirect && assets != 0) {
				t.Fatal("release operations incomplete")
			}
			serialized, _ := json.Marshal(o)
			if bytes.Contains(serialized, []byte("https://")) || bytes.Contains(serialized, []byte("signature")) || bytes.Contains(serialized, []byte(testToken)) {
				t.Fatal("upstream URL or token in stored object")
			}
		})
	}
}

func TestReleaseFailureCompensatesOnlyCreatedRelease(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		empty, existing, cleanupFails bool
	}{
		{name: "upload fails"},
		{name: "cleanup fails", cleanupFails: true},
		{name: "existing tag", existing: true},
		{name: "empty repository", empty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			created, cleaned := 0, 0
			m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /repos/owner/repo":
					writeJSON(t, w, http.StatusOK, repoJSON(true, true, "owner/repo"))
				case "GET /repos/owner/repo/commits/main":
					if tc.empty {
						w.WriteHeader(http.StatusConflict)
						fmt.Fprint(w, testToken+" private-empty-body")
					} else {
						writeJSON(t, w, http.StatusOK, map[string]string{"sha": testSHA})
					}
				case "POST /repos/owner/repo/releases":
					if tc.existing {
						w.WriteHeader(http.StatusUnprocessableEntity)
					} else {
						created++
						writeJSON(t, w, http.StatusCreated, map[string]int{"id": 101})
					}
				case "POST /repos/owner/repo/releases/101/assets":
					w.WriteHeader(http.StatusBadGateway)
					fmt.Fprint(w, testToken+" upstream upload body")
				case "DELETE /repos/owner/repo/releases/101":
					cleaned++
					if tc.cleanupFails {
						w.WriteHeader(http.StatusForbidden)
					} else {
						w.WriteHeader(http.StatusNoContent)
					}
				default:
					t.Errorf("unsafe release compensation request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusNotFound)
				}
			})
			if err := m.SetGitHub(patConfig()); err != nil {
				t.Fatal(err)
			}
			_, err := m.Put(context.Background(), "github_release", testKey, "mod.jar", testSource(t, []byte("x")), "project-1", "1")
			if err == nil || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "upstream upload body") {
				t.Fatalf("release failure: %v", err)
			}
			if tc.empty && !strings.Contains(err.Error(), "initialize") {
				t.Fatal("empty repository error lacks initialization guidance")
			}
			if tc.empty || tc.existing {
				if cleaned != 0 || created != 0 {
					t.Fatal("deleted an unowned/pre-existing release")
				}
			} else if created != 1 || cleaned != 1 {
				t.Fatal("own release was not compensated")
			}
			if tc.cleanupFails && !strings.Contains(err.Error(), "HTTP 403") {
				t.Fatal("compensation error swallowed")
			}
		})
	}
}

func TestReleaseRejectsUntrustedRedirects(t *testing.T) {
	for _, location := range []string{
		"http://objects.githubusercontent.com/file",
		"https://attacker.invalid/file",
		"https://objects.githubusercontent.com.attacker.invalid/file",
		"https://user:password@objects.githubusercontent.com/file",
		"https://objects.githubusercontent.com:8443/file",
		"https://127.0.0.1/file",
		"file:///etc/passwd",
		"//objects.githubusercontent.com/file",
	} {
		t.Run(location, func(t *testing.T) {
			requests := 0
			m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.URL.Host != "api.github.com" {
					t.Fatal("untrusted redirect fetched")
				}
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
			})
			m.SetGitHub(patConfig())
			o := domain.StoredObject{Backend: "github_release", Key: testKey, Repo: "owner/repo", AssetID: 202, ReleaseID: 101, Size: 1}
			body, _, err := m.Open(context.Background(), o)
			if body != nil {
				body.Close()
			}
			if err == nil || requests != 1 || strings.Contains(err.Error(), location) {
				t.Fatalf("untrusted redirect result: %v", err)
			}
		})
	}
}

func TestContentsAuthenticatedRoundTrip(t *testing.T) {
	data := []byte("contents bytes\x00\xff")
	objectPath := "nsb/project-1/" + testKey + "/mod file.jar"
	var writes, deletes, reads atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requirePAT(t, r)
		if r.URL.Path == "/repos/owner/repo" && r.Method == http.MethodGet {
			writeJSON(t, w, http.StatusOK, repoJSON(true, true, "owner/repo"))
			return
		}
		if r.URL.Path == "/repos/owner/repo/git/blobs/"+testSHA && r.Method == http.MethodGet {
			if r.Header.Get("Accept") != "application/vnd.github.raw+json" || r.URL.RawQuery != "" {
				t.Error("Contents GET did not use authenticated immutable raw blob API")
			}
			reads.Add(1)
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data)
			return
		}
		if r.URL.Path != "/repos/owner/repo/contents/"+objectPath {
			t.Errorf("unexpected Contents path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodPut:
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Error(err)
				return
			}
			encoded, _ := payload["content"].(string)
			decoded, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil || !bytes.Equal(decoded, data) || payload["branch"] != "main" || payload["sha"] != nil {
				t.Error("Contents PUT payload incorrect or allowed overwrite")
			}
			writes.Add(1)
			writeJSON(t, w, http.StatusCreated, map[string]any{"content": map[string]string{"sha": testSHA, "path": objectPath}, "download_url": "https://attacker.invalid/raw"})
		case http.MethodDelete:
			var payload struct {
				SHA    string `json:"sha"`
				Branch string `json:"branch"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.SHA != testSHA || payload.Branch != "main" {
				t.Error("Contents DELETE missing object SHA or branch")
			}
			deletes.Add(1)
			writeJSON(t, w, http.StatusOK, map[string]any{})
		default:
			t.Errorf("unexpected Contents method %s", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()
	m := New(t.TempDir(), testMasterKey())
	m.client, m.baseURL = server.Client(), server.URL
	m.SetGitHub(patConfig())
	o, err := m.Put(context.Background(), "github_contents", testKey, "mod file.jar", testSource(t, data), "project-1", "1")
	if err != nil {
		t.Fatal(err)
	}
	if o.Path != objectPath || o.SHA != testSHA || o.Size != int64(len(data)) {
		t.Fatalf("Contents object: %#v", o)
	}
	if !bytes.Equal(readObject(t, m, o), data) {
		t.Fatal("Contents roundtrip bytes changed")
	}
	if err = m.Delete(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if writes.Load() != 1 || reads.Load() != 1 || deletes.Load() != 1 {
		t.Fatal("Contents operations incomplete")
	}
}

func TestContentsSizeAndObjectBoundary(t *testing.T) {
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) { t.Error("invalid Contents object reached GitHub") })
	m.SetGitHub(patConfig())
	path := testSource(t, nil)
	if err := os.Truncate(path, contentsLimit+1); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Put(context.Background(), "github_contents", testKey, "mod.jar", path, "project-1", "1"); err == nil || !strings.Contains(err.Error(), "10 MiB") {
		t.Fatalf("Contents size limit: %v", err)
	}
	o := domain.StoredObject{Backend: "github_contents", Key: testKey, Repo: "owner/repo", Branch: "main", Path: "nsb/project-1/" + testKey + "/mod.jar", SHA: testSHA, Size: 1}
	for _, badPath := range []string{"../other", "nsb/project-1/" + otherTestKey + "/mod.jar", "nsb/../" + testKey + "/mod.jar", "nsb/project-1/" + testKey + "/../mod.jar"} {
		bad := o
		bad.Path = badPath
		if _, _, err := m.Open(context.Background(), bad); err == nil {
			t.Error("invalid Contents path opened")
		}
		if err := m.Delete(context.Background(), bad); err == nil {
			t.Error("invalid Contents path deleted")
		}
	}
}

func TestEncryptedGistAPIRoundTripAndTruncation(t *testing.T) {
	data := []byte("do not put plaintext in a Secret Gist\x00\xff")
	var encoded string
	var truncated bool
	var created, fetched, deleted int
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		requirePAT(t, r)
		if r.URL.Host != "api.github.com" {
			t.Fatal("Gist raw_url fetched")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /gists":
			var payload struct {
				Public bool                `json:"public"`
				Files  map[string]gistFile `json:"files"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatal(err)
			}
			if payload.Public || len(payload.Files) != 1 {
				t.Fatal("Gist not explicitly public:false")
			}
			encoded = payload.Files[gistFilename(testKey)].Content
			if encoded == "" || strings.Contains(encoded, string(data)) {
				t.Fatal("Gist plaintext was not encrypted")
			}
			created++
			writeJSON(t, w, http.StatusCreated, map[string]any{"id": testGistID, "public": false})
		case "GET /gists/" + testGistID:
			fetched++
			writeJSON(t, w, http.StatusOK, map[string]any{"id": testGistID, "public": false, "files": map[string]any{gistFilename(testKey): map[string]any{"content": encoded, "size": len(encoded), "truncated": truncated, "raw_url": "https://attacker.invalid/secret-raw-url"}}})
		case "DELETE /gists/" + testGistID:
			deleted++
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected Gist request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	if err := m.SetGitHub(domain.GitHubConfig{AuthMode: "pat", Token: testToken}); err != nil {
		t.Fatal(err)
	}
	o, err := m.Put(context.Background(), "github_gist", testKey, "private.jar", testSource(t, data), "project-1", "1")
	if err != nil {
		t.Fatal(err)
	}
	if !o.Encrypted || o.GistID != testGistID || o.Size != int64(len(data)) || o.Path != gistFilename(testKey) {
		t.Fatalf("Gist object: %#v", o)
	}
	if !bytes.Equal(readObject(t, m, o), data) {
		t.Fatal("Gist roundtrip changed bytes")
	}
	truncated = true
	if _, _, err := m.Open(context.Background(), o); err == nil || !strings.Contains(err.Error(), "truncated") || strings.Contains(err.Error(), "secret-raw-url") {
		t.Fatalf("Gist truncation handling: %v", err)
	}
	if err := m.Delete(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if created != 1 || fetched != 2 || deleted != 1 {
		t.Fatal("Gist operations incomplete")
	}
	serialized, _ := json.Marshal(o)
	if bytes.Contains(serialized, []byte("https://")) || bytes.Contains(serialized, []byte("private.jar")) {
		t.Fatal("Gist raw URL or original name leaked")
	}
}

func TestGistMaximumSizeAndAppRejection(t *testing.T) {
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) { t.Error("unsupported Gist request reached API") })
	m.SetGitHub(domain.GitHubConfig{AuthMode: "pat", Token: testToken})
	source := testSource(t, nil)
	os.Truncate(source, gistLimit+1)
	if _, err := m.Put(context.Background(), "github_gist", testKey, "mod.jar", source, "p", "v"); err == nil || !strings.Contains(err.Error(), "512 KiB") {
		t.Fatalf("Gist size limit: %v", err)
	}
	max := bytes.Repeat([]byte{0x37}, int(gistLimit))
	encoded, err := m.encryptGist(testKey, max)
	if err != nil || len(encoded) >= 1024*1024 {
		t.Fatal("maximum encrypted Gist exceeds API content truncation limit")
	}
	plain, err := m.decryptGist(testKey, encoded)
	if err != nil || !bytes.Equal(plain, max) {
		t.Fatal("maximum Gist encryption roundtrip failed")
	}
	c, _ := appTestConfig(t)
	if err := m.SetGitHub(c); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Put(context.Background(), "github_gist", testKey, "mod.jar", testSource(t, []byte("x")), "p", "v"); err == nil || !strings.Contains(err.Error(), "cannot write Gists") {
		t.Fatalf("GitHub App Gist error: %v", err)
	}
}

func appTestConfig(t *testing.T) (domain.GitHubConfig, *rsa.PrivateKey) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return domain.GitHubConfig{AuthMode: "app", AppID: "123", InstallationID: "456", PrivateKey: string(encoded), Repo: "owner/repo", Branch: "main"}, key
}

func requireAppJWT(t *testing.T, r *http.Request, key *rsa.PrivateKey) {
	t.Helper()
	jwt := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 || strings.Contains(r.URL.String(), jwt) {
		t.Fatal("invalid App JWT Authorization or JWT in URL")
	}
	header, _ := base64.RawURLEncoding.DecodeString(parts[0])
	var headerJSON map[string]string
	if json.Unmarshal(header, &headerJSON) != nil || headerJSON["alg"] != "RS256" {
		t.Fatal("App JWT is not RS256")
	}
	claimsData, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
		Expiry int64  `json:"exp"`
	}
	if json.Unmarshal(claimsData, &claims) != nil || claims.Issuer != "123" || claims.Issued < time.Now().Add(-65*time.Second).Unix() || claims.Issued > time.Now().Add(-55*time.Second).Unix() || claims.Expiry < time.Now().Add(8*time.Minute+55*time.Second).Unix() || claims.Expiry > time.Now().Add(9*time.Minute+5*time.Second).Unix() {
		t.Fatal("App JWT issuer or clock-skew/lifetime incorrect")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err != nil || rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature) != nil {
		t.Fatal("App JWT RSA signature invalid")
	}
}

func installationJSON(contents string) map[string]any {
	return map[string]any{"id": 456, "account": map[string]string{"login": "owner", "type": "Organization"}, "permissions": map[string]string{"contents": contents}}
}

func appTokenJSON(contents string, expires time.Time) map[string]any {
	return map[string]any{"token": "ghs_PRIVATE_INSTALLATION_TOKEN", "expires_at": expires.UTC().Format(time.RFC3339), "permissions": map[string]string{"contents": contents}, "repositories": []map[string]any{{"id": 123, "full_name": "owner/repo"}}}
}

func TestAppJWTScopedTokenCacheRefreshAndReset(t *testing.T) {
	c, key := appTestConfig(t)
	exchanges, installations, repositoryChecks := 0, 0, 0
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/owner/repo/installation":
			requireAppJWT(t, r, key)
			installations++
			writeJSON(t, w, http.StatusOK, installationJSON("write"))
		case "POST /app/installations/456/access_tokens":
			requireAppJWT(t, r, key)
			var payload struct {
				Repositories []string          `json:"repositories"`
				Permissions  map[string]string `json:"permissions"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Repositories) != 1 || payload.Repositories[0] != "repo" || len(payload.Permissions) != 1 || payload.Permissions["contents"] != "write" {
				t.Fatal("installation token not scoped to selected repository and Contents write")
			}
			exchanges++
			writeJSON(t, w, http.StatusCreated, appTokenJSON("write", time.Now().Add(time.Hour)))
		case "GET /repos/owner/repo":
			if r.Header.Get("Authorization") != "Bearer ghs_PRIVATE_INSTALLATION_TOKEN" {
				t.Fatal("repository GET not using installation token")
			}
			repositoryChecks++
			writeJSON(t, w, http.StatusOK, repoJSON(true, false, "owner/repo"))
		default:
			t.Errorf("unexpected App request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	if err := m.SetGitHub(c); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		info, err := m.ValidateGitHub(context.Background(), c)
		if err != nil || !info.CanPush || info.AuthMode != "app" {
			t.Fatalf("App validation: %#v, %v", info, err)
		}
	}
	if exchanges != 1 || installations != 1 || repositoryChecks != 2 {
		t.Fatal("App token was not cached")
	}
	m.tokenMu.Lock()
	for cacheKey, token := range m.tokens {
		token.expiresAt = time.Now().Add(30 * time.Second)
		m.tokens[cacheKey] = token
	}
	m.tokenMu.Unlock()
	if _, err := m.ValidateGitHub(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if exchanges != 2 {
		t.Fatal("App token did not refresh one minute before expiry")
	}
	if err := m.SetGitHub(c); err != nil || len(m.tokens) != 0 {
		t.Fatal("SetGitHub did not clear App token cache")
	}
	if _, err := m.ValidateGitHub(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if exchanges != 3 || m.GitHub() != c {
		t.Fatal("App cache reset or config copy incorrect")
	}
}

func TestAppRejectsWrongInstallationOrContentsPermission(t *testing.T) {
	c, key := appTestConfig(t)
	for _, name := range []string{"installation read only", "wrong installation", "wrong owner", "token read only", "token near expiry", "wrong token repository"} {
		t.Run(name, func(t *testing.T) {
			m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
				requireAppJWT(t, r, key)
				switch r.URL.Path {
				case "/repos/owner/repo/installation":
					installation := installationJSON("write")
					if name == "installation read only" {
						installation["permissions"] = map[string]string{"contents": "read"}
					} else if name == "wrong installation" {
						installation["id"] = 999
					} else if name == "wrong owner" {
						installation["account"] = map[string]string{"login": "other"}
					}
					writeJSON(t, w, http.StatusOK, installation)
				case "/app/installations/456/access_tokens":
					response := appTokenJSON("write", time.Now().Add(time.Hour))
					if name == "token read only" {
						response["permissions"] = map[string]string{"contents": "read"}
					} else if name == "token near expiry" {
						response["expires_at"] = time.Now().Add(30 * time.Second).UTC().Format(time.RFC3339)
					} else if name == "wrong token repository" {
						response["repositories"] = []map[string]any{{"id": 999, "full_name": "other/repo"}}
					}
					writeJSON(t, w, http.StatusCreated, response)
				default:
					t.Error("rejected App token used for repository request")
					w.WriteHeader(http.StatusNotFound)
				}
			})
			if _, err := m.ValidateGitHub(context.Background(), c); err == nil || strings.Contains(err.Error(), c.PrivateKey) || strings.Contains(err.Error(), "ghs_PRIVATE_INSTALLATION_TOKEN") {
				t.Fatalf("App denial: %v", err)
			}
		})
	}
}

func TestAppPrivateKeyFormats(t *testing.T) {
	c, key := appTestConfig(t)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	c.PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	if err := New(t.TempDir(), testMasterKey()).SetGitHub(c); err != nil {
		t.Fatalf("PKCS8 RSA key rejected: %v", err)
	}
	_, edKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPKCS8, err := x509.MarshalPKCS8PrivateKey(edKey)
	if err != nil {
		t.Fatal(err)
	}
	c.PrivateKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: edPKCS8}))
	if err := New(t.TempDir(), testMasterKey()).SetGitHub(c); err == nil {
		t.Fatal("non-RSA App key accepted")
	}
}

func TestCreatePrivateRepoOnlyExplicitPrivateAutoInit(t *testing.T) {
	posts := 0
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		requirePAT(t, r)
		switch r.Method + " " + r.URL.Path {
		case "GET /user":
			writeJSON(t, w, http.StatusOK, map[string]string{"login": "owner"})
		case "POST /user/repos":
			var payload struct {
				Name     string `json:"name"`
				Private  bool   `json:"private"`
				AutoInit bool   `json:"auto_init"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload.Name != "new-repo" || !payload.Private || !payload.AutoInit {
				t.Fatal("repo creation was not private and auto-initialized")
			}
			posts++
			writeJSON(t, w, http.StatusCreated, repoJSON(true, true, "owner/new-repo"))
		case "GET /repos/owner/new-repo":
			writeJSON(t, w, http.StatusOK, repoJSON(true, true, "owner/new-repo"))
		default:
			t.Errorf("unexpected repository creation request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	info, err := m.CreatePrivateRepo(context.Background(), patConfig(), "new-repo")
	if err != nil || !info.Private || !info.CanPush || info.FullName != "owner/new-repo" || posts != 1 || m.GitHub().AuthMode != "none" {
		t.Fatalf("create repo: %#v, %v", info, err)
	}
	if _, err := m.CreatePrivateRepo(context.Background(), patConfig(), "../unsafe"); err == nil {
		t.Fatal("unsafe repository name accepted")
	}
}

func TestRemoteDeleteErrorsAreReturned(t *testing.T) {
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Error("Delete issued non-object request")
		}
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, testToken+" upstream-delete-secret")
	})
	m.SetGitHub(patConfig())
	for _, o := range []domain.StoredObject{
		{Backend: "github_release", Key: testKey, Repo: "owner/repo", AssetID: 202, ReleaseID: 101, Size: 1},
		{Backend: "github_contents", Key: testKey, Repo: "owner/repo", Branch: "main", Path: "nsb/project-1/" + testKey + "/mod.jar", SHA: testSHA, Size: 1},
		{Backend: "github_gist", Key: testKey, GistID: testGistID, Path: gistFilename(testKey), Encrypted: true, Size: 1},
	} {
		err := m.Delete(context.Background(), o)
		if err == nil || !strings.Contains(err.Error(), "HTTP 403") || strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "upstream-delete-secret") {
			t.Fatalf("Delete error swallowed or leaked: %v", err)
		}
	}
}

func TestGitHubContextCancellationAndConfigLock(t *testing.T) {
	entered := make(chan struct{})
	m := New(t.TempDir(), testMasterKey())
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		close(entered)
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	if err := m.SetGitHub(patConfig()); err != nil {
		t.Fatal(err)
	}
	requestCtx, cancelRequest := context.WithCancel(context.Background())
	defer cancelRequest()
	source := testSource(t, []byte("x"))
	result := make(chan error, 1)
	go func() {
		_, err := m.Put(requestCtx, "github_contents", testKey, "mod.jar", source, "p", "v")
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("request never reached fake transport")
	}
	changed := make(chan error, 1)
	go func() { changed <- m.SetGitHub(domain.GitHubConfig{}) }()
	select {
	case err := <-changed:
		if err != nil || m.GitHub().AuthMode != "none" {
			t.Fatal("config update failed")
		}
	case <-time.After(time.Second):
		t.Fatal("configuration mutex held across network call")
	}
	cancelRequest()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("Put cancellation lost: %v", err)
	}
	m.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if _, err := m.ValidateGitHub(ctx, patConfig()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("HTTP context cancellation lost: %v", err)
	}
}
