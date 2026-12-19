// Package mcp exposes a bounded, stateless Model Context Protocol transport.
// Authentication and business authorization stay at the application's HTTP boundary.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// DefaultUploadBytes applies only when the deployment has not configured
	// its own normal REST upload limit.
	DefaultUploadBytes int64 = 512 << 20
	// MCPBodyBytes bounds ordinary tool-call JSON (e.g. a project icon field).
	// No archive ever travels in this body: a file is streamed separately to
	// an upload ticket's URL, so this does not need to scale with upload size.
	MCPBodyBytes int64 = 2 << 20
	MaxPageSize        = 100
)

// Operation is an allowlisted business action, never an arbitrary HTTP request.
type Operation struct {
	Kind      string
	ProjectID string
	VersionID string
	Fields    map[string]any
	Filename  string
	Offset    int
	Limit     int
}

const (
	Capabilities   = "workshop_capabilities"
	ListProjects   = "list_projects"
	GetProject     = "get_project"
	CreateProject  = "create_project"
	UpdateProject  = "update_project"
	ListReleases   = "list_releases"
	GetRelease     = "get_release"
	InspectPackage = "inspect_package"
	PublishRelease = "publish_release"
)

// Backend delegates to the same authenticated business handlers used by REST.
// It must retain the current HTTP request's principal, never cache it between requests.
type Backend interface {
	Execute(context.Context, Operation) (any, *ToolError)
}

type ToolError struct {
	Code       string `json:"code"`
	DetailCode string `json:"detail_code,omitempty"`
	Message    string `json:"message"`
	Retryable  bool   `json:"retryable"`
	Suggestion string `json:"suggestion,omitempty"`
}

type Result struct {
	OK bool `json:"ok"`
	// Keep the unconstrained data schema an object: some clients reject boolean true in properties.
	Data  any        `json:"data,omitempty" jsonschema:"Result payload for this operation."`
	Error *ToolError `json:"error,omitempty"`
}

type Page struct {
	Items      any  `json:"items"`
	Offset     int  `json:"offset"`
	Limit      int  `json:"limit"`
	NextOffset *int `json:"next_offset,omitempty"`
}

// FileLimit is the ceiling an upload ticket may declare: the deployment's own
// normal REST upload limit, or DefaultUploadBytes when it has none configured.
func FileLimit(restLimit int64) int64 {
	if restLimit > 0 {
		return restLimit
	}
	return DefaultUploadBytes
}

// JSONLimit bounds the MCP tool-call body itself. It no longer scales with
// the upload ceiling: every archive now streams to a ticket URL instead.
func JSONLimit(int64) int64 { return MCPBodyBytes }

// NewHandler uses the official Go SDK for protocol negotiation, JSON-RPC,
// initialize/initialized, ping, tool discovery, and tool invocation. No session
// identifier or principal survives an HTTP request.
func NewHandler(backend Backend, restLimit int64) http.Handler {
	return NewHandlerWithProxy(backend, restLimit, nil)
}

// NewHandlerWithProxy permits an external Host only when the application
// has verified both the proxy peer and its public origin for this request.
func NewHandlerWithProxy(backend Backend, restLimit int64, trustedPublicHost func(*http.Request) bool) http.Handler {
	limit := FileLimit(restLimit)
	server := sdk.NewServer(&sdk.Implementation{Name: "sourcebucket", Version: "1.0.0"}, &sdk.ServerOptions{
		Instructions: "SourceBucket publishing tools. Read workshop capabilities, inspect a locally encoded package, then create/update a project and publish a release. Never overwrite: use a new release version_number and filename when either already exists. No local filesystem or URL-fetch tools are available.",
		GetSessionID: func() string { return "" },
		Capabilities: &sdk.ServerCapabilities{Tools: &sdk.ToolCapabilities{}},
	})
	registerTools(server, backend, limit)
	getServer := func(*http.Request) *sdk.Server { return server }
	opts := sdk.StreamableHTTPOptions{Stateless: true, JSONResponse: true}
	direct := sdk.NewStreamableHTTPHandler(getServer, &opts)
	// Both transports enforce the SDK's cross-origin checks. Only the verified
	// proxy path can use the public Host on a loopback listener.
	proxyOpts := opts
	proxyOpts.DisableLocalhostProtection = true
	proxied := sdk.NewStreamableHTTPHandler(getServer, &proxyOpts)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "stateless MCP accepts POST requests only", http.StatusMethodNotAllowed)
			return
		}
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			http.Error(w, "application/json required", http.StatusUnsupportedMediaType)
			return
		}
		if encoding := r.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
			http.Error(w, "compressed MCP requests are not supported", http.StatusUnsupportedMediaType)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, JSONLimit(limit)))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				http.Error(w, "MCP request too large; use the streaming REST upload for larger files", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "cannot read MCP request", http.StatusBadRequest)
			}
			return
		}
		r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		if trustedPublicHost != nil && trustedPublicHost(r) {
			proxied.ServeHTTP(w, r)
			return
		}
		direct.ServeHTTP(w, r)
	})
}

func invalid(message string) *ToolError {
	return &ToolError{Code: "invalid_input", Message: message}
}

func toolResult(data any, err *ToolError) (*sdk.CallToolResult, Result, error) {
	return &sdk.CallToolResult{IsError: err != nil}, Result{OK: err == nil, Data: data, Error: err}, nil
}

func execute(ctx context.Context, backend Backend, operation Operation) (*sdk.CallToolResult, Result, error) {
	if backend == nil {
		return toolResult(nil, &ToolError{Code: "unavailable", Message: "publishing service unavailable", Retryable: true})
	}
	data, err := backend.Execute(ctx, operation)
	return toolResult(data, err)
}

// MarshalFields keeps only explicitly supplied project metadata. Server-managed
// IDs, counters, release storage, credentials and timestamps are never inputs.
func marshalFields(value any) map[string]any {
	encoded, _ := json.Marshal(value)
	var fields map[string]any
	_ = json.Unmarshal(encoded, &fields)
	delete(fields, "project_id")
	return fields
}
