package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"ni-sourcebucket/internal/domain"
)

const curseForgeMinecraftGameID = 432

type curseForgeIDStore interface {
	CurseForgeID(context.Context, string, string) (int64, error)
}

type curseForgePublishedVersions interface {
	ListPublishedVersions(context.Context, string) ([]domain.Version, error)
}

type curseForgePagination struct {
	Index       int `json:"index"`
	PageSize    int `json:"pageSize"`
	ResultCount int `json:"resultCount"`
	TotalCount  int `json:"totalCount"`
}

func curseForgePage(r *http.Request, total int) (int, int, bool) {
	q := r.URL.Query()
	index, pageSize := 0, 50
	var err error
	if q.Has("index") {
		index, err = strconv.Atoi(q.Get("index"))
		if err != nil {
			return 0, 0, false
		}
	}
	if q.Has("pageSize") {
		pageSize, err = strconv.Atoi(q.Get("pageSize"))
		if err != nil {
			return 0, 0, false
		}
	}
	return index, pageSize, index >= 0 && pageSize >= 1 && pageSize <= 50 && index <= 10000-pageSize && total >= 0
}

func curseForgePaginationFor(index, pageSize, total int) curseForgePagination {
	count := 0
	if index < total {
		count = total - index
		if count > pageSize {
			count = pageSize
		}
	}
	return curseForgePagination{Index: index, PageSize: pageSize, ResultCount: count, TotalCount: total}
}

func (s *Server) curseForgeRoute(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	principal, _, ok := s.authorize(w, r, "projects:read", "")
	if !ok {
		return
	}
	if principal.Session {
		fail(w, http.StatusForbidden, "API token required")
		return
	}
	if (path == "/v1/mods" || strings.HasPrefix(path, "/v1/mods/")) && s.repo == nil {
		fail(w, http.StatusServiceUnavailable, "content repository unavailable")
		return
	}

	switch path {
	case "/v1/games":
		if !method(w, r, http.MethodGet) {
			return
		}
		index, size, ok := curseForgePage(r, 1)
		if !ok {
			fail(w, http.StatusBadRequest, "invalid pagination")
			return
		}
		games := []json.RawMessage{}
		if index == 0 {
			games = append(games, curseForgeGame())
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": games, "pagination": curseForgePaginationFor(index, size, 1)})
		return
	case "/v1/games/432":
		if method(w, r, http.MethodGet) {
			success(w, http.StatusOK, curseForgeGame())
		}
		return
	case "/v1/games/432/versions":
		if method(w, r, http.MethodGet) {
			versions, err := curseForgeVersions(false)
			if err != nil {
				respondError(w, err)
				return
			}
			success(w, http.StatusOK, versions)
		}
		return
	case "/v2/games/432/versions":
		if method(w, r, http.MethodGet) {
			versions, err := curseForgeVersions(true)
			if err != nil {
				respondError(w, err)
				return
			}
			success(w, http.StatusOK, versions)
		}
		return
	case "/v1/games/432/version-types":
		if method(w, r, http.MethodGet) {
			types, err := curseForgeVersionTypes()
			if err != nil {
				respondError(w, err)
				return
			}
			success(w, http.StatusOK, types)
		}
		return
	case "/v1/categories":
		s.curseForgeCategories(w, r)
		return
	case "/v1/mods/search":
		s.curseForgeSearch(w, r)
		return
	case "/v1/mods":
		s.curseForgeBulkProjects(w, r)
		return
	case "/v1/mods/files":
		s.curseForgeBulkFiles(w, r)
		return
	}

	if !strings.HasPrefix(path, "/v1/mods/") {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	parts := strings.Split(strings.TrimPrefix(path, "/v1/mods/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	if !method(w, r, http.MethodGet) {
		return
	}
	projects, err := s.repo.ListProjects(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	if len(parts) == 1 {
		s.curseForgeGetProject(w, r, projects, parts[0])
		return
	}
	modID, err := strconv.ParseInt(parts[0], 10, 32)
	if err != nil || modID <= 0 {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	project, ok, err := s.curseForgeFindProject(r.Context(), projects, modID)
	if err != nil {
		respondError(w, err)
		return
	}
	if !ok {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	if _, _, ok := s.authorize(w, r, "projects:read", project.ID); !ok {
		return
	}
	switch {
	case len(parts) == 2 && parts[1] == "description":
		q := r.URL.Query()
		for _, key := range []string{"raw", "stripped", "markup"} {
			if _, err := curseForgeBool(q, key); err != nil {
				fail(w, http.StatusBadRequest, "invalid "+key)
				return
			}
		}
		if q.Get("raw") == "true" || q.Get("stripped") == "true" || q.Get("markup") == "true" {
			success(w, http.StatusOK, project.Description)
		} else {
			success(w, http.StatusOK, curseForgeHTML(project.Description))
		}
	case len(parts) >= 2 && parts[1] == "files":
		s.curseForgeFiles(w, r, parts[2:], project)
	default:
		fail(w, http.StatusNotFound, "not found")
	}
}

func isCurseForgeNamespace(path string) bool {
	return path == "/v1" || strings.HasPrefix(path, "/v1/") || path == "/v2" || strings.HasPrefix(path, "/v2/")
}

func curseForgeCatalogResponse(name string) (json.RawMessage, error) {
	catalog, err := loadCurseForgeCatalog()
	if err != nil {
		return nil, err
	}
	var value json.RawMessage
	switch name {
	case "game":
		value = catalog.Game
	case "categories":
		value, err = json.Marshal(catalog.Categories)
	case "versionTypes":
		value, err = json.Marshal(catalog.VersionTypes)
	case "versionsV1":
		value, err = json.Marshal(catalog.VersionsV1)
	case "versionsV2":
		value, err = json.Marshal(catalog.VersionsV2)
	default:
		err = errors.New("unknown CurseForge catalog")
	}
	if err != nil {
		return nil, fmt.Errorf("read CurseForge catalog: %w", err)
	}
	return value, nil
}

func curseForgeGame() json.RawMessage {
	value, _ := curseForgeCatalogResponse("game")
	return value
}

func curseForgeVersions(v2 bool) (json.RawMessage, error) {
	name := "versionsV1"
	if v2 {
		name = "versionsV2"
	}
	return curseForgeCatalogResponse(name)
}

func curseForgeVersionTypes() (json.RawMessage, error) {
	return curseForgeCatalogResponse("versionTypes")
}

func (s *Server) curseForgeID(ctx context.Context, kind, native string) (int64, error) {
	if s.curseForgeIDs == nil {
		return 0, errors.New("CurseForge compatibility ID store is unavailable")
	}
	return s.curseForgeIDs.CurseForgeID(ctx, kind, native)
}

func curseForgeClass(p domain.Project) int {
	switch strings.ToLower(p.Type) {
	case "plugin", "bukkit-plugin":
		return 5
	case "modpack":
		return 4471
	case "resourcepack", "resource-pack":
		return 12
	case "shader", "shaders":
		return 6552
	case "datapack", "data-pack":
		return 6945
	case "world":
		return 17
	default:
		return 6
	}
}

func (s *Server) curseForgeProject(r *http.Request, project domain.Project) (map[string]any, error) {
	id, err := s.curseForgeID(r.Context(), "project", project.ID)
	if err != nil {
		return nil, err
	}
	class := curseForgeClass(project)
	categories, err := curseForgeCategoriesForProject(project)
	if err != nil {
		return nil, err
	}
	created := time.Unix(project.CreatedAt, 0).UTC().Format(time.RFC3339)
	modified := time.Unix(project.UpdatedAt, 0).UTC().Format(time.RFC3339)
	var logo any
	if project.Icon != "" {
		icon := s.curseForgeLocalURL("/api/v1/projects/" + url.PathEscape(project.ID) + "/icon")
		logo = map[string]any{"id": id, "modId": id, "title": project.Name, "description": "", "thumbnailUrl": icon, "url": icon}
	}
	latest := []map[string]any{}
	indexes := []map[string]any{}
	mainFileID := int64(0)
	released, license := created, ""
	versions, err := s.curseForgeListVersions(r.Context(), project.ID)
	if err != nil && !errors.Is(err, ErrForbidden) {
		return nil, err
	}
	// A projects-only token can discover a project, but never its file metadata.
	for i, version := range versions {
		if i >= 50 {
			break
		}
		file, err := s.curseForgeFile(r, version)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			mainFileID = file["id"].(int64)
			released = file["fileDate"].(string)
			license = version.Metadata.License
		}
		latest = append(latest, file)
		loaders := version.Loaders
		if len(loaders) == 0 {
			loaders = []string{""}
		}
		for _, gameVersion := range curseForgeGameVersions(version.MCVersions) {
			for _, loader := range loaders {
				indexes = append(indexes, map[string]any{
					"gameVersion": gameVersion, "fileId": file["id"], "filename": version.Filename,
					"releaseType":       curseForgeReleaseType(version.Channel),
					"gameVersionTypeId": curseForgeVersionTypeID(gameVersion), "modLoader": curseForgeLoaderID(loader),
				})
			}
		}
	}
	primaryCategoryID := class
	if len(categories) > 0 {
		var primary struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal(categories[0], &primary); err != nil {
			return nil, err
		}
		primaryCategoryID = primary.ID
	}
	return map[string]any{
		"id": id, "gameId": curseForgeMinecraftGameID, "name": project.Name, "slug": project.Slug,
		"links":   map[string]string{"websiteUrl": s.curseForgeLocalURL("/app/projects/" + url.PathEscape(project.ID)), "wikiUrl": "", "issuesUrl": "", "sourceUrl": ""},
		"summary": project.Summary, "status": 4, "downloadCount": project.Downloads,
		"isFeatured": false, "primaryCategoryId": primaryCategoryID, "categories": categories, "classId": class,
		"authors": []any{}, "logo": logo, "screenshots": []any{}, "mainFileId": mainFileID,
		"latestFiles": latest, "latestFilesIndexes": indexes, "latestEarlyAccessFilesIndexes": []any{},
		"dateCreated": created, "dateModified": modified, "dateReleased": released,
		"allowModDistribution": nil, "gamePopularityRank": 0, "isAvailable": true,
		"thumbsUpCount": 0, "favoriteCount": 0, "hasCommentsEnabled": false,
		"licenseType": license, "featuredProjectTag": 0,
	}, nil
}

func curseForgeCategoriesForProject(project domain.Project) ([]json.RawMessage, error) {
	catalog, err := loadCurseForgeCatalog()
	if err != nil {
		return nil, err
	}
	categories := []json.RawMessage{}
	var root json.RawMessage
	for _, category := range catalog.Categories {
		var item struct {
			ID      int  `json:"id"`
			ClassID int  `json:"classId"`
			IsClass bool `json:"isClass"`
		}
		if err := json.Unmarshal(category, &item); err != nil {
			return nil, err
		}
		if item.IsClass && item.ID == curseForgeClass(project) {
			root = category
		}
		if !item.IsClass && item.ClassID == curseForgeClass(project) && curseForgeProjectHasCategory(project, item.ID) {
			categories = append(categories, category)
		}
	}
	if len(categories) == 0 && root != nil {
		categories = append(categories, root)
	}
	return categories, nil
}

func (s *Server) curseForgeFindProject(ctx context.Context, projects []domain.Project, id int64) (domain.Project, bool, error) {
	for _, project := range projects {
		mapped, err := s.curseForgeID(ctx, "project", project.ID)
		if err != nil {
			return domain.Project{}, false, err
		}
		if mapped == id && id > 0 {
			return project, true, nil
		}
	}
	return domain.Project{}, false, nil
}

func (s *Server) curseForgeGetProject(w http.ResponseWriter, r *http.Request, projects []domain.Project, raw string) {
	id, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || id <= 0 {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	project, ok, err := s.curseForgeFindProject(r.Context(), projects, id)
	if err != nil {
		respondError(w, err)
		return
	}
	if !ok {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	if _, _, ok := s.authorize(w, r, "projects:read", project.ID); !ok {
		return
	}
	data, err := s.curseForgeProject(r, project)
	if err != nil {
		respondError(w, err)
		return
	}
	success(w, http.StatusOK, data)
}

func (s *Server) curseForgeCategories(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodGet) {
		return
	}
	q := r.URL.Query()
	gameID, err := strconv.Atoi(q.Get("gameId"))
	if err != nil || gameID != curseForgeMinecraftGameID {
		fail(w, http.StatusBadRequest, "gameId=432 required")
		return
	}
	catalog, err := loadCurseForgeCatalog()
	if err != nil {
		respondError(w, err)
		return
	}
	classID, err := optionalInt(q.Get("classId"))
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid classId")
		return
	}
	classesOnly, err := curseForgeBool(q, "classesOnly")
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid classesOnly")
		return
	}
	categories := []json.RawMessage{}
	for _, raw := range catalog.Categories {
		var item struct {
			ClassID int  `json:"classId"`
			IsClass bool `json:"isClass"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			respondError(w, err)
			return
		}
		if classesOnly && !item.IsClass || classID != 0 && item.ClassID != classID {
			continue
		}
		categories = append(categories, raw)
	}
	success(w, http.StatusOK, categories)
}

func (s *Server) curseForgeSearch(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodGet) {
		return
	}
	q := r.URL.Query()
	gameID, err := strconv.Atoi(q.Get("gameId"))
	if err != nil || gameID != curseForgeMinecraftGameID {
		fail(w, http.StatusBadRequest, "gameId=432 required")
		return
	}
	if !curseForgeSupportedQuery(w, q, "authorId", "primaryAuthorId", "clientCompatible", "PremiumType", "modsSearchEnhancedFeatures") {
		return
	}
	classID, err := optionalInt(q.Get("classId"))
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid classId")
		return
	}
	categoryValues := []string{q.Get("categoryId")}
	if q.Has("categoryIds") {
		var ok bool
		categoryValues, ok = parseCurseForgeList(q.Get("categoryIds"))
		if !ok || len(categoryValues) > 10 {
			fail(w, http.StatusBadRequest, "invalid categoryIds")
			return
		}
	}
	categoryIDs := []int{}
	for _, raw := range categoryValues {
		id, err := optionalInt(raw)
		if err != nil {
			fail(w, http.StatusBadRequest, "invalid categoryId")
			return
		}
		if id != 0 {
			categoryIDs = append(categoryIDs, id)
		}
	}
	filter, err := curseForgeVersionFilter(q, true)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	field := 1
	if q.Has("sortField") {
		field, err = strconv.Atoi(q.Get("sortField"))
		if err != nil || field < 1 || field > 13 {
			fail(w, http.StatusBadRequest, "invalid sortField")
			return
		}
	}
	order := q.Get("sortOrder")
	if order != "" && order != "asc" && order != "desc" {
		fail(w, http.StatusBadRequest, "invalid sortOrder")
		return
	}
	projects, err := s.repo.ListProjects(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	filtered := make([]domain.Project, 0, len(projects))
	for _, project := range projects {
		if value := q.Get("searchFilter"); value != "" && !strings.Contains(strings.ToLower(project.Name+" "+project.Summary+" "+strings.Join(project.Tags, " ")), strings.ToLower(value)) {
			continue
		}
		if value := q.Get("slug"); value != "" && !strings.EqualFold(project.Slug, value) {
			continue
		}
		if classID != 0 && curseForgeClass(project) != classID {
			continue
		}
		categoryMatch := len(categoryIDs) == 0
		for _, id := range categoryIDs {
			categoryMatch = categoryMatch || curseForgeProjectHasCategory(project, id)
		}
		if !categoryMatch {
			continue
		}
		if filter.active() {
			versions, err := s.curseForgeListVersions(r.Context(), project.ID)
			if errors.Is(err, ErrForbidden) {
				continue
			}
			if err != nil {
				respondError(w, err)
				return
			}
			matched := false
			for _, version := range versions {
				matched = matched || filter.matches(version)
			}
			if !matched {
				continue
			}
		}
		filtered = append(filtered, project)
	}
	desc := order == "desc"
	sort.Slice(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		comparison := 0
		switch field {
		case 2, 6:
			comparison = cmp.Compare(a.Downloads, b.Downloads)
		case 3:
			comparison = cmp.Compare(a.UpdatedAt, b.UpdatedAt)
		case 4:
			comparison = strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case 7:
			comparison = cmp.Compare(curseForgeClass(a), curseForgeClass(b))
		case 11:
			comparison = cmp.Compare(a.CreatedAt, b.CreatedAt)
		}
		// Unsupported upstream ranking signals are equal locally. A native-ID
		// tie-breaker keeps equal keys and pagination stable across requests.
		if comparison == 0 {
			return a.ID < b.ID
		}
		if desc {
			return comparison > 0
		}
		return comparison < 0
	})
	index, size, ok := curseForgePage(r, len(filtered))
	if !ok {
		fail(w, http.StatusBadRequest, "invalid pagination")
		return
	}
	start, end := min(index, len(filtered)), min(index+size, len(filtered))
	data := make([]map[string]any, 0, end-start)
	for _, project := range filtered[start:end] {
		item, err := s.curseForgeProject(r, project)
		if err != nil {
			respondError(w, err)
			return
		}
		data = append(data, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "pagination": curseForgePaginationFor(index, size, len(filtered))})
}

func (s *Server) curseForgeBulkProjects(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodPost) {
		return
	}
	var body struct {
		ModIDs       []int32 `json:"modIds"`
		DevModIDs    []int32 `json:"devModIds"`
		FilterPCOnly *bool   `json:"filterPcOnly"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.DevModIDs) > 0 {
		fail(w, http.StatusBadRequest, "devModIds is unsupported")
		return
	}
	if !curseForgeValidIDs(body.ModIDs) {
		fail(w, http.StatusBadRequest, "modIds must contain between 1 and 50 positive int32 IDs")
		return
	}
	projects, err := s.repo.ListProjects(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	byID := make(map[int64]domain.Project, len(projects))
	for _, project := range projects {
		id, err := s.curseForgeID(r.Context(), "project", project.ID)
		if err != nil {
			respondError(w, err)
			return
		}
		byID[id] = project
	}
	data := make([]map[string]any, 0, len(body.ModIDs))
	for _, id := range body.ModIDs {
		project, ok := byID[int64(id)]
		if !ok {
			continue
		}
		item, err := s.curseForgeProject(r, project)
		if err != nil {
			respondError(w, err)
			return
		}
		data = append(data, item)
	}
	success(w, http.StatusOK, data)
}

func (s *Server) curseForgeBulkFiles(w http.ResponseWriter, r *http.Request) {
	if !method(w, r, http.MethodPost) {
		return
	}
	var body struct {
		FileIDs      []int32 `json:"fileIds"`
		SignResponse bool    `json:"signResponse"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.SignResponse {
		fail(w, http.StatusBadRequest, "signResponse is unsupported")
		return
	}
	if !curseForgeValidIDs(body.FileIDs) {
		fail(w, http.StatusBadRequest, "fileIds must contain between 1 and 50 positive int32 IDs")
		return
	}
	projects, err := s.repo.ListProjects(r.Context())
	if err != nil {
		respondError(w, err)
		return
	}
	wanted := make(map[int64]bool, len(body.FileIDs))
	for _, id := range body.FileIDs {
		wanted[int64(id)] = true
	}
	data := make([]map[string]any, 0, len(wanted))
	for _, project := range projects {
		versions, err := s.curseForgeListVersions(r.Context(), project.ID)
		if err != nil {
			if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
				continue
			}
			respondError(w, err)
			return
		}
		for _, version := range versions {
			id, err := s.curseForgeID(r.Context(), "file", version.ID)
			if err != nil {
				respondError(w, err)
				return
			}
			if !wanted[id] {
				continue
			}
			delete(wanted, id)
			item, err := s.curseForgeFile(r, version)
			if err != nil {
				respondError(w, err)
				return
			}
			data = append(data, item)
		}
	}
	success(w, http.StatusOK, data)
}

func curseForgeValidIDs(ids []int32) bool {
	if len(ids) == 0 || len(ids) > 50 {
		return false
	}
	for _, id := range ids {
		if id <= 0 {
			return false
		}
	}
	return true
}

func (s *Server) curseForgeListVersions(ctx context.Context, projectID string) ([]domain.Version, error) {
	published, ok := s.repo.(curseForgePublishedVersions)
	if !ok {
		return nil, errors.New("published version repository is unavailable")
	}
	versions, err := published.ListPublishedVersions(ctx, projectID)
	if err != nil {
		return nil, err
	}
	sort.Slice(versions, func(i, j int) bool {
		if versions[i].CreatedAt == versions[j].CreatedAt {
			return versions[i].ID < versions[j].ID
		}
		return versions[i].CreatedAt > versions[j].CreatedAt
	})
	return versions, nil
}

func (s *Server) curseForgeFiles(w http.ResponseWriter, r *http.Request, parts []string, project domain.Project) {
	if _, _, ok := s.authorize(w, r, "versions:read", project.ID); !ok {
		return
	}
	versions, err := s.curseForgeListVersions(r.Context(), project.ID)
	if err != nil {
		respondError(w, err)
		return
	}
	if len(parts) == 0 {
		q := r.URL.Query()
		if !curseForgeSupportedQuery(w, q, "platformType", "clientCompatible", "olderThanProjectFileId", "gameVersions", "modLoaderTypes") {
			return
		}
		filter, err := curseForgeVersionFilter(q, false)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		releaseTypes := map[int]bool{}
		for _, raw := range q["releaseTypes"] {
			value, err := strconv.Atoi(raw)
			if err != nil || value < 1 || value > 3 {
				fail(w, http.StatusBadRequest, "invalid releaseTypes")
				return
			}
			releaseTypes[value] = true
		}
		filtered := []domain.Version{}
		for _, version := range versions {
			if filter.matches(version) && (len(releaseTypes) == 0 || releaseTypes[curseForgeReleaseType(version.Channel)]) {
				filtered = append(filtered, version)
			}
		}
		index, size, ok := curseForgePage(r, len(filtered))
		if !ok {
			fail(w, http.StatusBadRequest, "invalid pagination")
			return
		}
		start, end := min(index, len(filtered)), min(index+size, len(filtered))
		data := make([]map[string]any, 0, end-start)
		for _, version := range filtered[start:end] {
			item, err := s.curseForgeFile(r, version)
			if err != nil {
				respondError(w, err)
				return
			}
			data = append(data, item)
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": data, "pagination": curseForgePaginationFor(index, size, len(filtered))})
		return
	}
	id, err := strconv.ParseInt(parts[0], 10, 32)
	if err != nil || id <= 0 {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	for _, version := range versions {
		fileID, err := s.curseForgeID(r.Context(), "file", version.ID)
		if err != nil {
			respondError(w, err)
			return
		}
		if fileID != id {
			continue
		}
		if len(parts) == 1 {
			item, err := s.curseForgeFile(r, version)
			if err != nil {
				respondError(w, err)
				return
			}
			success(w, http.StatusOK, item)
			return
		}
		if len(parts) == 2 && parts[1] == "download-url" {
			if _, _, ok := s.authorize(w, r, "download", project.ID); !ok {
				return
			}
			success(w, http.StatusOK, s.curseForgeDownloadURL(version))
			return
		}
		if len(parts) == 2 && parts[1] == "changelog" {
			success(w, http.StatusOK, curseForgeHTML(version.Changelog))
			return
		}
		break
	}
	fail(w, http.StatusNotFound, "not found")
}

// mcVersionToken matches a dotted Minecraft version number such as "1.20.1" or "26.1".
var mcVersionToken = regexp.MustCompile(`\d+(?:\.\d+)+`)

// curseForgeGameVersions renders stored Minecraft compatibility declarations as the
// discrete version tokens CurseForge-compatible clients expect. Ni-SourceBucket keeps
// Maven-style interval declarations (e.g. "[1.20.1,1.21)") verbatim and never expands
// them into a guessed list of every version in between (see domain.NormalizeCompatibility).
// The CurseForge file/version-list protocol, however, has no notion of a range: every
// entry in "gameVersions" must be an exact version string, or clients (including
// HNLLauncher) silently filter the whole interval out and report an unknown version.
// So here we surface only the literal boundary numbers already written in the
// declaration - never a version that was not explicitly stated.
func curseForgeGameVersions(mcVersions []string) []string {
	out := []string{}
	for _, value := range mcVersions {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if !strings.ContainsAny(trimmed, "[](),") {
			if !containsFold(out, trimmed) {
				out = append(out, trimmed)
			}
			continue
		}
		for _, token := range mcVersionToken.FindAllString(trimmed, -1) {
			if !containsFold(out, token) {
				out = append(out, token)
			}
		}
	}
	return out
}

func (s *Server) curseForgeFile(r *http.Request, version domain.Version) (map[string]any, error) {
	id, err := s.curseForgeID(r.Context(), "file", version.ID)
	if err != nil {
		return nil, err
	}
	modID, err := s.curseForgeID(r.Context(), "project", version.ProjectID)
	if err != nil {
		return nil, err
	}
	hashes := []map[string]any{}
	if version.SHA1 != "" {
		hashes = append(hashes, map[string]any{"value": version.SHA1, "algo": 1})
	}
	// CurseForge algo=2 means MD5, not SHA512. Omit hashes we do not store.
	gameVersions := curseForgeGameVersions(version.MCVersions)
	for _, loader := range version.Loaders {
		name := curseForgeLoaderName(loader)
		if name != "" && !containsFold(gameVersions, name) {
			gameVersions = append(gameVersions, name)
		}
	}
	return map[string]any{
		"id": id, "gameId": curseForgeMinecraftGameID, "modId": modID, "isAvailable": true,
		"displayName": version.Name, "fileName": version.Filename, "releaseType": curseForgeReleaseType(version.Channel),
		"fileStatus": 4, "hashes": hashes, "fileDate": time.Unix(version.CreatedAt, 0).UTC().Format(time.RFC3339),
		"fileLength": version.Size, "downloadCount": version.Downloads, "fileSizeOnDisk": version.Size,
		"downloadUrl": s.curseForgeDownloadURL(version), "gameVersions": gameVersions,
		"sortableGameVersions": []any{}, "dependencies": []any{}, "alternateFileId": 0,
		"isServerPack": false, "fileFingerprint": 0, "modules": []any{},
	}, nil
}

func (s *Server) curseForgeLocalURL(path string) string {
	if s.cfg == nil {
		return path
	}
	return strings.TrimRight(s.cfg.Runtime().PublicURL, "/") + path
}

func (s *Server) curseForgeDownloadURL(version domain.Version) string {
	return s.curseForgeLocalURL("/api/v1/versions/" + url.PathEscape(version.ID) + "/download")
}

func curseForgeReleaseType(channel string) int {
	switch strings.ToLower(channel) {
	case "beta":
		return 2
	case "alpha":
		return 3
	default:
		return 1
	}
}

func optionalInt(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value <= 0 {
		return 0, errors.New("invalid integer")
	}
	return int(value), nil
}

func parseCurseForgeList(raw string) ([]string, bool) {
	var values []json.RawMessage
	if err := json.Unmarshal([]byte(raw), &values); err != nil || len(values) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			var number json.Number
			if err := json.Unmarshal(value, &number); err != nil || string(value) == "null" {
				return nil, false
			}
			text = number.String()
		}
		if strings.TrimSpace(text) == "" {
			return nil, false
		}
		out = append(out, text)
	}
	return out, true
}

func hasValues(values []string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func matchesAny(actual, requested []string) bool {
	if !hasValues(requested) {
		return true
	}
	for _, value := range requested {
		if containsFold(actual, value) {
			return true
		}
	}
	return false
}

func containsFold(values []string, target string) bool {
	for _, value := range values {
		if strings.EqualFold(value, target) {
			return true
		}
	}
	return false
}

func curseForgeLoader(raw string) (string, bool) {
	switch raw {
	case "", "0":
		return "", true
	case "1":
		return "forge", true
	case "2":
		return "cauldron", true
	case "3":
		return "liteloader", true
	case "4":
		return "fabric", true
	case "5":
		return "quilt", true
	case "6":
		return "neoforge", true
	default:
		return "", false
	}
}

func curseForgeLoaderID(name string) int {
	for id := 1; id <= 6; id++ {
		loader, _ := curseForgeLoader(strconv.Itoa(id))
		if strings.EqualFold(name, loader) {
			return id
		}
	}
	return 0
}

func curseForgeLoaderName(name string) string {
	return []string{"", "Forge", "Cauldron", "LiteLoader", "Fabric", "Quilt", "NeoForge"}[curseForgeLoaderID(name)]
}

func curseForgeProjectHasCategory(project domain.Project, categoryID int) bool {
	if categoryID == curseForgeClass(project) {
		return true
	}
	catalog, err := loadCurseForgeCatalog()
	if err != nil {
		return false
	}
	for _, raw := range catalog.Categories {
		var item struct {
			ID      int    `json:"id"`
			Name    string `json:"name"`
			Slug    string `json:"slug"`
			ClassID int    `json:"classId"`
		}
		if json.Unmarshal(raw, &item) != nil || item.ID != categoryID || item.ClassID != curseForgeClass(project) {
			continue
		}
		return containsFold(project.Tags, strconv.Itoa(categoryID)) || containsFold(project.Tags, item.Name) || containsFold(project.Tags, item.Slug)
	}
	return false
}

type curseForgeFilter struct {
	versions      []string
	loaders       []string
	versionTypeID int
}

func curseForgeVersionFilter(q url.Values, search bool) (curseForgeFilter, error) {
	filter := curseForgeFilter{versions: []string{q.Get("gameVersion")}, loaders: []string{q.Get("modLoaderType")}}
	for _, item := range []struct {
		key    string
		max    int
		target *[]string
	}{
		{"gameVersions", 4, &filter.versions}, {"modLoaderTypes", 5, &filter.loaders},
	} {
		if !search || !q.Has(item.key) {
			continue
		}
		values, ok := parseCurseForgeList(q.Get(item.key))
		if !ok || len(values) > item.max {
			return filter, fmt.Errorf("invalid %s", item.key)
		}
		*item.target = values
	}
	for i, raw := range filter.loaders {
		loader, ok := curseForgeLoader(raw)
		if !ok {
			return filter, errors.New("invalid modLoaderType")
		}
		filter.loaders[i] = loader
	}
	// The documentation recommends pairing loaders with gameVersion, but the
	// live Core API also accepts a loader-only search.
	var err error
	filter.versionTypeID, err = optionalInt(q.Get("gameVersionTypeId"))
	if err != nil {
		return filter, errors.New("invalid gameVersionTypeId")
	}
	return filter, nil
}

func (filter curseForgeFilter) active() bool {
	return hasValues(filter.versions) || hasValues(filter.loaders) || filter.versionTypeID != 0
}

func (filter curseForgeFilter) matches(version domain.Version) bool {
	if !matchesAny(version.MCVersions, filter.versions) || !matchesAny(version.Loaders, filter.loaders) {
		return false
	}
	if filter.versionTypeID == 0 {
		return true
	}
	for _, name := range append(append([]string{}, version.MCVersions...), version.Loaders...) {
		if curseForgeVersionTypeID(name) == filter.versionTypeID {
			return true
		}
	}
	return false
}

func curseForgeBool(q url.Values, key string) (bool, error) {
	if !q.Has(key) {
		return false, nil
	}
	if q.Get(key) != "true" && q.Get(key) != "false" {
		return false, errors.New("invalid boolean")
	}
	return q.Get(key) == "true", nil
}

func curseForgeSupportedQuery(w http.ResponseWriter, q url.Values, unsupported ...string) bool {
	for _, key := range unsupported {
		if q.Has(key) {
			fail(w, http.StatusBadRequest, "unsupported query parameter: "+key)
			return false
		}
	}
	return true
}

func curseForgeHTML(text string) string {
	if text == "" {
		return ""
	}
	return "<p>" + strings.ReplaceAll(html.EscapeString(strings.ReplaceAll(text, "\r\n", "\n")), "\n", "<br>\n") + "</p>"
}
