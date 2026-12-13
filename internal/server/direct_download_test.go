package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

func requireCloudRedirect(t *testing.T, w *httptest.ResponseRecorder, backend string) {
	t.Helper()
	if w.Code != http.StatusTemporaryRedirect || w.Header().Get("Location") != replicaSignedURL(backend) || w.Header().Get("X-Storage-Backend") != backend || w.Body.Len() != 0 {
		t.Fatal("expected empty signed redirect", w.Code, w.Header(), w.Body.String())
	}
	if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") || w.Header().Get("CDN-Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("signed credential may be cached or leaked as referrer", w.Header())
	}
}

func TestRealCloudDownloadsNativeCurseForgeAndSignedLink(t *testing.T) {
	for _, backend := range []string{"github_release", "cnb_release"} {
		t.Run(backend, func(t *testing.T) {
			f := newRealFixture(t)
			p := f.project(t, "direct")
			blobs := &replicaTestBlobs{available: []string{"local", backend}}
			f.server.blobs = blobs
			WithCurseForgeIDStore(f.store)(f.server)
			runtime := f.cfg.Runtime()
			runtime.DefaultStorage, runtime.AutoSync = backend, "off"
			f.cfg.ApplyRuntime(runtime)
			v := replicaVersionResponse(t, runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "mod.jar", map[string]string{"version_number": "1.0"})), 201)
			native := "/api/v1/versions/" + v.ID + "/download"
			if w := f.do("GET", native, "", "", false); w.Code != 401 {
				t.Fatal("anonymous download", w.Code)
			}
			_, metadataKey := f.token(t, p.ID, []string{security.ActionVersionsRead}, 100)
			if w := f.do("GET", native, "", metadataKey, false); w.Code != 403 {
				t.Fatal("metadata token downloaded", w.Code)
			}
			if len(blobs.signs) != 0 || len(blobs.opens) != 0 {
				t.Fatal("provider accessed before authorization")
			}
			_, key := f.token(t, p.ID, []string{security.ActionProjectsRead, security.ActionVersionsRead, security.ActionDownload}, 100)
			requireCloudRedirect(t, f.do("GET", native, "", key, false), backend)
			modID, err := f.store.CurseForgeID(context.Background(), "project", p.ID)
			if err != nil {
				t.Fatal(err)
			}
			fileID, err := f.store.CurseForgeID(context.Background(), "file", v.ID)
			if err != nil {
				t.Fatal(err)
			}
			cf := "/v1/mods/" + strconv.FormatInt(modID, 10) + "/files/" + strconv.FormatInt(fileID, 10) + "/download-url"
			w := f.do("GET", cf, "", key, false)
			var response struct {
				Data string `json:"data"`
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Data != f.cfg.PublicURL+native {
				t.Fatal("invalid compatibility URL", w.Code, w.Body.String())
			}
			requireCloudRedirect(t, f.do("GET", native, "", key, false), backend)
			body := `{"project_id":"` + p.ID + `","version_id":"` + v.ID + `","expires_at":` + timeInt(time.Now().Add(time.Hour).Unix()) + `,"max_uses":1}`
			w = f.do("POST", "/api/v1/signed-links", body, "", true)
			var link struct {
				Data domain.SignedLink `json:"data"`
			}
			if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &link) != nil {
				t.Fatal(w.Code, w.Body.String())
			}
			u, err := url.Parse(link.Data.URL)
			if err != nil {
				t.Fatal(err)
			}
			requireCloudRedirect(t, f.do("GET", u.RequestURI(), "", "", false), backend)
			if w := f.do("GET", u.RequestURI(), "", "", false); w.Code != 401 {
				t.Fatal("single-use redirect reused", w.Code)
			}
			if len(blobs.opens) != 0 || !reflect.DeepEqual(blobs.signs, []string{backend, backend, backend}) {
				t.Fatal("cloud object proxied or metadata resolved signed credential", blobs.opens, blobs.signs)
			}
			stored, err := f.store.GetVersion(context.Background(), v.ID)
			if err != nil || stored.Downloads != 3 {
				t.Fatal("redirect counted twice or not counted", stored.Downloads, err)
			}
		})
	}
}

type unsafeDirectBlobs struct {
	*replicaTestBlobs
	location string
}

func (b *unsafeDirectBlobs) SignedURL(_ context.Context, o domain.StoredObject) (string, error) {
	b.signs = append(b.signs, o.Backend)
	return b.location, nil
}

func TestCloudDownloadNeverProxiesAndRejectsUnsafeTargets(t *testing.T) {
	for _, location := range []string{"", "https://evil.test/file?signature=x", "https://api.cnb.cool/private/repo?share=true", "https://release-assets.githubusercontent.com/file"} {
		repo := newMemoryRepo()
		repo.versions["v1"] = domain.Version{ID: "v1", ProjectID: "p1", Size: 4, Storage: domain.StoredObject{Backend: "cnb_release", Replicas: []domain.StoredObject{{Backend: "github_release"}}}}
		blobs := &unsafeDirectBlobs{replicaTestBlobs: &replicaTestBlobs{data: []byte("file")}, location: location}
		s := New(&config.Config{PublicURL: "https://bucket.example"}, &fakeAuth{}, WithRepository(repo), WithStorage(blobs))
		w := authenticatedRequest(s, "GET", "/api/v1/versions/v1/download", "")
		if w.Code != 502 || w.Header().Get("Location") != "" || len(blobs.opens) != 0 || repo.downloads != 0 || len(blobs.signs) != 2 || strings.Contains(w.Body.String(), "signature") {
			t.Fatal("unsafe redirect or proxy fallback", w.Code, w.Header(), blobs, w.Body.String())
		}
	}
}

func TestLocalDownloadRetainsRangeAndConditionalRequests(t *testing.T) {
	f := newRealFixture(t)
	p := f.project(t, "local-range")
	v := replicaVersionResponse(t, runReleaseRequest(f.server, releaseUploadRequest(t, f, p.ID, "mod.jar", map[string]string{"version_number": "1.0"})), 201)
	path := "/api/v1/versions/" + v.ID + "/download"
	content := archiveFixture(t)
	for _, tc := range []struct {
		name, value string
		code        int
		data        []byte
	}{
		{"Range", "bytes=1-3", 206, content[1:4]},
		{"If-None-Match", `"sha1:` + v.SHA1 + `"`, 304, nil},
		{"Range", "bytes=999999-", 416, nil},
	} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.AddCookie(f.cookie)
		r.Header.Set(tc.name, tc.value)
		w := httptest.NewRecorder()
		f.server.ServeHTTP(w, r)
		if w.Code != tc.code || w.Header().Get("Location") != "" || w.Header().Get("X-Storage-Backend") != "local" {
			t.Fatal("local download changed", w.Code, w.Header())
		}
		if tc.data != nil && !bytes.Equal(w.Body.Bytes(), tc.data) {
			t.Fatal("incorrect range data")
		}
	}
	if w := f.do("GET", path, "", "", true); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), content) {
		t.Fatal("local file no longer served", w.Code)
	}
	stored, err := f.store.GetVersion(context.Background(), v.ID)
	if err != nil || stored.Downloads != 1 {
		t.Fatal("partial/conditional counted as complete", stored.Downloads, err)
	}
}

func TestDownloadResolutionHonorsCancellation(t *testing.T) {
	blobs := &replicaTestBlobs{}
	s := &Server{blobs: blobs}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.resolveVersionDownload(ctx, domain.Version{Storage: domain.StoredObject{Backend: "cnb_release"}})
	if err != context.Canceled || len(blobs.signs) != 0 || len(blobs.opens) != 0 {
		t.Fatal("cancelled download contacted provider", err)
	}
}
