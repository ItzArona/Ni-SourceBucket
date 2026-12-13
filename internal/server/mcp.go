package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"ni-sourcebucket/internal/cloudflare"
	protocol "ni-sourcebucket/internal/mcp"
)

type mcpRequestKey struct{}

func (s *Server) newMCPHandler() http.Handler {
	var limit int64
	if s.cfg != nil {
		limit = s.cfg.MaxUploadBytes
	}
	return protocol.NewHandlerWithProxy(mcpBackend{server: s}, limit, func(r *http.Request) bool {
		// Trust comes from the ingress middleware, never X-Forwarded-Host.
		// Compare the scheme and actual authority (including port) on every request.
		id, ok := cloudflare.IdentityFromContext(r.Context())
		return ok && id.TrustedProxy && s.cfg != nil && r.Host != "" &&
			strings.EqualFold(id.Proto+"://"+r.Host, strings.TrimRight(s.cfg.Runtime().PublicURL, "/"))
	})
}

// mcpRoute is deliberately separate from browser/session authentication. A
// protocol session, cookie, Bearer header, X-API-Key, or query parameter is never
// an alternative to the one mandatory Apikey header on every HTTP request.
func (s *Server) mcpRoute(w http.ResponseWriter, r *http.Request) {
	var limit int64
	if s.cfg != nil {
		limit = s.cfg.MaxUploadBytes
	}
	body := &mcpHTTPBody{ReadCloser: http.MaxBytesReader(w, r.Body, protocol.JSONLimit(limit)), ctx: r.Context()}
	r.Body = body
	w = &mcpHTTPWriter{ResponseWriter: w, body: body}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("CDN-Cache-Control", "no-store")
	if s.cfg == nil || !s.cfg.Runtime().MCPEnabled || s.mcp == nil {
		fail(w, http.StatusNotFound, "MCP not available")
		return
	}
	values := r.Header.Values("Apikey")
	if len(values) != 1 || values[0] == "" || strings.TrimSpace(values[0]) != values[0] || strings.ContainsAny(values[0], ",\r\n\t ") || s.auth == nil {
		fail(w, http.StatusUnauthorized, "a valid Apikey header is required")
		return
	}
	credentials := Credentials{APIKey: values[0], IP: clientIP(r)}
	// Authenticate consumes exactly one quota slot. Scope checks in the shared
	// REST/service handlers revalidate the live actor without another charge.
	principal, err := s.auth.Authenticate(r.Context(), credentials)
	if err != nil {
		respondError(w, err)
		return
	}
	if principal.Session {
		fail(w, http.StatusUnauthorized, "an API key is required")
		return
	}
	if !s.originAllowed(r, false) {
		fail(w, http.StatusForbidden, "invalid origin")
		return
	}
	if len(r.URL.RequestURI()) > 4096 {
		fail(w, http.StatusRequestURITooLong, "request URI too long")
		return
	}

	principal.ip = credentials.IP
	ctx := context.WithValue(r.Context(), principalContextKey{}, principal)
	// The sanitized request is request-scoped only. Never capture an actor or
	// HTTP request in the long-lived SDK server/tool closures.
	trusted := r.Clone(ctx)
	trusted.Header = make(http.Header)
	trusted.Header.Set("X-API-Key", credentials.APIKey)
	ctx = context.WithValue(ctx, mcpRequestKey{}, trusted)
	s.mcp.ServeHTTP(w, r.WithContext(ctx))
}

// Drain before the final response to avoid Windows TCP resets when a rejected
// HTTP/1.1 Connection: close request sends its body after its headers.
const mcpDrainTimeout = 2 * time.Second

type mcpHTTPBody struct {
	io.ReadCloser
	ctx  context.Context
	done bool
	err  error
}

func (b *mcpHTTPBody) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		b.done, b.err = true, err
		return 0, err
	}
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		b.done, b.err = true, err
	}
	return n, err
}

func (b *mcpHTTPBody) drain(w http.ResponseWriter) {
	if !b.done {
		controller := http.NewResponseController(w)
		deadline := time.Now().Add(mcpDrainTimeout)
		if end, ok := b.ctx.Deadline(); ok && end.Before(deadline) {
			deadline = end
		}
		_ = controller.SetReadDeadline(deadline)
		cancelled := make(chan struct{})
		stop := context.AfterFunc(b.ctx, func() {
			_ = controller.SetReadDeadline(time.Now())
			close(cancelled)
		})
		_, err := io.Copy(io.Discard, b)
		if !stop() {
			<-cancelled
		}
		if err == nil {
			_ = controller.SetReadDeadline(time.Time{})
		}
	}
	if b.err != nil && b.err != io.EOF {
		// A size/framing/deadline failure must not trigger a second automatic
		// drain by net/http or allow reuse of a partially consumed connection.
		w.Header().Set("Connection", "close")
	}
}

type mcpHTTPWriter struct {
	http.ResponseWriter
	body      *mcpHTTPBody
	committed bool
}

func (w *mcpHTTPWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *mcpHTTPWriter) WriteHeader(status int) {
	if w.committed {
		return
	}
	if status >= 200 {
		w.body.drain(w.ResponseWriter)
		w.committed = true
	}
	// Enforce privacy when committing, after any SDK cache-header changes.
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("CDN-Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(status)
}

func (w *mcpHTTPWriter) Write(p []byte) (int, error) {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *mcpHTTPWriter) FlushError() error {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *mcpHTTPWriter) Flush() { _ = w.FlushError() }

type mcpBackend struct {
	server *Server
}

func (b mcpBackend) Execute(ctx context.Context, operation protocol.Operation) (any, *protocol.ToolError) {
	outer, ok := ctx.Value(mcpRequestKey{}).(*http.Request)
	principal, authenticated := requestPrincipal(ctx)
	if !ok || !authenticated || principal.Session || outer.Header.Get("X-API-Key") == "" {
		return nil, &protocol.ToolError{Code: "unauthorized", Message: "a valid Apikey header is required"}
	}
	if b.server.cfg == nil || !b.server.cfg.Runtime().MCPEnabled {
		return nil, &protocol.ToolError{Code: "unavailable", Message: "MCP not available"}
	}
	if operation.Kind == protocol.Capabilities {
		return map[string]any{
			"project_types":    []string{"mod", "modpack", "resourcepack", "shader", "datapack"},
			"release_channels": []string{"release", "beta", "alpha"},
			"max_file_bytes":   protocol.FileLimit(b.server.cfg.MaxUploadBytes),
			"max_json_bytes":   protocol.JSONLimit(b.server.cfg.MaxUploadBytes),
			"max_page_size":    protocol.MaxPageSize,
			"file_transport":   "standard_base64",
			"duplicate_policy": "same project: existing version_number OR filename rejects; never overwrite; mc_versions may be reused",
			"required_header":  "Apikey",
			"transport":        "streamable_http_stateless_json",
		}, nil
	}
	method, path := http.MethodGet, "/api/v1/projects"
	var body io.Reader
	contentType := "application/json"
	switch operation.Kind {
	case protocol.ListProjects:
		if filter, _ := operation.Fields["type"].(string); filter != "" {
			path += "?type=" + url.QueryEscape(filter)
		}
	case protocol.GetProject, protocol.UpdateProject, protocol.ListReleases, protocol.GetRelease, protocol.PublishRelease:
		if !identifier.MatchString(operation.ProjectID) {
			return nil, &protocol.ToolError{Code: "invalid_input", Message: "invalid project_id"}
		}
		path += "/" + operation.ProjectID
		if operation.Kind == protocol.ListReleases || operation.Kind == protocol.GetRelease || operation.Kind == protocol.PublishRelease {
			path += "/versions"
		}
		if operation.Kind == protocol.GetRelease {
			if !identifier.MatchString(operation.VersionID) {
				return nil, &protocol.ToolError{Code: "invalid_input", Message: "invalid version_id"}
			}
			path += "/" + operation.VersionID
		}
	case protocol.CreateProject:
		method = http.MethodPost
	case protocol.InspectPackage:
		path += "/inspect"
	default:
		return nil, &protocol.ToolError{Code: "invalid_input", Message: "unsupported business operation"}
	}
	if operation.Kind == protocol.CreateProject || operation.Kind == protocol.UpdateProject {
		encoded, err := json.Marshal(operation.Fields)
		if err != nil {
			return nil, &protocol.ToolError{Code: "invalid_input", Message: "invalid project fields"}
		}
		body = bytes.NewReader(encoded)
		if operation.Kind == protocol.UpdateProject {
			method = http.MethodPatch
		}
	}
	if operation.Kind == protocol.InspectPackage || operation.Kind == protocol.PublishRelease {
		method = http.MethodPost
		var encoded bytes.Buffer
		writer := multipart.NewWriter(&encoded)
		keys := make([]string, 0, len(operation.Fields))
		for key := range operation.Fields {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			value := operation.Fields[key]
			text, isString := value.(string)
			if !isString {
				raw, err := json.Marshal(value)
				if err != nil {
					return nil, &protocol.ToolError{Code: "invalid_input", Message: "invalid release fields"}
				}
				text = string(raw)
			}
			if err := writer.WriteField(key, text); err != nil {
				return nil, &protocol.ToolError{Code: "invalid_input", Message: "invalid release fields"}
			}
		}
		part, err := writer.CreateFormFile("file", operation.Filename)
		if err != nil {
			return nil, &protocol.ToolError{Code: "invalid_input", Message: "invalid filename"}
		}
		if _, err := part.Write(operation.File); err != nil {
			return nil, &protocol.ToolError{Code: "unavailable", Message: "could not prepare archive"}
		}
		if err := writer.Close(); err != nil {
			return nil, &protocol.ToolError{Code: "unavailable", Message: "could not prepare archive"}
		}
		body, contentType = &encoded, writer.FormDataContentType()
	}
	request, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return nil, &protocol.ToolError{Code: "invalid_input", Message: "invalid operation"}
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("X-API-Key", outer.Header.Get("X-API-Key"))
	request.RemoteAddr = outer.RemoteAddr
	response := &mcpResponse{header: make(http.Header)}
	// In-process dispatch only: this never dials a URL. The shared handlers own
	// validation, project binding, live scope checks, inspection and publication.
	b.server.projectsRoute(response, request)
	if response.status >= 400 {
		return nil, mcpBusinessError(response.status, response.body.Bytes(), operation.Kind)
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(response.body.Bytes(), &envelope) != nil || len(envelope.Data) == 0 {
		return nil, &protocol.ToolError{Code: "unavailable", Message: "invalid publishing service response", Retryable: true}
	}
	if operation.Kind == protocol.ListProjects || operation.Kind == protocol.ListReleases {
		var items []json.RawMessage
		if json.Unmarshal(envelope.Data, &items) != nil {
			return nil, &protocol.ToolError{Code: "unavailable", Message: "invalid list response", Retryable: true}
		}
		limit, start := operation.Limit, operation.Offset
		if limit < 1 || limit > protocol.MaxPageSize {
			limit = 25
		}
		if start < 0 {
			start = 0
		}
		if start > len(items) {
			start = len(items)
		}
		end := start + limit
		var next *int
		if end < len(items) {
			next = &end
		} else {
			end = len(items)
		}
		return protocol.Page{Items: items[start:end], Offset: start, Limit: limit, NextOffset: next}, nil
	}
	return envelope.Data, nil
}

type mcpResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (w *mcpResponse) Header() http.Header { return w.header }
func (w *mcpResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *mcpResponse) Write(value []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(value)
}

func mcpBusinessError(status int, encoded []byte, kind string) *protocol.ToolError {
	var envelope struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(encoded, &envelope)
	message := envelope.Error
	if message == "" || status >= 500 {
		message = "publishing service unavailable"
	}
	code := "invalid_input"
	switch status {
	case http.StatusUnauthorized:
		code = "unauthorized"
	case http.StatusForbidden:
		code = "forbidden"
	case http.StatusNotFound:
		code = "not_found"
	case http.StatusConflict:
		code = "conflict"
	case http.StatusRequestEntityTooLarge:
		code = "upload_too_large"
	case http.StatusTooManyRequests:
		code = "rate_limited"
	default:
		if status >= 500 {
			code = "unavailable"
		}
	}
	result := &protocol.ToolError{Code: code, Message: message, Retryable: status == http.StatusTooManyRequests || status >= 500}
	if status == http.StatusConflict && kind == protocol.PublishRelease {
		result.Code = "release_conflict"
		result.Message = "This project's release version_number or filename already exists; existing releases are never overwritten."
		result.Suggestion = "Increment release version_number and rename the output artifact when filename conflicts, then publish again. mc_versions can be reused across updates."
		// Preserve the shared service's specific conflict without forwarding
		// arbitrary internal error data into model-visible output.
		switch envelope.Code {
		case "VERSION_EXISTS":
			result.DetailCode = envelope.Code
			result.Message = "This project's release version_number already exists; existing releases are never overwritten."
			result.Suggestion = "Increment release version_number, and rename the output artifact too if its filename already exists. mc_versions can be reused across updates."
		case "FILENAME_EXISTS":
			result.DetailCode = envelope.Code
			result.Message = "This project's release filename already exists; existing files are never overwritten."
			result.Suggestion = "Rename the output artifact and increment release version_number, then publish again. mc_versions can be reused across updates."
		}
	}
	return result
}
