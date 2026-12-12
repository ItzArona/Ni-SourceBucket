// Package web serves only the compiled, embedded management UI.
package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

// all: keeps dist/.keep embeddable in a source checkout without built assets.
// No source, node_modules, or runtime directories outside dist are embedded.
//
//go:embed all:dist
var embeddedFiles embed.FS

// Handler returns a read-only handler for the embedded UI. Build the frontend
// before compiling the binary; a checkout with only .keep returns an honest 503.
func Handler() http.Handler {
	dist, err := fs.Sub(embeddedFiles, "dist")
	if err != nil {
		return newHandler(nil)
	}
	return newHandler(dist)
}

type assetHandler struct {
	files fs.FS
	index []byte
}

func newHandler(files fs.FS) http.Handler {
	h := &assetHandler{files: files}
	if files != nil {
		h.index, _ = fs.ReadFile(files, "index.html")
	}
	return h
}

func (h *assetHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w.Header())
	name, ok := requestPath(r.URL)
	if !ok {
		writeError(w, r, http.StatusBadRequest, "Invalid resource path.")
		return
	}
	// The UI must never disguise unknown server endpoints as successful HTML.
	first, _, _ := strings.Cut(strings.ToLower(name), "/")
	if first == "api" || first == "healthz" || first == "readyz" || first == "metrics" {
		writeError(w, r, http.StatusNotFound, "Resource not found.")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, r, http.StatusMethodNotAllowed, "Only GET and HEAD are allowed.")
		return
	}
	if hiddenResource(name) {
		writeError(w, r, http.StatusNotFound, "Resource not found.")
		return
	}
	if name == "" || (name == "index.html" && !strings.HasSuffix(r.URL.Path, "/")) {
		h.serveIndex(w, r)
		return
	}
	var file fs.File
	err := fs.ErrNotExist
	if h.files != nil {
		file, err = h.files.Open(name)
	}
	if err == nil {
		defer file.Close()
		info, statErr := file.Stat()
		if statErr != nil {
			writeError(w, r, http.StatusInternalServerError, "Cannot read embedded resource.")
			return
		}
		// Never list directories, redirect to them, or use their own index files.
		if !info.Mode().IsRegular() || strings.HasSuffix(r.URL.Path, "/") {
			writeError(w, r, http.StatusNotFound, "Resource not found.")
			return
		}
		h.serveAsset(w, r, name, file)
		return
	}
	if !errors.Is(err, fs.ErrNotExist) {
		writeError(w, r, http.StatusInternalServerError, "Cannot read embedded resource.")
		return
	}
	if first == "assets" || path.Ext(name) != "" || !htmlNavigation(r) {
		writeError(w, r, http.StatusNotFound, "Resource not found.")
		return
	}
	h.serveIndex(w, r)
}

func (h *assetHandler) serveIndex(w http.ResponseWriter, r *http.Request) {
	if len(h.index) == 0 {
		h.serveUnavailable(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("CDN-Cache-Control", "no-store")
	w.Header().Set("Vary", "Accept, Sec-Fetch-Dest, Sec-Fetch-Mode")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(h.index))
}

func (h *assetHandler) serveUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, r, http.StatusServiceUnavailable, "Web UI has not been built. Run scripts/build.ps1 or scripts/build.sh, then restart with the rebuilt binary.")
}

func (h *assetHandler) serveAsset(w http.ResponseWriter, r *http.Request, name string, file fs.File) {
	data, err := io.ReadAll(file)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "Cannot read embedded resource.")
		return
	}
	// Do not rely on Windows registry MIME associations for executable assets.
	contentType := mime.TypeByExtension(strings.ToLower(path.Ext(name)))
	switch strings.ToLower(path.Ext(name)) {
	case ".js", ".mjs":
		contentType = "text/javascript; charset=utf-8"
	case ".css":
		contentType = "text/css; charset=utf-8"
	case ".html":
		contentType = "text/html; charset=utf-8"
	case ".svg":
		contentType = "image/svg+xml"
	case ".wasm":
		contentType = "application/wasm"
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	sum := sha256.Sum256(data)
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	w.Header().Set("Vary", "Accept-Encoding")
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600, stale-while-revalidate=86400")
	}
	http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(data))
}

func requestPath(u *url.URL) (string, bool) {
	if u == nil || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "", false
	}
	if u.RawPath != "" {
		decoded, err := url.PathUnescape(u.RawPath)
		if err != nil || decoded != u.Path {
			return "", false
		}
	}
	for _, c := range u.Path {
		// A remaining percent sign could be a second, ambiguously encoded path.
		if c < 0x20 || c == 0x7f || c == '\\' || c == '%' {
			return "", false
		}
	}
	if u.Path == "/" {
		return "", true
	}
	name := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	if !fs.ValidPath(name) {
		return "", false
	}
	return name, true
}

func hiddenResource(name string) bool {
	for _, part := range strings.Split(name, "/") {
		lower := strings.ToLower(part)
		if strings.HasPrefix(part, ".") || lower == "node_modules" || lower == "src" {
			return true
		}
		switch path.Ext(lower) {
		case ".map", ".pem", ".key", ".p12", ".pfx", ".db", ".sqlite", ".go":
			return true
		}
	}
	return false
}

func htmlNavigation(r *http.Request) bool {
	// An explicit fetch destination/mode must describe navigation, not fetch().
	if dest := r.Header.Get("Sec-Fetch-Dest"); dest != "" && dest != "document" && dest != "iframe" && dest != "frame" {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" && mode != "navigate" {
		return false
	}
	for _, value := range strings.Split(strings.Join(r.Header.Values("Accept"), ","), ",") {
		mediaType, params, err := mime.ParseMediaType(strings.TrimSpace(value))
		if err != nil || !strings.EqualFold(mediaType, "text/html") {
			continue
		}
		if raw, exists := params["q"]; exists {
			q, err := strconv.ParseFloat(raw, 64)
			if err != nil || !(q > 0 && q <= 1) {
				continue
			}
		}
		return true
	}
	return false
}

func securityHeaders(header http.Header) {
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("X-Frame-Options", "DENY")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set("Cross-Origin-Opener-Policy", "same-origin")
	header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	header.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	header.Set("Vary", "Accept, Sec-Fetch-Dest, Sec-Fetch-Mode")
}

func writeError(w http.ResponseWriter, r *http.Request, code int, message string) {
	body := message + "\n"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(code)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}
