package web

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const testIndex = "<!doctype html><html><head></head><body><div id=\"root\"></div><script type=\"module\" src=\"/assets/app-12345678.js\"></script></body></html>"

func testAssets() fstest.MapFS {
	return fstest.MapFS{
		".keep":                   {Data: []byte("not a page")},
		"index.html":              {Data: []byte(testIndex)},
		"assets/app-12345678.js":  {Data: []byte("console.log('embedded');")},
		"assets/app-12345678.css": {Data: []byte("body { color: black; }")},
		"assets/icon.svg":         {Data: []byte("<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>")},
		"assets/module.wasm":      {Data: []byte{0, 97, 115, 109, 1, 0, 0, 0}},
		"docs/readme.txt":         {Data: []byte("a static file")},
		"assets/.env":             {Data: []byte("must not be served")},
		"assets/credentials.pem":  {Data: []byte("must not be served")},
		"assets/app.js.map":       {Data: []byte("must not be served")},
		"src/main.tsx":            {Data: []byte("must not be served")},
		"node_modules/index.js":   {Data: []byte("must not be served")},
	}
}

func perform(h http.Handler, method, target, accept string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	if accept != "" {
		r.Header.Set("Accept", accept)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHTMLNavigationAndStaticRoutes(t *testing.T) {
	h := newHandler(testAssets())
	tests := []struct {
		name, method, target, accept string
		status                       int
		isIndex                      bool
	}{
		{"root", "GET", "/", "", 200, true},
		{"explicit index", "GET", "/index.html", "", 200, true},
		{"SPA route", "GET", "/projects/abc", "text/html", 200, true},
		{"trailing slash navigation", "GET", "/projects/abc/", "text/html", 200, true},
		{"HTML with quality", "GET", "/settings", "application/json;q=0.5, text/html;q=0.8", 200, true},
		{"HTML disabled", "GET", "/settings", "text/html;q=0, */*;q=1", 404, false},
		{"invalid quality", "GET", "/settings", "text/html;q=invalid", 404, false},
		{"quality too large", "GET", "/settings", "text/html;q=2", 404, false},
		{"no accept", "GET", "/settings", "", 404, false},
		{"wildcard is not navigation", "GET", "/settings", "*/*", 404, false},
		{"JSON is not navigation", "GET", "/settings", "application/json", 404, false},
		{"unknown API", "GET", "/api/v1/missing", "text/html", 404, false},
		{"API root", "GET", "/api", "text/html", 404, false},
		{"API case variant", "GET", "/API/v1/missing", "text/html", 404, false},
		{"health route", "GET", "/healthz", "text/html", 404, false},
		{"metrics route", "GET", "/metrics", "text/html", 404, false},
		{"unknown API write", "POST", "/api/v1/missing", "text/html", 404, false},
		{"static JS", "GET", "/assets/app-12345678.js", "text/html", 200, false},
		{"static CSS", "GET", "/assets/app-12345678.css", "", 200, false},
		{"missing JS", "GET", "/assets/missing.js", "text/html", 404, false},
		{"missing CSS", "GET", "/assets/missing.css", "text/html", 404, false},
		{"missing root asset", "GET", "/favicon.ico", "text/html", 404, false},
		{"missing static extensionless", "GET", "/assets/missing", "text/html", 404, false},
		{"assets directory", "GET", "/assets", "text/html", 404, false},
		{"assets directory slash", "GET", "/assets/", "text/html", 404, false},
		{"directory not browsable", "GET", "/docs/", "text/html", 404, false},
		{"file with extra slash", "GET", "/assets/app-12345678.js/", "text/html", 404, false},
		{"placeholder hidden", "GET", "/.keep", "text/html", 404, false},
		{"dotfile hidden", "GET", "/assets/.env", "text/html", 404, false},
		{"vault hidden", "GET", "/.vault_keys", "text/html", 404, false},
		{"key hidden", "GET", "/assets/credentials.pem", "text/html", 404, false},
		{"source map hidden", "GET", "/assets/app.js.map", "text/html", 404, false},
		{"sources hidden", "GET", "/src/main.tsx", "text/html", 404, false},
		{"dependencies hidden", "GET", "/node_modules/index.js", "text/html", 404, false},
		{"POST forbidden", "POST", "/", "text/html", 405, false},
		{"DELETE forbidden", "DELETE", "/assets/app-12345678.js", "", 405, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := perform(h, tt.method, tt.target, tt.accept)
			if w.Code != tt.status {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.status, w.Body.String())
			}
			if (w.Body.String() == testIndex) != tt.isIndex {
				t.Fatalf("index response = %v, want %v", w.Body.String() == testIndex, tt.isIndex)
			}
			if tt.status == 405 && w.Header().Get("Allow") != "GET, HEAD" {
				t.Fatal("missing method allowlist")
			}
			if tt.status != 200 && !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
				t.Fatal("failure was not an honest non-HTML response")
			}
			if w.Header().Get("Location") != "" {
				t.Fatal("unexpected directory or path redirect")
			}
			assertHeaders(t, w)
		})
	}
}

func TestFetchDoesNotUseSPAFallback(t *testing.T) {
	h := newHandler(testAssets())
	for _, headers := range []map[string]string{
		{"Sec-Fetch-Dest": "empty"},
		{"Sec-Fetch-Dest": "script"},
		{"Sec-Fetch-Mode": "cors"},
	} {
		r := httptest.NewRequest("GET", "/projects/abc", nil)
		r.Header.Set("Accept", "text/html")
		for key, value := range headers {
			r.Header.Set(key, value)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("fetch got SPA response with headers %v", headers)
		}
	}
	r := httptest.NewRequest("GET", "/projects/abc", nil)
	r.Header.Set("Accept", "text/html")
	r.Header.Set("Sec-Fetch-Dest", "document")
	r.Header.Set("Sec-Fetch-Mode", "navigate")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Body.String() != testIndex {
		t.Fatal("actual browser navigation did not get the SPA")
	}
}

func TestTraversalRejectedBeforeFallback(t *testing.T) {
	h := newHandler(testAssets())
	for _, target := range []string{
		"/../index.html", "/assets/../index.html", "/./index.html",
		"/%2e%2e/index.html", "/assets/%2e%2e/index.html",
		"/%252e%252e/index.html", "/assets%5c..%5cindex.html",
		"//projects/abc", "/projects//abc", "/assets/%00.js",
	} {
		t.Run(target, func(t *testing.T) {
			w := perform(h, "GET", target, "text/html")
			if w.Code != http.StatusBadRequest {
				t.Fatalf("path returned %d, want 400: %s", w.Code, w.Body.String())
			}
			assertHeaders(t, w)
		})
	}
	for _, u := range []*url.URL{
		nil,
		{Path: "index.html"},
		{Path: "/assets/..\\index.html"},
		{Path: "/assets/\x7f.js"},
		{Path: "/index.html", RawPath: "/%zz"},
		{Path: "/index.html", RawPath: "/projects"},
	} {
		r := &http.Request{Method: "GET", URL: u, Header: http.Header{"Accept": {"text/html"}}}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatal("malformed request did not fail closed")
		}
	}
}

func TestAssetsHavePortableMIMETypesAndHEAD(t *testing.T) {
	h := newHandler(testAssets())
	for _, tc := range []struct{ target, contentType string }{
		{"/assets/app-12345678.js", "text/javascript; charset=utf-8"},
		{"/assets/app-12345678.css", "text/css; charset=utf-8"},
		{"/assets/icon.svg", "image/svg+xml"},
		{"/assets/module.wasm", "application/wasm"},
		{"/index.html", "text/html; charset=utf-8"},
	} {
		get := perform(h, "GET", tc.target, "")
		head := perform(h, "HEAD", tc.target, "")
		if get.Code != 200 || head.Code != 200 || get.Header().Get("Content-Type") != tc.contentType || head.Header().Get("Content-Type") != tc.contentType {
			t.Fatalf("wrong status or MIME for %s: GET %d %q, HEAD %d %q", tc.target, get.Code, get.Header().Get("Content-Type"), head.Code, head.Header().Get("Content-Type"))
		}
		if head.Body.Len() != 0 || head.Header().Get("Content-Length") != strconv.Itoa(get.Body.Len()) {
			t.Fatalf("HEAD body/size mismatch for %s", tc.target)
		}
		assertHeaders(t, head)
	}
	for _, target := range []string{"/projects/abc", "/api/missing", "/assets/missing.css", "/assets/"} {
		w := perform(h, "HEAD", target, "text/html")
		if w.Body.Len() != 0 {
			t.Fatalf("HEAD unexpectedly returned body for %s", target)
		}
	}
	r := httptest.NewRequest("GET", "/assets/app-12345678.js", nil)
	r.Header.Set("Range", "bytes=0-6")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 206 || w.Body.String() != "console" || w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Fatal("static range support or MIME was broken")
	}
}

func TestUnbuiltCheckoutReturnsClear503(t *testing.T) {
	for _, files := range []fs.FS{nil, fstest.MapFS{".keep": {Data: []byte("placeholder")}}, fstest.MapFS{"index.html": {Data: []byte{}}}} {
		h := newHandler(files)
		for _, target := range []string{"/", "/index.html", "/projects/abc"} {
			for _, method := range []string{"GET", "HEAD"} {
				w := perform(h, method, target, "text/html")
				if w.Code != 503 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
					t.Fatalf("unbuilt frontend %s %s returned %d", method, target, w.Code)
				}
				if method == "GET" && !strings.Contains(w.Body.String(), "scripts/build") {
					t.Fatal("503 does not explain how to build the UI")
				}
				if method == "HEAD" && w.Body.Len() != 0 {
					t.Fatal("503 HEAD has a body")
				}
				assertHeaders(t, w)
			}
		}
		if perform(h, "GET", "/api/v1/missing", "text/html").Code != 404 {
			t.Fatal("missing UI disguised unknown API")
		}
	}
}

type unreadableFS struct{ fstest.MapFS }

func (f unreadableFS) Open(name string) (fs.File, error) {
	if name == "assets/broken.js" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return f.MapFS.Open(name)
}

func TestReadFailureIsNotSPAFallback(t *testing.T) {
	w := perform(newHandler(unreadableFS{testAssets()}), "GET", "/assets/broken.js", "text/html")
	if w.Code != 500 || w.Body.String() == testIndex {
		t.Fatal("read error incorrectly became a successful page")
	}
}

func TestUnavailableUIStillDoesNotDisguiseMissingAssets(t *testing.T) {
	for _, files := range []fs.FS{nil, fstest.MapFS{".keep": {Data: []byte("placeholder")}}} {
		for _, target := range []string{"/assets/missing.js", "/assets/missing", "/favicon.ico", "/index.html/"} {
			if w := perform(newHandler(files), "GET", target, "text/html"); w.Code != 404 {
				t.Fatalf("unbuilt UI disguised missing asset %s with %d", target, w.Code)
			}
		}
	}
}

func TestActualBuiltIndexAssetsAreServed(t *testing.T) {
	index, err := fs.ReadFile(embeddedFiles, "dist/index.html")
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("source checkout intentionally has no production frontend")
	}
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(index), "/src/main.tsx") {
		t.Fatal("source index was embedded instead of the production build")
	}
	h := Handler()
	assets := regexp.MustCompile(`(?:src|href)="(/assets/[^"?#]+)"`).FindAllSubmatch(index, -1)
	if len(assets) < 2 {
		t.Fatal("production index lacks compiled JS/CSS references")
	}
	foundJS, foundCSS := false, false
	for _, match := range assets {
		target := string(match[1])
		w := perform(h, "GET", target, "*/*")
		if w.Code != 200 || w.Body.Len() == 0 || w.Body.String() == string(index) {
			t.Fatalf("actual embedded asset unavailable: %s (%d)", target, w.Code)
		}
		if strings.HasSuffix(target, ".js") {
			foundJS = true
			if w.Header().Get("Content-Type") != "text/javascript; charset=utf-8" {
				t.Fatal("actual production JavaScript has the wrong MIME")
			}
		}
		if strings.HasSuffix(target, ".css") {
			foundCSS = true
			if w.Header().Get("Content-Type") != "text/css; charset=utf-8" {
				t.Fatal("actual production CSS has the wrong MIME")
			}
		}
		assertHeaders(t, w)
	}
	if !foundJS || !foundCSS {
		t.Fatal("actual frontend lacks either a compiled JS or CSS asset")
	}
}

func TestExportedHandlerEmbedsOnlyDist(t *testing.T) {
	if err := fs.WalkDir(embeddedFiles, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name != "." && name != "dist" && !strings.HasPrefix(name, "dist/") {
			t.Errorf("embedded file outside dist: %s", name)
		}
		if name != "." && name != "dist" && name != "dist/.keep" && hiddenResource(strings.TrimPrefix(name, "dist/")) {
			t.Errorf("sensitive/source path embedded: %s", name)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(embeddedFiles, "dist/.keep"); err != nil {
		t.Fatal("build removed the tracked .keep placeholder:", err)
	}
	index, err := fs.ReadFile(embeddedFiles, "dist/index.html")
	w := perform(Handler(), "GET", "/", "text/html")
	if errors.Is(err, fs.ErrNotExist) || len(index) == 0 {
		if w.Code != 503 {
			t.Fatal("source checkout must return 503, not a fake UI")
		}
	} else if err != nil {
		t.Fatal(err)
	} else if w.Code != 200 || w.Body.String() != string(index) {
		t.Fatal("exported Handler does not serve actual embedded production index")
	}
	if perform(Handler(), "GET", "/.keep", "text/html").Code != 404 {
		t.Fatal("placeholder was publicly served")
	}
}

func assertHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("missing browser security headers")
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || !strings.Contains(csp, "object-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatal("missing restrictive CSP")
	}
	if w.Code >= 400 && w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("failure response is cacheable")
	}
}
