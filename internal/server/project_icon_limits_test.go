package server

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ni-sourcebucket/internal/domain"
	"ni-sourcebucket/internal/media"
)

func noisyProjectIconPNG(t *testing.T, opaque bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 512, 512))
	state := uint32(0x12345678)
	for i := range img.Pix {
		state ^= state << 13
		state ^= state >> 17
		state ^= state << 5
		img.Pix[i] = byte(state)
		if opaque && i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	var encoded bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.NoCompression}
	if err := encoder.Encode(&encoded, img); err != nil {
		t.Fatal(err)
	}
	raw := encoded.Bytes()
	if len(raw) > media.MaxBytes || base64.StdEncoding.EncodedLen(len(raw)) <= int(jsonBodyLimit) {
		t.Fatalf("fixture does not exercise base64 expansion: PNG=%d bytes", len(raw))
	}
	return raw
}

func paddedProjectIconPNG(t *testing.T, source []byte, size int) []byte {
	t.Helper()
	// A checksummed ancillary text chunk keeps the image valid at the exact raw
	// byte boundary instead of relying on junk appended after the PNG terminator.
	padding := size - len(source) - 12
	if padding < 6 || !bytes.Equal(source[len(source)-8:len(source)-4], []byte("IEND")) {
		t.Fatal("invalid PNG padding fixture")
	}
	chunk := make([]byte, padding+12)
	binary.BigEndian.PutUint32(chunk[:4], uint32(padding))
	copy(chunk[4:8], "tEXt")
	copy(chunk[8:14], "limit\x00")
	for i := 14; i < len(chunk)-4; i++ {
		chunk[i] = 'x'
	}
	binary.BigEndian.PutUint32(chunk[len(chunk)-4:], crc32.ChecksumIEEE(chunk[4:len(chunk)-4]))
	result := make([]byte, 0, size)
	result = append(result, source[:len(source)-12]...)
	result = append(result, chunk...)
	return append(result, source[len(source)-12:]...)
}

func projectIconJSON(t *testing.T, raw []byte, create bool) string {
	t.Helper()
	fields := map[string]any{
		"icon":        "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw),
		"description": strings.Repeat("d", 64<<10),
	}
	if create {
		fields["name"] = "Large PNG"
		fields["slug"] = "large-png"
		fields["type"] = "mod"
	}
	body, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= int(jsonBodyLimit) || len(body) >= int(projectJSONBodyLimit) {
		t.Fatalf("fixture does not fit the project-only JSON envelope: %d bytes", len(body))
	}
	return string(body)
}

func projectIconResponse(t *testing.T, response *httptest.ResponseRecorder, status int, raw []byte) domain.Project {
	t.Helper()
	if response.Code != status {
		t.Fatalf("project icon request: got HTTP %d, want %d", response.Code, status)
	}
	if response.Header().Get("Cache-Control") != "private, no-store" || response.Header().Get("CDN-Cache-Control") != "no-store" {
		t.Fatal("project JSON cache boundary changed")
	}
	var envelope struct {
		Data domain.Project `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	_, decoded, ok := media.DecodeDataURL(envelope.Data.Icon)
	if !ok || !bytes.Equal(decoded, raw) {
		t.Fatal("saved project icon did not retain its validated image bytes")
	}
	return envelope.Data
}

func TestProjectIconJSONAcceptsLargeCroppedPNGs(t *testing.T) {
	for _, opaque := range []bool{true, false} {
		name := "alpha"
		if opaque {
			name = "opaque"
		}
		t.Run(name, func(t *testing.T) {
			f := newRealFixture(t)
			raw := noisyProjectIconPNG(t, opaque)
			createBody := projectIconJSON(t, raw, true)
			t.Logf("512px %s PNG=%d bytes, JSON=%d bytes", name, len(raw), len(createBody))
			project := projectIconResponse(t, f.do("POST", "/api/v1/projects", createBody, "", true), http.StatusCreated, raw)
			path := "/api/v1/projects/" + project.ID
			for _, method := range []string{http.MethodPatch, http.MethodPut} {
				if clear := f.do(method, path, `{"icon":""}`, "", true); clear.Code != http.StatusOK {
					t.Fatalf("clear before %s: HTTP %d", method, clear.Code)
				}
				projectIconResponse(t, f.do(method, path, projectIconJSON(t, raw, false), "", true), http.StatusOK, raw)
				projectIconResponse(t, f.do("GET", path, "", "", true), http.StatusOK, raw)
				imageResponse := f.do("GET", path+"/icon", "", "", true)
				if imageResponse.Code != http.StatusOK || imageResponse.Header().Get("Content-Type") != "image/png" || !bytes.Equal(imageResponse.Body.Bytes(), raw) {
					t.Fatalf("raw icon after %s: HTTP %d or image mismatch", method, imageResponse.Code)
				}
			}
		})
	}
}

func TestProjectIconJSONRetainsRawImageLimit(t *testing.T) {
	f := newRealFixture(t)
	source := noisyProjectIconPNG(t, false)
	raw := paddedProjectIconPNG(t, source, media.MaxBytes)
	if _, err := media.Validate(raw); err != nil {
		t.Fatalf("exact-limit fixture is not a valid PNG: %v", err)
	}
	project := projectIconResponse(t, f.do("POST", "/api/v1/projects", projectIconJSON(t, raw, true), "", true), http.StatusCreated, raw)
	path := "/api/v1/projects/" + project.ID
	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		projectIconResponse(t, f.do(method, path, projectIconJSON(t, raw, false), "", true), http.StatusOK, raw)
	}

	oversized := paddedProjectIconPNG(t, source, media.MaxBytes+1)
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut} {
		t.Run(method, func(t *testing.T) {
			target := path
			if method == http.MethodPost {
				target = "/api/v1/projects"
			}
			response := f.do(method, target, projectIconJSON(t, oversized, method == http.MethodPost), "", true)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("raw image above 2 MiB was not rejected: HTTP %d", response.Code)
			}
		})
	}
	projectIconResponse(t, f.do("GET", path, "", "", true), http.StatusOK, raw)
}

func TestProjectIconJSONEnvelopeBoundaryAndUnknownLength(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "envelope-boundary")
	path := "/api/v1/projects/" + project.ID
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut} {
		for _, length := range []int64{-1, 1, projectJSONBodyLimit + 1} {
			target := path
			body := `{"summary":"unchanged"}`
			if method == http.MethodPost {
				target = "/api/v1/projects"
				body = `{"name":"Oversized","slug":"must-not-exist"}`
			}
			// Whitespace after a complete JSON object must still count toward the
			// envelope limit, independently of the claimed Content-Length.
			body += strings.Repeat(" ", int(projectJSONBodyLimit)+1-len(body))
			r := httptest.NewRequest(method, target, strings.NewReader(body))
			r.ContentLength = length
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", f.cfg.Runtime().PublicURL)
			r.Header.Set("X-CSRF-Token", f.csrf)
			r.AddCookie(f.cookie)
			response := httptest.NewRecorder()
			f.server.ServeHTTP(response, r)
			if response.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("%s length=%d oversized JSON: HTTP %d", method, length, response.Code)
			}
		}
	}
	stored, err := f.store.GetProject(t.Context(), project.ID)
	if err != nil || stored.Summary != "" {
		t.Fatal("oversized JSON modified the project")
	}
	projects, err := f.store.ListProjects(t.Context(), "")
	if err != nil || len(projects) != 1 {
		t.Fatal("oversized JSON created a project")
	}

	body := `{"summary":"exact envelope boundary"}`
	body += strings.Repeat(" ", int(projectJSONBodyLimit)-len(body))
	response := f.do("PATCH", path, body, "", true)
	if response.Code != http.StatusOK {
		t.Fatalf("exact 3 MiB JSON envelope rejected: HTTP %d", response.Code)
	}
}

func TestProjectIconJSONKeepsStrictDecoding(t *testing.T) {
	f := newRealFixture(t)
	project := f.project(t, "strict-icon")
	raw := noisyProjectIconPNG(t, false)
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut} {
		t.Run(method, func(t *testing.T) {
			target := "/api/v1/projects/" + project.ID
			create := method == http.MethodPost
			if create {
				target = "/api/v1/projects"
			}
			body := projectIconJSON(t, raw, create)
			for _, invalid := range []string{body[:len(body)-1] + `,"unknown":true}`, body + ` {}`, body[:len(body)-1]} {
				if response := f.do(method, target, invalid, "", true); response.Code != http.StatusBadRequest {
					t.Fatalf("strict JSON guard changed: HTTP %d", response.Code)
				}
			}
			r := httptest.NewRequest(method, target, strings.NewReader(body))
			r.Header.Set("Content-Type", "text/plain")
			r.Header.Set("Origin", f.cfg.Runtime().PublicURL)
			r.Header.Set("X-CSRF-Token", f.csrf)
			r.AddCookie(f.cookie)
			response := httptest.NewRecorder()
			f.server.ServeHTTP(response, r)
			if response.Code != http.StatusUnsupportedMediaType {
				t.Fatalf("strict JSON media type guard changed: HTTP %d", response.Code)
			}
			truncated := projectIconJSON(t, raw[:len(raw)-12], create)
			if response := f.do(method, target, truncated, "", true); response.Code != http.StatusBadRequest {
				t.Fatalf("incomplete large PNG accepted: HTTP %d", response.Code)
			}
		})
	}
}

func TestProjectIconJSONKeepsDefaultJSONAndAuthorizationLimits(t *testing.T) {
	f := newRealFixture(t)
	WithManagement(&realSettingsStore{service: f.security}, nil, nil)(f.server)
	project := f.project(t, "authorized-icon")
	raw := noisyProjectIconPNG(t, false)
	path := "/api/v1/projects/" + project.ID
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodPut} {
		target := path
		create := method == http.MethodPost
		if create {
			target = "/api/v1/projects"
		}
		body := projectIconJSON(t, raw, create)
		if response := f.do(method, target, body, "", false); response.Code != http.StatusUnauthorized {
			t.Fatalf("%s without credentials: HTTP %d", method, response.Code)
		}
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", f.cfg.Runtime().PublicURL)
		r.AddCookie(f.cookie)
		response := httptest.NewRecorder()
		f.server.ServeHTTP(response, r)
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s without CSRF: HTTP %d", method, response.Code)
		}
	}
	for _, tc := range []struct{ method, target, body string }{
		{"POST", "/api/v1/auth/login", `{"username":"` + strings.Repeat("x", int(jsonBodyLimit)) + `"}`},
		{"PATCH", "/api/v1/auth/profile", `{"display_name":"` + strings.Repeat("x", int(jsonBodyLimit)) + `"}`},
		{"PUT", "/api/v1/settings/runtime", `{"public_url":"` + strings.Repeat("x", int(jsonBodyLimit)) + `"}`},
	} {
		if response := f.do(tc.method, tc.target, tc.body, "", true); response.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("default JSON limit changed for %s: HTTP %d", tc.target, response.Code)
		}
	}
	_, writeKey := f.token(t, project.ID, []string{"projects:write"}, 100)
	for _, method := range []string{http.MethodPatch, http.MethodPut} {
		projectIconResponse(t, f.do(method, path, projectIconJSON(t, raw, false), writeKey, false), http.StatusOK, raw)
	}
	_, readKey := f.token(t, project.ID, []string{"projects:read"}, 100)
	if response := f.do("PATCH", path, projectIconJSON(t, raw, false), readKey, false); response.Code != http.StatusForbidden {
		t.Fatalf("read-only key updated the icon: HTTP %d", response.Code)
	}
}
