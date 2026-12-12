package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/database"
	"ni-sourcebucket/internal/domain"
)

type curseForgeTestIDs struct {
	mu     sync.Mutex
	values map[string]int64
}

func newCurseForgeTestIDs() *curseForgeTestIDs {
	return &curseForgeTestIDs{values: make(map[string]int64)}
}

func (ids *curseForgeTestIDs) CurseForgeID(_ context.Context, kind, nativeID string) (int64, error) {
	ids.mu.Lock()
	defer ids.mu.Unlock()
	key := kind + ":" + nativeID
	if id, ok := ids.values[key]; ok {
		return id, nil
	}
	id := int64(len(ids.values) + 1)
	ids.values[key] = id
	return id, nil
}

type curseForgeMemoryRepo struct{ *memoryRepo }

func (repo curseForgeMemoryRepo) ListPublishedVersions(ctx context.Context, id string) ([]domain.Version, error) {
	return repo.ListVersions(ctx, id)
}

func newCurseForgeTestServer(repo *memoryRepo, ids curseForgeIDStore) *Server {
	return New(&config.Config{PublicURL: "https://bucket.example"}, &fakeAuth{ready: true}, WithRepository(curseForgeMemoryRepo{repo}), WithCurseForgeIDStore(ids))
}

func curseForgeRequest(s *Server, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-API-Key", "api-secret")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestCurseForgeCatalogUsesLiveOfficialShapes(t *testing.T) {
	s := newCurseForgeTestServer(newMemoryRepo(), newCurseForgeTestIDs())
	for _, tc := range []struct {
		path       string
		wantLength int
	}{
		{"/v1/games/432", 0},
		{"/v1/categories?gameId=432&classesOnly=true", 9},
		{"/v1/categories?gameId=432&classId=6", 52},
		{"/v1/games/432/version-types", 41},
		{"/v1/games/432/versions", 38},
		{"/v2/games/432/versions", 38},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := curseForgeRequest(s, http.MethodGet, tc.path, "")
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			var response struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if tc.wantLength == 0 {
				var game map[string]any
				if err := json.Unmarshal(response.Data, &game); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"id", "name", "slug", "dateModified", "assets", "status", "apiStatus", "supportedFeatures"} {
					if _, ok := game[key]; !ok {
						t.Errorf("game field %q missing", key)
					}
				}
				return
			}
			var list []json.RawMessage
			if err := json.Unmarshal(response.Data, &list); err != nil {
				t.Fatal(err)
			}
			if len(list) != tc.wantLength {
				t.Fatalf("got %d records, want %d", len(list), tc.wantLength)
			}
		})
	}
}

func TestCurseForgeSearchPaginationFilteringAndIdentifierStability(t *testing.T) {
	repo := newMemoryRepo()
	repo.projects["native-a"] = domain.Project{ID: "native-a", Slug: "alpha", Name: "Alpha", Summary: "first", Type: "mod", MCVersions: []string{"1.21.1"}, Loaders: []string{"fabric"}, CreatedAt: 10, UpdatedAt: 20}
	repo.projects["native-b"] = domain.Project{ID: "native-b", Slug: "beta", Name: "Beta", Summary: "second", Type: "modpack", MCVersions: []string{"1.20.1"}, Loaders: []string{"forge"}, CreatedAt: 11, UpdatedAt: 21}
	repo.versions["version-a"] = domain.Version{ID: "version-a", ProjectID: "native-a", MCVersions: []string{"1.21.1"}, Loaders: []string{"fabric"}}
	ids := newCurseForgeTestIDs()
	s := newCurseForgeTestServer(repo, ids)
	w := curseForgeRequest(s, http.MethodGet, "/v1/mods/search?gameId=432&classId=6&gameVersion=1.21.1&modLoaderType=4&pageSize=1&index=0", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var response struct {
		Data       []map[string]any     `json:"data"`
		Pagination curseForgePagination `json:"pagination"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Data) != 1 || response.Data[0]["name"] != "Alpha" || response.Pagination.TotalCount != 1 {
		t.Fatalf("unexpected search response: %+v", response)
	}
	firstID := int64(response.Data[0]["id"].(float64))
	w = curseForgeRequest(s, http.MethodGet, "/v1/mods/"+strconv.FormatInt(firstID, 10), "")
	if w.Code != http.StatusOK {
		t.Fatalf("get project status=%d body=%s", w.Code, w.Body.String())
	}
	w = curseForgeRequest(s, http.MethodGet, "/v1/mods/search?gameId=432&pageSize=1&index=1", "")
	if w.Code != http.StatusOK {
		t.Fatalf("page status=%d", w.Code)
	}
	if _, ok := ids.values["project:native-a"]; !ok {
		t.Fatal("numeric ID was not persisted in the supplied compatibility store")
	}
	for _, path := range []string{
		"/v1/mods/search?gameId=432&pageSize=0",
		"/v1/mods/search?gameId=432&sortField=99",
		"/v1/mods/search?gameId=432&modLoaderType=99",
	} {
		if got := curseForgeRequest(s, http.MethodGet, path, "").Code; got != http.StatusBadRequest {
			t.Errorf("%s returned %d, want 400", path, got)
		}
	}
}

func TestCurseForgeRoutesRequireLocalAuthAndHidePrivateCatalogs(t *testing.T) {
	repo := newMemoryRepo()
	repo.projects["secret"] = domain.Project{ID: "secret", Slug: "secret", Name: "Private", Type: "mod"}
	s := newCurseForgeTestServer(repo, newCurseForgeTestIDs())
	unauthenticated := httptest.NewRecorder()
	s.ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/v1/games", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d", unauthenticated.Code)
	}
	if got := curseForgeRequest(s, http.MethodGet, "/v1/mods/2147483647", "").Code; got != http.StatusNotFound {
		t.Fatalf("unknown mod ID status=%d", got)
	}
	if got := curseForgeRequest(s, http.MethodGet, "/v2/unsupported", "").Code; got != http.StatusNotFound {
		t.Fatalf("unsupported v2 route status=%d", got)
	}
}

func TestCurseForgeIDAllocationIsStableAndKindsAreIndependent(t *testing.T) {
	store, err := database.Open(filepath.Join(t.TempDir(), "curseforge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	projectID, err := store.CurseForgeID(ctx, "project", "native-project")
	if err != nil {
		t.Fatal(err)
	}
	fileID, err := store.CurseForgeID(ctx, "file", "native-file")
	if err != nil {
		t.Fatal(err)
	}
	again, err := store.CurseForgeID(ctx, "project", "native-project")
	if err != nil || again != projectID || projectID <= 0 || fileID <= 0 || fileID == projectID {
		t.Fatalf("unstable IDs project=%d again=%d file=%d err=%v", projectID, again, fileID, err)
	}
	if _, err := store.CurseForgeID(ctx, "invalid", "native"); err == nil {
		t.Fatal("invalid identifier kind accepted")
	}
}
