package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ni-sourcebucket/internal/config"
	"ni-sourcebucket/internal/security"
	"ni-sourcebucket/internal/server"
	"ni-sourcebucket/web"
)

const testPassword = "correct-wiring-password"

func wiringConfig(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	return &config.Config{
		Host: "127.0.0.1", Port: 8480, PublicURL: "https://bucket.example",
		DataDir: dir, DBPath: filepath.Join(dir, "sourcebucket.db"),
		StorageDir: filepath.Join(dir, "blobs"), MaxUploadBytes: 1 << 20,
		MasterKey: bytes.Repeat([]byte{1}, 32), SigningSecret: bytes.Repeat([]byte{2}, 32),
		SetupToken: "nsb-setup-wiring-token-with-sufficient-entropy", GeneratedBoot: true,
		DefaultStorage: "local", TrustedProxies: []string{"127.0.0.1/32"},
		GitHubAuthMode: "none", GitHubBranch: "main",
	}
}

func wiringApp(t *testing.T, cfg *config.Config) *application {
	t.Helper()
	app, err := newApplication(context.Background(), cfg, web.Handler())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.db.Close(); err != nil {
			t.Error(err)
		}
	})
	return app
}

func wiringRequest(app *application, method, path, body string, cookie *http.Cookie, csrf string, headers map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:4321"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", app.cfg.Runtime().PublicURL)
	if cookie != nil {
		r.AddCookie(cookie)
		r.Header.Set("X-CSRF-Token", csrf)
	}
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	app.handler.ServeHTTP(w, r)
	return w
}

func loginWiring(t *testing.T, app *application) (*http.Cookie, string) {
	t.Helper()
	w := wiringRequest(app, "POST", "/api/v1/auth/login", `{"username":"admin","password":"`+testPassword+`"}`, nil, "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	var response struct {
		Data struct {
			CSRF string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || response.Data.CSRF == "" {
		t.Fatal("session or CSRF adapter was not wired")
	}
	return cookies[0], response.Data.CSRF
}

func clearBootEnvironment(t *testing.T) {
	t.Helper()
	for _, assignment := range os.Environ() {
		key, _, _ := strings.Cut(assignment, "=")
		if strings.HasPrefix(key, "NSB_") {
			// Register restoration, then unset so the test dotenv is not shadowed.
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func writeBootConfig(t *testing.T, path string, port int) {
	t.Helper()
	dir := filepath.Dir(path)
	if err := config.WriteDotEnvUpdates(path, map[string]string{
		"NSB_DATA_DIR": filepath.Join(dir, "data"), "NSB_PORT": strconv.Itoa(port),
		"NSB_HOST": "127.0.0.1", "NSB_PUBLIC_URL": "http://127.0.0.1:" + strconv.Itoa(port),
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConfigFlagEnvironmentAndPersistentKeys(t *testing.T) {
	clearBootEnvironment(t)
	dir := t.TempDir()
	first, second := filepath.Join(dir, "first.env"), filepath.Join(dir, "second.env")
	writeBootConfig(t, first, 18480)
	writeBootConfig(t, second, 18481)
	t.Setenv("NSB_CONFIG", first)
	cfg, err := loadConfig(nil, io.Discard)
	if err != nil || cfg.EnvFilePath != first || cfg.Port != 18480 {
		t.Fatalf("config environment: %v, %v", cfg, err)
	}
	if !cfg.GeneratedBoot || len(cfg.SetupToken) < 20 {
		t.Fatal("missing setup nonce did not generate a service-compatible token")
	}
	again, err := loadConfig(nil, io.Discard)
	if err != nil || !bytes.Equal(cfg.MasterKey, again.MasterKey) || !bytes.Equal(cfg.SigningSecret, again.SigningSecret) {
		t.Fatal("vault keys did not survive config reload", err)
	}
	cfg, err = loadConfig([]string{"-config", second}, io.Discard)
	if err != nil || cfg.EnvFilePath != second || cfg.Port != 18481 {
		t.Fatal("flag must override NSB_CONFIG", err)
	}
	t.Setenv("NSB_PORT", "18482")
	cfg, err = loadConfig([]string{"-config", second}, io.Discard)
	if err != nil || cfg.Port != 18482 {
		t.Fatal("process env must override dotenv", err)
	}
	for _, args := range [][]string{{"unexpected"}, {"-not-a-flag"}} {
		if _, err := loadConfig(args, io.Discard); err == nil {
			t.Fatal("invalid CLI arguments accepted")
		}
	}
	if err := run(context.Background(), []string{"-help"}, io.Discard, io.Discard); err != nil {
		t.Fatal("help should exit successfully", err)
	}
}

func TestBootstrapTokenOnlyInStartupLogAndConsumedByService(t *testing.T) {
	cfg := wiringConfig(t)
	app := wiringApp(t, cfg)
	var output bytes.Buffer
	app.announce(log.New(&output, "", 0), "127.0.0.1:8480")
	if strings.Count(output.String(), cfg.SetupToken) != 1 {
		t.Fatal("generated setup token must appear once in startup output")
	}
	status := wiringRequest(app, "GET", "/api/v1/bootstrap/status", "", nil, "", nil)
	if status.Code != 200 || strings.Contains(status.Body.String(), cfg.SetupToken) {
		t.Fatal("status exposed setup token or setup service unavailable")
	}
	bad := wiringRequest(app, "POST", "/api/v1/bootstrap", `{"setup_token":"wrong","username":"admin","password":"`+testPassword+`"}`, nil, "", nil)
	if bad.Code != 401 {
		t.Fatalf("wrong setup token accepted: %d", bad.Code)
	}
	boot := wiringRequest(app, "POST", "/api/v1/bootstrap", `{"setup_token":"`+cfg.SetupToken+`","username":"admin","password":"`+testPassword+`"}`, nil, "", nil)
	if boot.Code != 201 || strings.Contains(boot.Body.String(), cfg.SetupToken) {
		t.Fatalf("generated token not accepted safely: %d %s", boot.Code, boot.Body.String())
	}
	cookie, csrf := loginWiring(t, app)
	for _, path := range []string{"/api/v1/projects", "/api/v1/tokens", "/api/v1/settings/runtime"} {
		w := wiringRequest(app, "GET", path, "", cookie, csrf, nil)
		if w.Code != 200 {
			t.Fatalf("missing adapter for %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if err := app.db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := wiringApp(t, cfg)
	output.Reset()
	restarted.announce(log.New(&output, "", 0), "127.0.0.1:8480")
	if strings.Contains(output.String(), cfg.SetupToken) {
		t.Fatal("initialized restart printed a setup token")
	}
	cfg.GeneratedBoot = false
	app.announce(log.New(&output, "", 0), "127.0.0.1:8480")
	if strings.Contains(output.String(), cfg.SetupToken) {
		t.Fatal("operator supplied setup token must not be logged")
	}
}

func TestHeadlessSettingsRestoreCredentialsAndLiveBoundary(t *testing.T) {
	cfg := wiringConfig(t)
	cfg.InitAdminUser, cfg.InitAdminPass = "admin", testPassword
	cfg.GitHubAuthMode, cfg.GitHubToken, cfg.GitHubRepo = "pat", "old-boot-pat", "owner/private"
	app := wiringApp(t, cfg)
	if app.setupRequired || app.storage.GitHub().Token != "old-boot-pat" {
		t.Fatal("headless admin or boot credentials were not initialized")
	}
	cookie, csrf := loginWiring(t, app)
	for _, path := range []string{"/api/v1/settings/runtime", "/api/v1/settings/github"} {
		w := wiringRequest(app, "GET", path, "", nil, "", nil)
		if w.Code != 401 {
			t.Fatalf("anonymous management %s: %d", path, w.Code)
		}
	}
	badCSRF := wiringRequest(app, "PUT", "/api/v1/settings/github", `{"auth_mode":"none"}`, cookie, "wrong", nil)
	if badCSRF.Code != 403 || app.storage.GitHub().Token != "old-boot-pat" {
		t.Fatal("settings bridge bypassed server CSRF")
	}
	rotated := wiringRequest(app, "PUT", "/api/v1/settings/github", `{"auth_mode":"pat","token":"rotated-pat","repo":"owner/rotated","branch":"release"}`, cookie, csrf, nil)
	if rotated.Code != 200 || strings.Contains(rotated.Body.String(), "rotated-pat") || app.storage.GitHub().Token != "rotated-pat" {
		t.Fatalf("credential rotation wiring: %d %s", rotated.Code, rotated.Body.String())
	}
	omitted := wiringRequest(app, "PUT", "/api/v1/settings/github", `{"auth_mode":"pat","repo":"owner/preserved","branch":"main"}`, cookie, csrf, nil)
	if omitted.Code != 200 || app.storage.GitHub().Token != "rotated-pat" {
		t.Fatal("omitted GitHub secret was lost", omitted.Code)
	}
	status := wiringRequest(app, "GET", "/api/v1/settings/github", "", cookie, csrf, nil)
	if status.Code != 200 || strings.Contains(status.Body.String(), "rotated-pat") || !strings.Contains(status.Body.String(), `"token_configured":true`) {
		t.Fatal("GitHub status must be redacted with configured state")
	}
	var ciphertext []byte
	if err := app.db.DB().QueryRow("SELECT value FROM settings WHERE key='github'").Scan(&ciphertext); err != nil || bytes.Contains(ciphertext, []byte("rotated-pat")) {
		t.Fatal("GitHub credentials were not encrypted", err)
	}
	updated := cfg.Runtime()
	updated.CFRequireTunnel = true
	body, _ := json.Marshal(updated)
	w := wiringRequest(app, "PUT", "/api/v1/settings/runtime", string(body), cookie, csrf, nil)
	if w.Code != 200 {
		t.Fatalf("runtime management seam: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/healthz", "/", "/api/v1/bootstrap/status"} {
		denied := wiringRequest(app, "GET", path, "", nil, "", nil)
		if denied.Code != 403 {
			t.Fatalf("live boundary missed %s: %d", path, denied.Code)
		}
	}
	forwarded := map[string]string{"CF-Connecting-IP": "198.51.100.7"}
	if w := wiringRequest(app, "GET", "/healthz", "", nil, "", forwarded); w.Code != 200 {
		t.Fatal("trusted ingress was not wired", w.Code)
	}
	if err := app.db.Close(); err != nil {
		t.Fatal(err)
	}
	// Deliberately leave the old env PAT and relaxed runtime in the next Config.
	cfg.ApplyRuntime(config.Runtime{PublicURL: "https://bucket.example", DefaultStorage: "local", TrustedProxies: []string{"127.0.0.1/32"}})
	restarted := wiringApp(t, cfg)
	if restarted.storage.GitHub().Token != "rotated-pat" || restarted.storage.GitHub().Repo != "owner/preserved" || !cfg.Runtime().CFRequireTunnel {
		t.Fatal("startup reverted persisted settings to stale env values")
	}
	cookie, csrf = loginWiringThroughProxy(t, restarted, forwarded)
	disconnect := wiringRequest(restarted, "PUT", "/api/v1/settings/github", `{"auth_mode":"none"}`, cookie, csrf, forwarded)
	if disconnect.Code != 200 {
		t.Fatal("disconnect failed", disconnect.Code)
	}
	if err := restarted.db.Close(); err != nil {
		t.Fatal(err)
	}
	final := wiringApp(t, cfg)
	if final.storage.GitHub().AuthMode != "none" || final.storage.GitHub().Token != "" {
		t.Fatal("restart resurrected explicitly disconnected boot credentials")
	}
}

func loginWiringThroughProxy(t *testing.T, app *application, headers map[string]string) (*http.Cookie, string) {
	t.Helper()
	w := wiringRequest(app, "POST", "/api/v1/auth/login", `{"username":"admin","password":"`+testPassword+`"}`, nil, "", headers)
	if w.Code != 200 {
		t.Fatal("proxied login failed", w.Code)
	}
	var response struct {
		Data struct {
			CSRF string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return w.Result().Cookies()[0], response.Data.CSRF
}

func TestGitHubAppImportPathAndEncryptedRestart(t *testing.T) {
	cfg := wiringConfig(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	privateKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	cfg.GitHubAuthMode, cfg.GitHubAppID, cfg.GitHubInstallationID = "app", "123", "456"
	cfg.GitHubRepo, cfg.GitHubAppPrivateKeyPath = "owner/private", filepath.Join(cfg.DataDir, "github.pem")
	if err := os.WriteFile(cfg.GitHubAppPrivateKeyPath, privateKey, 0600); err != nil {
		t.Fatal(err)
	}
	app := wiringApp(t, cfg)
	if got := app.storage.GitHub(); got.AuthMode != "app" || got.InstallationID != "456" || got.PrivateKey != string(privateKey) {
		t.Fatal("App installation/key path was not imported")
	}
	if err := app.db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cfg.GitHubAppPrivateKeyPath); err != nil {
		t.Fatal(err)
	}
	restarted := wiringApp(t, cfg)
	if restarted.storage.GitHub().PrivateKey != string(privateKey) {
		t.Fatal("App key did not restore from encrypted DB without import file")
	}
}

func TestRouteDispatchDoesNotMaskAPIOrMalformedPaths(t *testing.T) {
	cfg := wiringConfig(t)
	cfg.InitAdminUser, cfg.InitAdminPass = "admin", testPassword
	app := wiringApp(t, cfg)
	cookie, csrf := loginWiring(t, app)
	for _, path := range []string{"/api", "/api/v1/missing", "/api/v1/settings/missing", "/healthz/extra", "/readyz", "/metrics", "/API/v1/missing"} {
		w := wiringRequest(app, "GET", path, "", cookie, csrf, map[string]string{"Accept": "text/html"})
		if w.Code != 404 || strings.Contains(w.Header().Get("Content-Type"), "text/html") {
			t.Fatalf("reserved path entered SPA: %s, %d", path, w.Code)
		}
	}
	for _, path := range []string{"//api/v1/auth/me", "/settings/../api/v1/auth/me", "/settings%2f../api/v1/auth/me", "/%252e%252e/api", "/settings\\api"} {
		w := wiringRequest(app, "GET", path, "", nil, "", map[string]string{"Accept": "text/html"})
		if w.Code != 400 {
			t.Fatalf("ambiguous path was cleaned or rendered: %s, %d", path, w.Code)
		}
	}
	for _, method := range []string{"GET", "HEAD"} {
		for _, path := range []string{"/", "/settings"} {
			w := wiringRequest(app, method, path, "", nil, "", map[string]string{"Accept": "text/html"})
			if w.Code != 200 && w.Code != 503 {
				t.Fatalf("embedded UI not reached: %s %s, %d", method, path, w.Code)
			}
			if method == "HEAD" && w.Body.Len() != 0 {
				t.Fatal("HEAD UI returned a body")
			}
		}
	}
	request := httptest.NewRequest("GET", "http://other-host.invalid/api/v1/auth/me", nil)
	request.RemoteAddr = "127.0.0.1:4321"
	request.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	app.handler.ServeHTTP(w, request)
	if w.Code != 401 {
		t.Fatal("Host changed API dispatch", w.Code)
	}
	for _, path := range []string{"/settings", "/missing.js", "/.env", "/data/sourcebucket.db"} {
		w := wiringRequest(app, "GET", path, "", nil, "", nil)
		if w.Code != 404 {
			t.Fatalf("non-navigation/secret path served: %s, %d", path, w.Code)
		}
	}
}

func TestBoundaryIdentityReachesManagementAuditAndRejectsAPIKey(t *testing.T) {
	cfg := wiringConfig(t)
	cfg.InitAdminUser, cfg.InitAdminPass = "admin", testPassword
	app := wiringApp(t, cfg)
	cookie, csrf := loginWiring(t, app)
	body, _ := json.Marshal(cfg.Runtime())
	w := wiringRequest(app, "PUT", "/api/v1/settings/runtime", string(body), cookie, csrf, map[string]string{"CF-Connecting-IP": "198.51.100.8"})
	if w.Code != 200 {
		t.Fatal("settings save failed", w.Code)
	}
	var ip string
	if err := app.db.DB().QueryRow("SELECT ip FROM audits WHERE action='settings.runtime' ORDER BY id DESC LIMIT 1").Scan(&ip); err != nil || ip != "198.51.100.8" {
		t.Fatal("Boundary ClientIP was not passed into the service actor", ip, err)
	}
	actor, err := app.security.Authenticate(context.Background(), cookie.Value, security.AuthSession, "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	_, raw, err := app.security.CreateToken(context.Background(), actor, security.TokenInput{
		Name: "read-only", Actions: []string{security.ActionProjectsRead}, ProjectIDs: []string{"*"}, RateLimit: 60, ExpiresAt: time.Now().Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	denied := wiringRequest(app, "GET", "/api/v1/settings/github", "", cookie, csrf, map[string]string{"Authorization": "Bearer " + raw})
	if denied.Code != 403 {
		t.Fatal("valid session cookie elevated bearer token into management", denied.Code)
	}
	bridge := settingsBridge{service: app.security}
	if _, err := bridge.GitHub(context.Background()); !errors.Is(err, server.ErrUnauthorized) {
		t.Fatal("trusted getter was reachable without authenticated bridge context")
	}
}

func TestRunShutdownAndListenFailureCloseDatabase(t *testing.T) {
	clearBootEnvironment(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	path := filepath.Join(t.TempDir(), "run.env")
	writeBootConfig(t, path, port)
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), []string{"-config", path}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatal("occupied listener was not fatal", err)
	}
	if stdout.Len() != 0 {
		t.Fatal("listen failure printed bootstrap credentials")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := run(ctx, []string{"-config", path}, &stdout, &stderr); err == nil || !errors.Is(err, context.Canceled) {
		t.Fatal("canceled startup should fail before serving", err)
	}
	// A new application on the same file must remain usable after both failures.
	cfg, err := loadConfig([]string{"-config", path}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	app := wiringApp(t, cfg)
	live, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	liveCtx, stop := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() { finished <- server.Run(liveCtx, live, app.handler, server.DefaultHTTPConfig()) }()
	response, err := http.Get("http://" + live.Addr().String() + "/healthz")
	if err != nil {
		stop()
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal("live wiring health unavailable", response.StatusCode)
	}
	stop()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal("graceful shutdown failed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("graceful shutdown stalled")
	}
}

func TestSettingsBridgeSanitizesUnexpectedErrors(t *testing.T) {
	if serviceError(nil) != nil || !errors.Is(serviceError(security.ErrForbidden), server.ErrForbidden) {
		t.Fatal("service error contract changed")
	}
	if got := serviceError(errors.New("sqlite private credentials")); got == nil || strings.Contains(got.Error(), "sqlite") {
		t.Fatal("database details escaped bridge")
	}
}
