package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

type curseForgeListResponse struct {
	Data       []map[string]any     `json:"data"`
	Pagination curseForgePagination `json:"pagination"`
}

func decodeCurseForgeList(t *testing.T, response *httptest.ResponseRecorder) curseForgeListResponse {
	t.Helper()
	if response.Code != 200 {
		t.Fatalf("HTTP %d: %s", response.Code, response.Body.String())
	}
	var result curseForgeListResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Data == nil {
		t.Fatal("collection is null instead of []")
	}
	return result
}

func TestCurseForgePaginationAndStableSortTies(t *testing.T) {
	repo := newMemoryRepo()
	for _, id := range []string{"c", "b", "a"} {
		repo.projects[id] = domain.Project{ID: id, Slug: id, Name: "Equal", Type: "mod", Downloads: 7}
	}
	server := newCurseForgeTestServer(repo, newCurseForgeTestIDs())
	for _, field := range []int{1, 3, 4, 6, 11, 13} {
		for _, order := range []string{"asc", "desc"} {
			for attempt := 0; attempt < 8; attempt++ {
				result := decodeCurseForgeList(t, curseForgeRequest(server, "GET", fmt.Sprintf("/v1/mods/search?gameId=432&sortField=%d&sortOrder=%s", field, order), ""))
				if len(result.Data) != 3 {
					t.Fatal("missing projects")
				}
				for i, slug := range []string{"a", "b", "c"} {
					if result.Data[i]["slug"] != slug {
						t.Fatalf("unstable tie order: %+v", result.Data)
					}
				}
			}
		}
	}
	for _, index := range []int{3, 4, 9999} {
		result := decodeCurseForgeList(t, curseForgeRequest(server, "GET", fmt.Sprintf("/v1/mods/search?gameId=432&index=%d&pageSize=1", index), ""))
		if len(result.Data) != 0 || result.Pagination.ResultCount != 0 || result.Pagination.TotalCount != 3 || result.Pagination.Index != index {
			t.Fatalf("bad empty page: %+v", result)
		}
	}
	for _, query := range []string{"pageSize=0", "pageSize=51", "index=-1", "index=9999&pageSize=2", "pageSize=x", "index=9223372036854775807", "sortField=14", "sortOrder=wrong", "authorId=1"} {
		if got := curseForgeRequest(server, "GET", "/v1/mods/search?gameId=432&"+query, "").Code; got != 400 {
			t.Errorf("%s: %d", query, got)
		}
	}
}

func TestCurseForgeOfficialListParametersAndCategories(t *testing.T) {
	repo := newMemoryRepo()
	repo.projects["a"] = domain.Project{ID: "a", Slug: "a", Type: "mod", Tags: []string{"technology"}}
	repo.versions["v"] = domain.Version{ID: "v", ProjectID: "a", Loaders: []string{"fabric"}, MCVersions: []string{"1.21.1"}}
	server := newCurseForgeTestServer(repo, newCurseForgeTestIDs())
	q := url.Values{"gameId": {"432"}, "categoryId": {"12"}, "categoryIds": {"[6]"}, "gameVersion": {"wrong"}, "gameVersions": {"[\"1.21.1\"]"}, "modLoaderType": {"999"}, "modLoaderTypes": {"[4]"}}
	result := decodeCurseForgeList(t, curseForgeRequest(server, "GET", "/v1/mods/search?"+q.Encode(), ""))
	if len(result.Data) != 1 {
		t.Fatal("official array overrides not applied")
	}
	for _, raw := range []string{"[null]", "[true]", "[]", "1,2", "[{}]"} {
		q.Set("categoryIds", raw)
		if got := curseForgeRequest(server, "GET", "/v1/mods/search?"+q.Encode(), "").Code; got != 400 {
			t.Errorf("invalid array %s accepted: %d", raw, got)
		}
	}
	all := decodeCurseForgeList(t, curseForgeRequest(server, "GET", "/v1/categories?gameId=432&classesOnly=false", ""))
	if len(all.Data) != 148 {
		t.Fatal("false must not exclude classes")
	}
	if curseForgeVersionTypeID("1.21.1") == 0 {
		t.Fatal("official version type missing")
	}
}

func TestCurseForgeRealAuthorizationPublicationAndFileContract(t *testing.T) {
	f := newRealFixture(t)
	f.server.curseForgeIDs = f.store
	allowed, private := f.project(t, "cf-allowed"), f.project(t, "cf-private")
	ctx := context.Background()
	for _, tc := range []struct {
		id, project, version string
		published            bool
	}{
		{"published", allowed.ID, "1.21.1", true}, {"draft", allowed.ID, "1.20.1", false}, {"private-file", private.ID, "1.21.1", true},
	} {
		version := domain.Version{ID: tc.id, ProjectID: tc.project, Name: tc.id, VersionNumber: tc.id, Filename: tc.id + ".jar", Size: 123, SHA1: strings.Repeat("a", 40), SHA512: strings.Repeat("b", 128), Loaders: []string{"fabric"}, MCVersions: []string{tc.version}, CreatedAt: 2, Changelog: "line <script>\nnext", Storage: domain.StoredObject{Key: "private-provider-key"}}
		if err := f.store.CreateVersion(ctx, version); err != nil {
			t.Fatal(err)
		}
		if tc.published {
			if err := f.store.PublishVersion(ctx, tc.project, tc.id); err != nil {
				t.Fatal(err)
			}
		}
	}
	_, key := f.token(t, allowed.ID, []string{security.ActionProjectsRead, security.ActionVersionsRead, security.ActionDownload}, 1000)
	_, projectsOnly := f.token(t, allowed.ID, []string{security.ActionProjectsRead}, 1000)
	_, downloadOnly := f.token(t, allowed.ID, []string{security.ActionDownload}, 1000)
	result := decodeCurseForgeList(t, f.do("GET", "/v1/mods/search?gameId=432", "", key, false))
	if len(result.Data) != 1 || result.Data[0]["slug"] != "cf-allowed" {
		t.Fatal("scope leak")
	}
	modID := int64(result.Data[0]["id"].(float64))
	path := "/v1/mods/" + strconv.FormatInt(modID, 10)
	files := decodeCurseForgeList(t, f.do("GET", path+"/files?modLoaderType=4", "", key, false))
	if len(files.Data) != 1 || files.Data[0]["displayName"] != "published" {
		t.Fatal("draft leaked")
	}
	file := files.Data[0]
	fileID := int64(file["id"].(float64))
	if !reflect.DeepEqual(file["gameVersions"], []any{"1.21.1", "Fabric"}) {
		t.Fatalf("loader capitalization: %v", file["gameVersions"])
	}
	hashes := file["hashes"].([]any)
	if len(hashes) != 1 || hashes[0].(map[string]any)["algo"] != float64(1) {
		t.Fatal("SHA512 mislabeled as MD5")
	}
	if strings.Contains(string(mustMarshal(file)), "private-provider-key") {
		t.Fatal("storage key exposed")
	}
	latest := result.Data[0]["latestFiles"].([]any)
	if len(latest) != 1 || result.Data[0]["mainFileId"] != float64(fileID) {
		t.Fatal("latest file metadata missing or draft leaked")
	}
	if indexes := result.Data[0]["latestFilesIndexes"].([]any); len(indexes) != 1 || indexes[0].(map[string]any)["modLoader"] != float64(4) {
		t.Fatal("latest index invalid")
	}
	for _, query := range []string{"gameVersion=1.20.1", "gameVersion=1.21.1&modLoaderType=1"} {
		got := decodeCurseForgeList(t, f.do("GET", "/v1/mods/search?gameId=432&"+query, "", key, false))
		if len(got.Data) != 0 {
			t.Fatal("draft or cross-version metadata used in filter")
		}
	}
	for _, suffix := range []string{"?index=9999&pageSize=1", "?gameVersionTypeId=2147483647", "?releaseTypes=2"} {
		if got := decodeCurseForgeList(t, f.do("GET", path+"/files"+suffix, "", key, false)); len(got.Data) != 0 {
			t.Fatal("file filter or empty page wrong")
		}
	}
	filePath := fmt.Sprintf("%s/files/%d", path, fileID)
	for _, suffix := range []string{"", "/download-url", "/changelog"} {
		if got := f.do("GET", filePath+suffix, "", key, false).Code; got != 200 {
			t.Errorf("file suffix %s: %d", suffix, got)
		}
	}
	for _, suffix := range []string{"/files", "/files/" + strconv.FormatInt(fileID, 10), "/files/" + strconv.FormatInt(fileID, 10) + "/download-url"} {
		if got := f.do("GET", path+suffix, "", projectsOnly, false).Code; got != 403 {
			t.Errorf("missing versions scope: %s %d", suffix, got)
		}
	}
	projectOnlyResult := decodeCurseForgeList(t, f.do("GET", "/v1/mods/search?gameId=432", "", projectsOnly, false))
	if len(projectOnlyResult.Data[0]["latestFiles"].([]any)) != 0 {
		t.Fatal("file metadata leaked to projects-only token")
	}
	if got := f.do("GET", "/v1/mods/search?gameId=432", "", downloadOnly, false).Code; got != 403 {
		t.Fatal("download token read metadata", got)
	}
	if got := f.do("GET", "/v1/games", "", "", true).Code; got != 403 {
		t.Fatal("session accepted instead of API token", got)
	}
	privateID, err := f.store.CurseForgeID(ctx, "project", private.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.do("GET", fmt.Sprintf("/v1/mods/%d", privateID), "", key, false).Code; got != 404 {
		t.Fatal("private identity disclosed", got)
	}
	draftID, err := f.store.CurseForgeID(ctx, "file", "draft")
	if err != nil {
		t.Fatal(err)
	}
	privateFileID, err := f.store.CurseForgeID(ctx, "file", "private-file")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{draftID, privateFileID} {
		if got := f.do("GET", fmt.Sprintf("%s/files/%d", path, id), "", key, false).Code; got != 404 {
			t.Fatal("draft or mismatched file disclosed", got)
		}
	}
	bulk := decodeCurseForgeList(t, f.do("POST", "/v1/mods/files", fmt.Sprintf(`{"fileIds":[%d,%d,%d],"signResponse":false}`, fileID, draftID, privateFileID), key, false))
	if len(bulk.Data) != 1 {
		t.Fatal("bulk leaks draft/private files")
	}
	mods := decodeCurseForgeList(t, f.do("POST", "/v1/mods", fmt.Sprintf(`{"modIds":[%d,%d],"filterPcOnly":true}`, modID, privateID), key, false))
	if len(mods.Data) != 1 {
		t.Fatal("bulk mod scope leak")
	}
	for _, tc := range []struct{ path, body string }{
		{"/v1/mods", `{"modIds":[2147483648]}`}, {"/v1/mods", `{"modIds":[-1]}`}, {"/v1/mods", `{"modIds":[]}`},
		{"/v1/mods/files", `{"fileIds":[1],"signResponse":true}`},
	} {
		if got := f.do("POST", tc.path, tc.body, key, false).Code; got != 400 {
			t.Errorf("invalid bulk accepted: %d", got)
		}
	}
	_, limited := f.token(t, allowed.ID, []string{security.ActionProjectsRead, security.ActionVersionsRead, security.ActionDownload}, 1)
	if got := f.do("GET", filePath+"/download-url", "", limited, false).Code; got != 200 {
		t.Fatal("rate charged twice", got)
	}
	if got := f.do("GET", filePath+"/download-url", "", limited, false).Code; got != 429 {
		t.Fatal("quota not enforced", got)
	}
	response := f.do("GET", filePath, "", key, false)
	if response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("CDN-Cache-Control") != "no-store" {
		t.Fatal("private cache headers lost")
	}
	if bytes.Contains(response.Body.Bytes(), []byte("storage")) {
		t.Fatal("private storage data exposed")
	}
}

// A declared Minecraft compatibility range (Maven-style interval, preserved verbatim
// by domain.NormalizeCompatibility) has no discrete version a CurseForge client can
// recognize. curseForgeFile must surface the literal boundary numbers instead of the
// raw interval syntax, or clients such as HNLLauncher filter every entry out and
// report an unknown game version (regression for the Ni-SourceBucket/HNLLauncher
// "未知版本" report).
func TestCurseForgeFileExposesIntervalBoundariesNotRawRangeSyntax(t *testing.T) {
	s := newCurseForgeTestServer(newMemoryRepo(), newCurseForgeTestIDs())
	version := domain.Version{ID: "v1", ProjectID: "p1", Name: "v1", Filename: "mod.jar", Loaders: []string{"forge"}, MCVersions: []string{"[1.20.1,1.21)"}}
	file, err := s.curseForgeFile(httptest.NewRequest(http.MethodGet, "/", nil), version)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(file["gameVersions"], []string{"1.20.1", "1.21", "Forge"}) {
		t.Fatalf("raw interval syntax leaked into gameVersions: %v", file["gameVersions"])
	}
}

func TestCurseForgeMissingStoreAndRepositoryFailClosed(t *testing.T) {
	server := newCurseForgeTestServer(newMemoryRepo(), nil)
	server.repo = nil
	if got := curseForgeRequest(server, "GET", "/v1/mods/search?gameId=432", "").Code; got != http.StatusServiceUnavailable {
		t.Fatal("nil repository did not fail closed", got)
	}
	repo := newMemoryRepo()
	repo.projects["a"] = domain.Project{ID: "a", Slug: "a", Type: "mod"}
	server = newCurseForgeTestServer(repo, nil)
	if got := curseForgeRequest(server, "GET", "/v1/mods/search?gameId=432", "").Code; got != 500 {
		t.Fatal("missing ID store did not fail closed", got)
	}
}

func TestCurseForgeObservedSortDefaultsAndModFields(t *testing.T) {
	repo := newMemoryRepo()
	for i, name := range []string{"Zebra", "alpha", "Beta"} {
		id := strconv.Itoa(i)
		repo.projects[id] = domain.Project{ID: id, Slug: id, Name: name, Type: "mod"}
	}
	repo.versions["v"] = domain.Version{ID: "v", ProjectID: "1", Loaders: []string{"fabric"}, MCVersions: []string{"1.21.1"}, Metadata: domain.Metadata{License: "MIT"}}
	server := newCurseForgeTestServer(repo, newCurseForgeTestIDs())
	for _, order := range []string{"", "&sortOrder=asc"} {
		result := decodeCurseForgeList(t, curseForgeRequest(server, "GET", "/v1/mods/search?gameId=432&sortField=4"+order, ""))
		for i, name := range []string{"alpha", "Beta", "Zebra"} {
			if result.Data[i]["name"] != name {
				t.Fatal("default name sort differs from official ascending order")
			}
		}
		mod := result.Data[0]
		if mod["favoriteCount"] != float64(0) || mod["hasCommentsEnabled"] != false || mod["licenseType"] != "MIT" {
			t.Fatal("observed upstream mod fields missing")
		}
		if mod["featuredProjectTag"] != float64(0) {
			t.Fatal("featuredProjectTag must use the official None enum")
		}
	}
	result := decodeCurseForgeList(t, curseForgeRequest(server, "GET", "/v1/mods/search?gameId=432&modLoaderType=4", ""))
	if len(result.Data) != 1 || result.Data[0]["slug"] != "1" {
		t.Fatal("loader-only search differs from live Core API")
	}
}
