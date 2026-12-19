package mcp

import (
	"context"
	"regexp"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

var identifier = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,99}$`)

type emptyInput struct{}

type listProjectsInput struct {
	Type   string `json:"type,omitempty"`
	Offset int    `json:"offset,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type projectIDInput struct {
	ProjectID string `json:"project_id"`
}

type listReleasesInput struct {
	ProjectID string `json:"project_id"`
	Offset    int    `json:"offset,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type releaseIDInput struct {
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
}

type createProjectInput struct {
	Slug        string   `json:"slug,omitempty"`
	Name        string   `json:"name"`
	Summary     string   `json:"summary,omitempty"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type"`
	Icon        string   `json:"icon,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	MCVersions  []string `json:"mc_versions,omitempty"`
	Loaders     []string `json:"loaders,omitempty"`
}

type updateProjectInput struct {
	ProjectID   string    `json:"project_id"`
	Slug        *string   `json:"slug,omitempty"`
	Name        *string   `json:"name,omitempty"`
	Summary     *string   `json:"summary,omitempty"`
	Description *string   `json:"description,omitempty"`
	Type        *string   `json:"type,omitempty"`
	Icon        *string   `json:"icon,omitempty"`
	Tags        *[]string `json:"tags,omitempty"`
	MCVersions  *[]string `json:"mc_versions,omitempty"`
	Loaders     *[]string `json:"loaders,omitempty"`
}

type requestInspectUploadInput struct {
	Filename string `json:"filename"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

type requestPublishUploadInput struct {
	ProjectID     string   `json:"project_id"`
	VersionNumber string   `json:"version_number"`
	MCVersions    []string `json:"mc_versions"`
	Loaders       []string `json:"loaders"`
	Filename      string   `json:"filename"`
	SHA256        string   `json:"sha256"`
	Size          int64    `json:"size"`
	Name          string   `json:"name,omitempty"`
	Channel       string   `json:"channel,omitempty"`
	Changelog     string   `json:"changelog,omitempty"`
}

func object(properties map[string]any, required ...string) map[string]any {
	// A nil variadic slice encodes as null, which invalidates tools/list for strict clients.
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func text(max int) map[string]any {
	return map[string]any{"type": "string", "maxLength": max}
}

func idSchema() map[string]any {
	return map[string]any{"type": "string", "pattern": identifier.String()}
}

func listSchema(maxItems, maxLength int) map[string]any {
	return map[string]any{"type": "array", "items": text(maxLength), "maxItems": maxItems, "uniqueItems": true}
}

func typeSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []string{"mod", "modpack", "resourcepack", "shader", "datapack"}}
}

func pagination(properties map[string]any) map[string]any {
	properties["offset"] = map[string]any{"type": "integer", "minimum": 0, "maximum": 1000000}
	properties["limit"] = map[string]any{"type": "integer", "minimum": 1, "maximum": MaxPageSize}
	return properties
}

func tool(name, description string, schema map[string]any, readOnly bool) *sdk.Tool {
	idempotent, destructive, openWorld := readOnly, false, false
	return &sdk.Tool{
		Name:        "sourcebucket_" + name,
		Description: description,
		InputSchema: schema,
		Annotations: &sdk.ToolAnnotations{ReadOnlyHint: readOnly, DestructiveHint: &destructive, IdempotentHint: idempotent, OpenWorldHint: &openWorld},
	}
}

func registerTools(server *sdk.Server, backend Backend, limit int64) {
	sdk.AddTool(server, tool(Capabilities, "Read supported project types, upload limits and duplicate-release policy. Contains no settings, keys or credentials.", object(map[string]any{}), true),
		func(ctx context.Context, _ *sdk.CallToolRequest, _ emptyInput) (*sdk.CallToolResult, Result, error) {
			return execute(ctx, backend, Operation{Kind: Capabilities})
		})
	sdk.AddTool(server, tool(ListProjects, "List projects visible to this API key. Optional type filter and offset pagination, limit at most 100.", object(pagination(map[string]any{"type": typeSchema()})), true),
		func(ctx context.Context, _ *sdk.CallToolRequest, in listProjectsInput) (*sdk.CallToolResult, Result, error) {
			return execute(ctx, backend, Operation{Kind: ListProjects, Fields: map[string]any{"type": in.Type}, Offset: in.Offset, Limit: pageLimit(in.Limit)})
		})
	sdk.AddTool(server, tool(GetProject, "Read a project within the API key's projects:read scope.", object(map[string]any{"project_id": idSchema()}, "project_id"), true),
		func(ctx context.Context, _ *sdk.CallToolRequest, in projectIDInput) (*sdk.CallToolResult, Result, error) {
			return execute(ctx, backend, Operation{Kind: GetProject, ProjectID: in.ProjectID})
		})
	projectFields := map[string]any{
		"slug": text(100), "name": text(200), "summary": text(2000), "description": text(64 << 10),
		"type": typeSchema(), "icon": text(1000000), "tags": listSchema(32, 80),
		"mc_versions": listSchema(128, 200), "loaders": listSchema(16, 100),
	}
	sdk.AddTool(server, tool(CreateProject, "Create a project using only editable metadata fields and normal REST projects:write permissions. Optional mc_versions and loaders set project compatibility defaults; preserve reviewed version ranges and do not turn uncertain package hints into confirmed compatibility. Explicit release metadata overrides project defaults. No server-managed fields are accepted.", object(projectFields, "name", "type"), false),
		func(ctx context.Context, _ *sdk.CallToolRequest, in createProjectInput) (*sdk.CallToolResult, Result, error) {
			return execute(ctx, backend, Operation{Kind: CreateProject, Fields: marshalFields(in)})
		})
	patchFields := map[string]any{"project_id": idSchema()}
	for key, value := range projectFields {
		patchFields[key] = value
	}
	sdk.AddTool(server, tool(UpdateProject, "Update only supplied editable project metadata, including optional mc_versions and loaders compatibility defaults. Omission preserves existing fields; an explicit empty array clears a default. Explicit release metadata overrides project defaults. Requires normal REST projects:write scope.", object(patchFields, "project_id"), false),
		func(ctx context.Context, _ *sdk.CallToolRequest, in updateProjectInput) (*sdk.CallToolResult, Result, error) {
			fields := marshalFields(in)
			if len(fields) == 0 {
				return toolResult(nil, invalid("supply at least one editable project field"))
			}
			return execute(ctx, backend, Operation{Kind: UpdateProject, ProjectID: in.ProjectID, Fields: fields})
		})
	sdk.AddTool(server, tool(ListReleases, "List releases of one project with normal versions:read scope and offset pagination.", object(pagination(map[string]any{"project_id": idSchema()}), "project_id"), true),
		func(ctx context.Context, _ *sdk.CallToolRequest, in listReleasesInput) (*sdk.CallToolResult, Result, error) {
			return execute(ctx, backend, Operation{Kind: ListReleases, ProjectID: in.ProjectID, Offset: in.Offset, Limit: pageLimit(in.Limit)})
		})
	sdk.AddTool(server, tool(GetRelease, "Read release metadata within its actual project binding and normal versions:read scope. Never returns provider storage paths or credentials.", object(map[string]any{"project_id": idSchema(), "version_id": idSchema()}, "project_id", "version_id"), true),
		func(ctx context.Context, _ *sdk.CallToolRequest, in releaseIDInput) (*sdk.CallToolResult, Result, error) {
			return execute(ctx, backend, Operation{Kind: GetRelease, ProjectID: in.ProjectID, VersionID: in.VersionID})
		})
	ticketFields := func() map[string]any {
		return map[string]any{
			"filename": map[string]any{"type": "string", "minLength": 1, "maxLength": 255, "description": "Plain archive filename, not a server/client path. Must end with .jar, .zip or .mrpack."},
			"sha256":   map[string]any{"type": "string", "pattern": "^[0-9a-f]{64}$", "description": "Lowercase hex SHA-256 of the exact local archive bytes you are about to stream, computed locally (e.g. `sha256sum`, `Get-FileHash -Algorithm SHA256`). Never guessed or copied from elsewhere."},
			"size":     map[string]any{"type": "integer", "minimum": 1, "maximum": limit, "description": "Exact byte length of the local archive. Bounded by the deployment's upload limit."},
		}
	}
	sdk.AddTool(server, tool(InspectPackage,
		"Request a one-time upload ticket for archive inspection, requiring the same projects:write scope as normal REST inspection. Returns upload_url, method (PUT) and expires_at: stream the exact local archive bytes there yourself (curl --upload-file / Invoke-WebRequest -InFile / any HTTP client with terminal/filesystem access), unencoded and with no request body transformation. Do not read the file into this conversation or encode it as base64. The PUT response IS the inspection result, revalidated server-side against the declared sha256/size; a ticket is single-use and short-lived, and a hash mismatch consumes it, so mint a fresh one to retry.",
		object(ticketFields(), "filename", "sha256", "size"), false),
		func(ctx context.Context, _ *sdk.CallToolRequest, in requestInspectUploadInput) (*sdk.CallToolResult, Result, error) {
			if in.Filename == "" {
				return toolResult(nil, invalid("filename is required"))
			}
			fields := map[string]any{"sha256": in.SHA256, "size": in.Size}
			return execute(ctx, backend, Operation{Kind: InspectPackage, Filename: in.Filename, Fields: fields})
		})
	publishFields := ticketFields()
	publishFields["project_id"] = idSchema()
	publishFields["version_number"] = map[string]any{"type": "string", "minLength": 1, "maxLength": 200, "description": "New release version, not Minecraft game version. Must not already exist within this project. No semver-only restriction."}
	publishFields["mc_versions"] = listSchema(128, 200)
	publishFields["loaders"] = listSchema(16, 100)
	publishFields["name"] = text(200)
	publishFields["channel"] = map[string]any{"type": "string", "enum": []string{"release", "beta", "alpha"}}
	publishFields["changelog"] = text(64 << 10)
	sdk.AddTool(server, tool(PublishRelease,
		"Request a one-time upload ticket for a release, requiring versions:write scope. Every business field (version_number, mc_versions, loaders, etc.) is declared now; only the archive bytes are deferred. Returns upload_url, method (PUT) and expires_at: stream the exact local archive bytes there yourself (curl --upload-file / Invoke-WebRequest -InFile / any HTTP client with terminal/filesystem access), unencoded and with no request body transformation. Do not read the file into this conversation or encode it as base64. The PUT response IS the created release, through the same shared release service and duplicate-version/filename rejection as REST; a ticket is single-use and short-lived, and a hash mismatch consumes it, so mint a fresh one (new version_number/filename if the failure was a duplicate) to retry. Uses administrator-selected default storage.",
		object(publishFields, "project_id", "version_number", "mc_versions", "loaders", "filename", "sha256", "size"), false),
		func(ctx context.Context, _ *sdk.CallToolRequest, in requestPublishUploadInput) (*sdk.CallToolResult, Result, error) {
			if strings.TrimSpace(in.VersionNumber) == "" || len(in.MCVersions) == 0 {
				return toolResult(nil, invalid("version_number and at least one mc_versions entry are required; loaders may be empty only for project types that do not use a loader"))
			}
			fields := map[string]any{"version_number": in.VersionNumber, "mc_versions": in.MCVersions, "loaders": in.Loaders, "name": in.Name, "channel": in.Channel, "changelog": in.Changelog, "sha256": in.SHA256, "size": in.Size}
			return execute(ctx, backend, Operation{Kind: PublishRelease, ProjectID: in.ProjectID, Fields: fields, Filename: in.Filename})
		})
}

func pageLimit(limit int) int {
	if limit == 0 {
		return 25
	}
	return limit
}
