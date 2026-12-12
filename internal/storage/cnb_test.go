package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	gitserver "github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage/memory"

	"ni-sourcebucket/internal/domain"
)

const cnbTestToken = "cnb_PRIVATE_PAT_NEVER_EXPOSE"
const cnbTestKey = "12345678-1234-4234-8234-123456789abc"

func cnbTestConfig() domain.CNBConfig {
	return domain.CNBConfig{AuthMode: "pat", Token: cnbTestToken, Repo: "org/group/private", Branch: "main"}
}

func cnbRepoJSON() map[string]any {
	return map[string]any{"path": "org/group/private", "visibility_level": "Private", "access": "Developer", "freeze": false}
}

func cnbSource(t *testing.T, data []byte) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "input.jar")
	if err := os.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestCNBConfigPrivateRepositoryAndAvailability(t *testing.T) {
	for _, change := range []map[string]any{nil, {"visibility_level": "Public"}, {"access": "Reporter"}, {"freeze": true}, {"path": "org/other"}} {
		m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+cnbTestToken || r.URL.Host != "api.cnb.cool" {
				t.Fatal("missing authenticated CNB request")
			}
			body := cnbRepoJSON()
			for k, v := range change {
				body[k] = v
			}
			writeJSON(t, w, 200, body)
		})
		if !reflect.DeepEqual(m.AvailableBackends(), []string{"local"}) {
			t.Fatal("unconfigured cloud available")
		}
		c := cnbTestConfig()
		if err := m.SetCNB(c); err != nil {
			t.Fatal(err)
		}
		if !m.BackendAvailable("cnb_repo") || !m.BackendAvailable("cnb_release") || m.BackendAvailable("github_release") {
			t.Fatal("incorrect availability")
		}
		_, err := m.ValidateCNB(context.Background(), c)
		if (err != nil) != (change != nil) {
			t.Fatal("private writable repository policy", change, err)
		}
		for _, invalid := range []domain.CNBConfig{
			{AuthMode: "app", Token: c.Token, Repo: c.Repo},
			{AuthMode: "pat", Token: "bad\r\n", Repo: c.Repo},
			{AuthMode: "pat", Token: c.Token, Repo: "https://cnb.cool/org/repo"},
			{AuthMode: "pat", Token: c.Token, Repo: "org/../repo"},
		} {
			if err := m.SetCNB(invalid); err == nil || strings.Contains(err.Error(), c.Token) {
				t.Fatal("unsafe CNB configuration accepted")
			}
			if m.CNB() != c {
				t.Fatal("invalid configuration changed saved credentials")
			}
		}
		if err := m.SetCNB(domain.CNBConfig{AuthMode: "none"}); err != nil || m.BackendAvailable("cnb_repo") || m.CNB().Token != "" {
			t.Fatal("disconnect retained CNB")
		}
	}
}

func TestCNBReleaseUploadConfirmAuthenticatedDownloadAndDelete(t *testing.T) {
	ctx := context.Background()
	data := []byte("private release artifact")
	var tag string
	var uploaded, confirmed, deleted bool
	base := "/org/group/private/-/releases/release-1"
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "objects.cos.ap-shanghai.myqcloud.com" {
			if r.Header.Get("Authorization") != "" || strings.Contains(r.URL.String(), cnbTestToken) {
				t.Fatal("PAT leaked to object store")
			}
			if r.Method == "PUT" {
				body, err := io.ReadAll(r.Body)
				if err != nil || !bytes.Equal(body, data) || r.ContentLength != int64(len(data)) {
					t.Fatal("invalid asset bytes", err)
				}
				uploaded = true
				w.WriteHeader(200)
			} else {
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				_, _ = w.Write(data)
			}
			return
		}
		if r.URL.Host != "api.cnb.cool" || r.Header.Get("Authorization") != "Bearer "+cnbTestToken {
			t.Fatal("CNB API not authenticated", r.URL)
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/org/group/private":
			writeJSON(t, w, 200, cnbRepoJSON())
		case r.Method == "POST" && r.URL.Path == "/org/group/private/-/releases":
			var input map[string]any
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			tag, _ = input["tag_name"].(string)
			if input["target_commitish"] != "main" || tag != "nsb-project-"+cnbTestKey {
				t.Fatal("invalid isolated release")
			}
			writeJSON(t, w, 201, map[string]any{"id": "release-1", "tag_name": tag})
		case r.Method == "POST" && r.URL.Path == base+"/asset-upload-url":
			var input map[string]any
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			if input["ttl"] != float64(0) || input["overwrite"] != false || input["size"] != float64(len(data)) {
				t.Fatal("invalid retention/upload request")
			}
			writeJSON(t, w, 201, map[string]any{"upload_url": "https://objects.cos.ap-shanghai.myqcloud.com/asset?signature=private", "verify_url": "https://api.cnb.cool" + base + "/asset-upload-confirmation/upload-token/path?ttl=1"})
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, base+"/asset-upload-confirmation/"):
			if !uploaded || r.URL.Query().Get("ttl") != "0" {
				t.Fatal("confirmation before upload or temporary retention")
			}
			confirmed = true
			w.WriteHeader(200)
		case r.Method == "GET" && r.URL.Path == base:
			if !confirmed {
				t.Fatal("asset fetched before confirmation")
			}
			writeJSON(t, w, 200, map[string]any{"id": "release-1", "tag_name": tag, "assets": []map[string]any{{"id": "asset-1", "name": "artifact.jar", "size": len(data)}}})
		case r.Method == "GET" && r.URL.Path == "/org/group/private/-/releases/download/"+tag+"/artifact.jar":
			w.Header().Set("Location", "https://objects.cos.ap-shanghai.myqcloud.com/asset?signature=private")
			w.WriteHeader(302)
		case r.Method == "DELETE" && r.URL.Path == base+"/assets/asset-1":
			deleted = true
			w.WriteHeader(200)
		default:
			t.Fatalf("unexpected CNB request %s %s", r.Method, r.URL)
		}
	})
	if err := m.SetCNB(cnbTestConfig()); err != nil {
		t.Fatal(err)
	}
	o, err := m.Put(ctx, "cnb_release", cnbTestKey, "artifact.jar", cnbSource(t, data), "project", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateObject(o); err != nil {
		t.Fatal(err)
	}
	reader, size, err := m.Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || !bytes.Equal(got, data) || size != int64(len(data)) {
		t.Fatal("download changed artifact", err)
	}
	if err := m.Delete(ctx, o); err != nil || !deleted {
		t.Fatal("asset-only delete failed", err)
	}
}

func TestCNBRejectsUntrustedAssetURLsAndRedactsFailures(t *testing.T) {
	for _, raw := range []string{"http://cnb.cool/file", "https://cnb.cool.evil.test/file", "https://127.0.0.1/file", "https://user:pass@cnb.cool/file", "https://cnb.cool:444/file", "https://example.com/file", "https://cnb.cool/file#fragment"} {
		u, _ := url.Parse(raw)
		if allowedCNBAssetURL(u) {
			t.Fatal("untrusted asset URL accepted", raw)
		}
	}
	for _, raw := range []string{"https://cnb.cool/file", "https://release-assets.cnb.cool/file", "https://bucket-123.cos.ap-guangzhou.myqcloud.com/file?signature=private"} {
		u, _ := url.Parse(raw)
		if !allowedCNBAssetURL(u) {
			t.Fatal("trusted CNB URL rejected", raw)
		}
	}
	calls := 0
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Location", "https://evil.test/"+cnbTestToken)
		w.WriteHeader(302)
	})
	if err := m.SetCNB(cnbTestConfig()); err != nil {
		t.Fatal(err)
	}
	o := domain.StoredObject{Backend: "cnb_release", Key: cnbTestKey, Repo: cnbTestConfig().Repo, Path: "a.jar", ReleaseRef: "release-1", AssetRef: "asset-1", Tag: "nsb-project-" + cnbTestKey, Size: 1}
	if _, _, err := m.Open(context.Background(), o); err == nil || strings.Contains(err.Error(), cnbTestToken) || calls != 1 {
		t.Fatal("unsafe redirect followed or leaked", err, calls)
	}
}

func TestCNBRepoPushCreatesOnlyIsolatedImmutableBranch(t *testing.T) {
	ctx := context.Background()
	data := []byte("private repo artifact")
	remote := memory.NewStorage()
	endpoint, err := transport.NewEndpoint("https://cnb.cool/org/group/private.git")
	if err != nil {
		t.Fatal(err)
	}
	server := gitserver.NewServer(gitserver.MapLoader{endpoint.String(): remote})
	session, err := server.NewReceivePackSession(endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	m := fakeManager(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "api.cnb.cool" {
			if r.Header.Get("Authorization") != "Bearer "+cnbTestToken {
				t.Fatal("missing CNB API PAT")
			}
			if r.URL.Path == "/org/group/private" {
				writeJSON(t, w, 200, cnbRepoJSON())
				return
			}
			if strings.Contains(r.URL.Path, "/-/git/contents/") {
				if r.Header.Get("Accept") != "application/vnd.cnb.raw+json" {
					t.Fatal("not requesting raw content")
				}
				ref, err := remote.Reference(plumbing.NewBranchReferenceName("nsb/" + cnbTestKey))
				if err != nil || r.URL.Query().Get("ref") != ref.Hash().String() {
					t.Fatal("download not pinned to immutable commit", err)
				}
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				_, _ = w.Write(data)
				return
			}
		} else if r.URL.Host == "cnb.cool" {
			username, password, ok := r.BasicAuth()
			if !ok || username == "" || password != cnbTestToken || strings.Contains(r.URL.String(), cnbTestToken) {
				t.Fatal("unsafe Git PAT authentication")
			}
			if r.Method == "GET" && r.URL.Path == "/org/group/private.git/info/refs" {
				w.Header().Set("Content-Type", "application/x-git-receive-pack-advertisement")
				e := pktline.NewEncoder(w)
				if err := e.EncodeString("# service=git-receive-pack\n"); err != nil {
					t.Fatal(err)
				}
				if err := e.Flush(); err != nil {
					t.Fatal(err)
				}
				refs, err := session.AdvertisedReferencesContext(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if err := refs.Encode(w); err != nil {
					t.Fatal(err)
				}
				return
			}
			if r.Method == "POST" && r.URL.Path == "/org/group/private.git/git-receive-pack" {
				request := packp.NewReferenceUpdateRequest()
				if err := request.Decode(r.Body); err != nil {
					t.Fatal(err)
				}
				report, err := session.ReceivePack(ctx, request)
				if err != nil {
					t.Fatal(err)
				}
				w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
				if err := report.Encode(w); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("unexpected Git request %s %s", r.Method, r.URL)
	})
	if err := m.SetCNB(cnbTestConfig()); err != nil {
		t.Fatal(err)
	}
	source := cnbSource(t, data)
	o, err := m.Put(ctx, "cnb_repo", cnbTestKey, "artifact.jar", source, "project", "1.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := validateObject(o); err != nil {
		t.Fatal(err)
	}
	commit, err := object.GetCommit(remote, plumbing.NewHash(o.SHA))
	if err != nil || len(commit.ParentHashes) != 0 {
		t.Fatal("not an isolated orphan commit", err)
	}
	file, err := commit.File("artifact.jar")
	if err != nil {
		t.Fatal(err)
	}
	contents, err := file.Contents()
	if err != nil || contents != string(data) {
		t.Fatal("pushed pack changed artifact", err)
	}
	if _, err := remote.Reference(plumbing.NewBranchReferenceName("main")); err == nil {
		t.Fatal("push modified main")
	}
	if _, err := m.Put(ctx, "cnb_repo", cnbTestKey, "artifact.jar", source, "project", "1.0"); err == nil {
		t.Fatal("push overwrote an existing object")
	}
	reader, size, err := m.Open(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	got, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(got, data) || size != int64(len(data)) {
		t.Fatal("immutable repo download failed", err)
	}
}
