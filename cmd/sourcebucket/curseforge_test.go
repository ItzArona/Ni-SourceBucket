package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/security"
)

func TestCurseForgeProductionWiringAndRestart(t *testing.T) {
	cfg := wiringConfig(t)
	cfg.InitAdminUser, cfg.InitAdminPass = "admin", testPassword
	app := wiringApp(t, cfg)
	cookie, _ := loginWiring(t, app)
	ctx := context.Background()
	actor, err := app.security.Authenticate(ctx, cookie.Value, security.AuthSession, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	project, err := app.security.CreateProject(ctx, actor, domain.Project{Slug: "cf-live", Name: "CF Live", Type: "datapack"})
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := app.security.CreateToken(ctx, actor, security.TokenInput{Name: "cf", Actions: []string{security.ActionProjectsRead, security.ActionVersionsRead}, ProjectIDs: []string{project.ID}, RateLimit: 100, ExpiresAt: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"x-api-key": key, "Accept": "text/html"}
	for _, path := range []string{"/v1/games", "/v2/games/432/versions", "/v1/mods/search?gameId=432"} {
		w := wiringRequest(app, "GET", path, "", nil, "", headers)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("compatibility entered SPA: %s %d", path, w.Code)
		}
	}
	response := wiringRequest(app, "GET", "/v1/mods/search?gameId=432", "", nil, "", headers)
	var result struct {
		Data []struct {
			ID      int64 `json:"id"`
			ClassID int   `json:"classId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Data) != 1 || result.Data[0].ID <= 0 || result.Data[0].ClassID != 6945 {
		t.Fatal("stable ID store or datapack mapping not wired")
	}
	id := result.Data[0].ID
	for _, path := range []string{"/v1/missing", "/v2/missing", "/V1/games", "/V2/games"} {
		w := wiringRequest(app, "GET", path, "", nil, "", headers)
		if w.Code != 404 || strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("unknown namespace entered SPA: %s %d", path, w.Code)
		}
	}
	if err := app.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := wiringApp(t, cfg)
	w := wiringRequest(restarted, "GET", "/v1/mods/"+strconv.FormatInt(id, 10), "", nil, "", headers)
	if w.Code != 200 {
		t.Fatal("compatibility ID lost on restart", w.Code)
	}
}

func TestCurseForgeDispatchReservesVersionNamespaces(t *testing.T) {
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("version namespace reached SPA")
		w.WriteHeader(500)
	})
	handler := routeHandler(api, ui)
	for _, path := range []string{"/v1", "/v2", "/v1/games", "/v2/games/432/versions"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 204 {
			t.Fatal(path, w.Code)
		}
	}
}
