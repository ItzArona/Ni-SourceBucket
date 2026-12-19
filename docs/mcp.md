# SourceBucket MCP publishing

SourceBucket provides a [Model Context Protocol](https://modelcontextprotocol.io/specification/2025-06-18) endpoint at `/mcp`. It uses the official [`github.com/modelcontextprotocol/go-sdk`](https://github.com/modelcontextprotocol/go-sdk) with Streamable HTTP, stateless requests, and JSON responses. See [`go.mod`](../go.mod) for the SDK version and minimum Go version.

## Enable in workshop settings

MCP is **disabled by default**, including when an older persisted runtime configuration has no MCP field. An administrator enables it in workshop settings. The existing authenticated settings API is:

- `GET /api/v1/settings/runtime` -> `{ "data": { "public_url": "...", "trusted_proxies": [], "default_storage": "local", "mcp_enabled": false } }`.
- `PUT /api/v1/settings/runtime` saves the full runtime object with `mcp_enabled: true` or `false`. Preserve the other runtime fields from GET. Normal administrator session, origin, and CSRF checks apply; a publishing API key cannot change this setting.

The enabled flag is checked on every HTTP request and again before executing a business tool. Disabling blocks even clients that already initialized. A disabled endpoint responds consistently with HTTP 404 and `{ "error": "MCP not available" }`, regardless of HTTP method or credential. MCP responses have `Cache-Control: private, no-store` and `CDN-Cache-Control: no-store`; never configure a CDN to cache `/mcp`.

## Connect a client

Create a normal SourceBucket API key with the least required actions and project scope in the workshop. Configure a client that supports Streamable HTTP and custom HTTP headers:

```json
{
  "mcpServers": {
    "sourcebucket": {
      "url": "https://bucket.example/mcp",
      "headers": {
        "Apikey": "<your-existing-SourceBucket-API-key>"
      }
    }
  }
}
```

Client configuration formats differ; the URL and header above are the transport contract, not a promise that every client uses this configuration file shape. Keep the real key in your client's secure credential store. Never paste it into a model prompt, public repository, URL, or logs.

Every HTTP request requires exactly one valid `Apikey` header, including initialize, notifications, tools/list, tools/call, ping, and unsupported HTTP methods. Multiple or comma-joined values are rejected. A browser admin session, `Authorization: Bearer`, `X-API-Key`, query-string key, or `Mcp-Session-Id` cannot substitute for it. An invalid key never falls back to a valid admin cookie. Existing expiration, revocation, IP allowlist, project scope, action permissions, and fixed-minute rate limits remain in force. Authentication charges the key quota once per HTTP request; inner scope checks do not charge again.

All POSTs use:

```http
POST /mcp HTTP/1.1
Apikey: <your-existing-SourceBucket-API-key>
Content-Type: application/json
Accept: application/json, text/event-stream
MCP-Protocol-Version: 2025-06-18
```

If the client sends an `Origin`, it must exactly match the configured `public_url` origin. Non-browser clients may omit Origin. Keep HTTPS and the existing deployment security boundary in front of the endpoint.

### Protocol lifecycle

1. Send the normal MCP initialization request:

   ```json
   {
     "jsonrpc": "2.0",
     "id": 1,
     "method": "initialize",
     "params": {
       "protocolVersion": "2025-06-18",
       "capabilities": {},
       "clientInfo": { "name": "publishing-client", "version": "1.0" }
     }
   }
   ```

   The SDK responds with the negotiated version, server information, and tools capability. `2025-06-18` is the recommended protocol version. The pinned SDK also recognizes `2024-11-05`, `2025-03-26`, and `2025-11-25`; unsupported HTTP `MCP-Protocol-Version` values receive HTTP 400. A newer unsupported initialization version is negotiated down by the SDK.

2. Send `{"jsonrpc":"2.0","method":"notifications/initialized"}` with the same mandatory header. Accepted notifications return HTTP 202 with an empty body.
3. Discover tools with `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`.
4. Call tools with normal `tools/call` JSON-RPC requests and the negotiated `MCP-Protocol-Version` header on subsequent HTTP requests.

This is a **stateless** server: no `Mcp-Session-Id` is issued or retained and no authentication carries across requests. It does not offer standalone SSE subscriptions, server-to-client requests, or session deletion. Authenticated GET/DELETE/OPTIONS return HTTP 405 with `Allow: POST`. Responses to requests are JSON; notifications follow MCP's empty HTTP 202 behavior. The SDK manages JSON-RPC IDs, protocol errors, initialization, notifications, and tools discovery rather than treating REST routes as MCP methods.

## Tools and permissions

All input schemas reject unknown properties, including paths, URLs, storage references, credentials, and server-managed project fields.

| Tool                                 | Inputs                                                                                                                       | Existing permission                                                                |
| ------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| `sourcebucket_workshop_capabilities` | `{}`                                                                                                                         | Any valid API key; returns only supported types, safe limits, and publishing rules |
| `sourcebucket_list_projects`         | optional `type`, `offset`, `limit`                                                                                           | `projects:read`; projects are scope-filtered                                       |
| `sourcebucket_get_project`           | `project_id`                                                                                                                 | `projects:read` for that project                                                   |
| `sourcebucket_create_project`        | `name`, `type`; optional `slug`, `summary`, `description`, `icon`, `tags`, `mc_versions`, `loaders`                          | Same global create authorization as REST `projects:write`                          |
| `sourcebucket_update_project`        | `project_id` plus at least one editable metadata field, including `mc_versions` and `loaders`                                | `projects:write` for that project; omitted fields remain unchanged                 |
| `sourcebucket_list_releases`         | `project_id`; optional `offset`, `limit`                                                                                     | `versions:read` for that project                                                   |
| `sourcebucket_get_release`           | `project_id`, `version_id`                                                                                                   | `versions:read` for the release's actual project; both IDs must agree              |
| `sourcebucket_inspect_package`       | `filename`, `file_base64`                                                                                                    | Same global `projects:write` authorization as REST package inspection              |
| `sourcebucket_publish_release`       | `project_id`, `version_number`, `mc_versions`, `loaders`, `filename`, `file_base64`; optional `name`, `channel`, `changelog` | `versions:write` for that project, normal shared release validation                |

List results are `{ "items": [...], "offset": 0, "limit": 25, "next_offset": 25 }`; `next_offset` is omitted at the end. Default limit is 25; maximum is 100. Read current capabilities rather than assuming a project type is supported. Publishing uses administrator-selected default storage and does not let tools configure storage backends or credentials.

Optional project `mc_versions` and `loaders` are compatibility defaults. On update, omission preserves the existing default, while an explicit empty array clears it. `mc_versions` accepts up to 128 unique strings of at most 200 characters; `loaders` accepts up to 16 unique strings of at most 100 characters, with normal backend validation still applied. Preserve reviewed compatibility ranges rather than guessing exact game versions from uncertain archive hints. No separate confirmation boolean is required. Explicitly supplied release compatibility overrides inferred archive values and project defaults; MCP publishing still requires its explicit release fields.

There are no settings, user-management, token-management, signed-link, shell, arbitrary filesystem, or arbitrary URL-fetch tools. MCP cannot read your machine's files through a server path. Tools never return storage object references or administrator credentials.

## Safe file transfer and limits

The **client must encode local archive bytes locally** as canonical standard base64, then supply that data as `file_base64`. SourceBucket does not read a path on your host, open an arbitrary server path, or fetch a supplied URL. Files must have a plain `.jar`, `.zip`, or `.mrpack` filename without directories. Data URLs, URL-safe base64, whitespace/newlines, and non-canonical padding are rejected.

- Maximum decoded file: **8 MiB (8,388,608 bytes)**, or the configured normal REST upload limit if smaller.
- Maximum JSON HTTP body: `4 * ceil(decoded_limit / 3) + 128 KiB`; at 8 MiB this is **11,315,884 bytes**. This is enforced while reading even if the client omits Content-Length.
- Compressed request bodies are not supported. Invalid JSON/schema/tool names are MCP protocol errors; oversized HTTP requests return 413.

- Project/release text and lists are also schema-bounded and revalidated by the existing REST/service layer. Archive inspection retains its normal archive/parser safety limits.
- For larger files, use the existing multipart REST upload rather than attempting chunked MCP calls. There is no chunk staging, server-path, remote download, or unbounded file tool.

### Avoiding hand-written base64 for AI/agent clients

`file_base64` exists so a small archive can travel inside one MCP JSON-RPC call. It is not meant to be the everyday path for an AI agent: having the model read a local archive, base64-encode it, and paste the result into a tool call wastes context, is slow for anything past a few hundred KiB, and is capped at 8 MiB regardless. The underlying REST routes already accept a normal streaming `multipart/form-data` upload with no base64 step:

```text
POST /api/v1/projects/{project_id}/inspect       field "file"  -> same result as sourcebucket_inspect_package
POST /api/v1/projects/{project_id}/versions      field "file"  -> same result as sourcebucket_publish_release
                                                  fields "name", "version_number", "channel", "changelog",
                                                  "backend", "loaders" (JSON array), "mc_versions" (JSON array)
Header: X-API-Key: <your-existing-SourceBucket-API-key>
```

An agent/MCP client should pair with a generic MCP upload tool that reads a local path and performs that multipart POST itself, instead of round-tripping the bytes through the model. [`@fuwang/mcp-upload`](https://www.npmjs.com/package/@fuwang/mcp-upload) does exactly this (`check_upload` / `upload_file` / `upload_info`) and is not SourceBucket-specific. Example client configuration:

```json
{
  "mcpServers": {
    "sourcebucket": { "...": "the existing sourcebucket MCP server entry" },
    "upload": {
      "command": "npx",
      "args": ["-y", "@fuwang/mcp-upload"],
      "env": {
        "UPLOAD_ALLOWED_DIRS": "C:\\Users\\me\\builds",
        "UPLOAD_ALLOWED_HOSTS": "your-sourcebucket-host.example",
        "UPLOAD_HEADERS": "{\"X-API-Key\":\"<your-existing-SourceBucket-API-key>\"}"
      }
    }
  }
}
```

The agent then calls `upload_file` with the local archive path and `https://your-sourcebucket-host.example/api/v1/projects/{project_id}/versions` (plus the other form fields) instead of asking the model to transcode the file. `file_base64` and the two MCP business tools are unchanged and remain the right choice for a small archive or a client that cannot run a second local process.

PowerShell client-side preparation example (do not log the encoded result or key):

```powershell
$bytes = [System.IO.File]::ReadAllBytes(".\my-mod-1.1.0.jar")
$fileBase64 = [Convert]::ToBase64String($bytes)
```

Then send a normal tool call using the prepared value:

```json
{
  "jsonrpc": "2.0",
  "id": 3,
  "method": "tools/call",
  "params": {
    "name": "sourcebucket_publish_release",
    "arguments": {
      "project_id": "existing-project-id",
      "version_number": "1.1.0",
      "mc_versions": ["1.21.1"],
      "loaders": ["fabric"],
      "filename": "my-mod-1.1.0.jar",
      "file_base64": "<client-prepared-standard-base64>"
    }
  }
}
```

`version_number` is the project's release identifier, not a Minecraft version. It need not follow an arbitrary semver-only rule. `mc_versions` must explicitly describe game compatibility; an inspection result is a suggestion to review, not permission to fabricate a game version. `loaders` must be explicitly provided; an empty array is appropriate only when the normal project/package rules allow it.

## Results, errors, and no-overwrite publishing

Business tools provide both MCP `structuredContent` and the same serialized JSON in a text content block. Success shape:

```json
{ "ok": true, "data": { "id": "created-resource-id" } }
```

Normal permission/validation/service failures return HTTP 200 MCP tool results with `isError: true` and:

```json
{
  "ok": false,
  "error": {
    "code": "release_conflict",
    "message": "This project's release version_number or filename already exists; existing releases are never overwritten.",
    "retryable": false,
    "suggestion": "Increment release version_number and rename the output artifact when filename conflicts, then publish again. mc_versions can be reused across updates."
  }
}
```

When the shared release service identifies the conflicting field, `error.detail_code` preserves `VERSION_EXISTS` or `FILENAME_EXISTS` alongside the stable `release_conflict` code. The message and suggestion then identify the release version or artifact filename specifically, so a client can ask for the correct iteration. No arbitrary internal backend fields are forwarded.

Other stable business codes include `invalid_input`, `unauthorized`, `forbidden`, `not_found`, `conflict`, `upload_too_large`, `rate_limited`, and `unavailable`. HTTP authentication failures occur before protocol dispatch (401/403/429); clients must not interpret these as a successful tool call. Unknown tool names, invalid JSON-RPC, and schema-invalid arguments use the SDK's JSON-RPC errors.

For the **same project**, either an existing release `version_number` **or** an existing `filename` rejects publication. MCP delegates to the same shared release path as REST; it never implements overwrite, deletes an earlier release, or treats retry as permission to replace a file. Iterate the release version; rename the built artifact if its filename conflicts. Different releases may target the same `mc_versions`, and names may be reused in different projects subject to normal REST rules. After an uncertain network result, list/get releases to check whether the original operation committed before retrying with new identifiers.

## Development verification

```text
go test ./internal/mcp ./internal/server ./internal/config
go test ./...
go build ./cmd/sourcebucket
```

The MCP tests exercise official-SDK initialize/notifications/list/call, strict schemas, bounded base64, invalid versions/tools, private disabled responses, mandatory header behavior, once-per-request quota, project/action scopes, revocation/expiry/IP policy, admin toggling, actual release project binding, and duplicate conflict iteration.
