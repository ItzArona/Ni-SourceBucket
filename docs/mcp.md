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
| `sourcebucket_inspect_package`       | `filename`, `sha256`, `size`                                                                                                 | Same global `projects:write` authorization as REST package inspection              |
| `sourcebucket_publish_release`       | `project_id`, `version_number`, `mc_versions`, `loaders`, `filename`, `sha256`, `size`; optional `name`, `channel`, `changelog` | `versions:write` for that project, normal shared release validation                |

List results are `{ "items": [...], "offset": 0, "limit": 25, "next_offset": 25 }`; `next_offset` is omitted at the end. Default limit is 25; maximum is 100. Read current capabilities rather than assuming a project type is supported. Publishing uses administrator-selected default storage and does not let tools configure storage backends or credentials.

Optional project `mc_versions` and `loaders` are compatibility defaults. On update, omission preserves the existing default, while an explicit empty array clears it. `mc_versions` accepts up to 128 unique strings of at most 200 characters; `loaders` accepts up to 16 unique strings of at most 100 characters, with normal backend validation still applied. Preserve reviewed compatibility ranges rather than guessing exact game versions from uncertain archive hints. No separate confirmation boolean is required. Explicitly supplied release compatibility overrides inferred archive values and project defaults; MCP publishing still requires its explicit release fields.

There are no settings, user-management, token-management, signed-link, shell, arbitrary filesystem, or arbitrary URL-fetch tools. MCP cannot read your machine's files through a server path. Tools never return storage object references or administrator credentials.

## Upload tickets: no base64, no second MCP server

`sourcebucket_inspect_package` and `sourcebucket_publish_release` never carry archive bytes. Instead they mint a short-lived, single-use **upload ticket**: every business field (filename, and for a release every release field) is declared in the same tool call that also declares the archive's exact `sha256` (lowercase hex) and `size`. The tool's result is not the inspection or the release — it is:

```json
{ "ok": true, "data": { "ticket_id": "upl_...", "upload_url": "https://bucket.example/api/v1/uploads/upl_...<token>", "method": "PUT", "expires_at": 1750000000 } }
```

An agent with terminal/filesystem access (the normal case: Claude Code, Codex, Kiro, or any coding agent that can shell out) then streams the **exact, unencoded local file** to `upload_url` itself, with no base64 step and no second MCP server to install:

```sh
curl --fail-with-body --request PUT --upload-file ./my-mod-1.1.0.jar "$UPLOAD_URL"
```

```powershell
Invoke-WebRequest -Method Put -InFile .\my-mod-1.1.0.jar -Uri $uploadUrl
```

**The PUT's own HTTP response is the final result** — the created release (`201`) or the inspection (`200`) — because the PUT is a normal, unauthenticated-by-header REST call: the signed token already in `upload_url` is the one-time capability, scoped and re-authorized against the creating API key's live permissions exactly like a download signed link. Nothing about this adds a standalone upload server; it is the same `/api/v1` the client already calls, through one more route.

- The server revalidates every byte: if the stream's actual length or SHA-256 does not match what the tool call declared, the PUT fails with `400` **and the ticket is already consumed** — mint a fresh one and retry, never retry the same `upload_url`.
- A ticket is good for **15 minutes** and exactly one PUT attempt, success or failure.
- Size is bounded by the deployment's normal upload limit (`sourcebucket_workshop_capabilities` reports it as `max_upload_bytes`); there is no separate, smaller MCP-only ceiling anymore.
- A release conflict (duplicate `version_number` or `filename`) can only be detected once the archive actually arrives, exactly as it always was for the multipart REST path — so it surfaces as the **PUT's** plain REST `409` (`{"error": "...", "code": "VERSION_EXISTS" | "FILENAME_EXISTS", "suggestion": "..."}`), not as an MCP tool error. The ticket-minting call itself only fails for authorization or schema problems.
- Filenames must still be a plain `.jar`, `.zip`, or `.mrpack` name, never a path. SourceBucket never reads a path on your host, opens an arbitrary server path, or fetches a supplied URL — the agent always initiates the PUT itself.

Compute the hash locally before minting the ticket (do not log the archive path or the resulting URL, which is itself a bearer capability):

```powershell
$hash = (Get-FileHash .\my-mod-1.1.0.jar -Algorithm SHA256).Hash.ToLower()
$size = (Get-Item .\my-mod-1.1.0.jar).Length
```

```sh
sha256sum my-mod-1.1.0.jar   # first field is the hex digest
stat -c%s my-mod-1.1.0.jar   # byte size
```

Then mint the ticket:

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
      "sha256": "<lowercase-hex-sha256-from-the-command-above>",
      "size": 1234567
    }
  }
}
```

Then stream `.\my-mod-1.1.0.jar` to the `upload_url` from the ticket's response, as shown above; its own HTTP status and body are the final result.

`version_number` is the project's release identifier, not a Minecraft version. It need not follow an arbitrary semver-only rule. `mc_versions` must explicitly describe game compatibility; an inspection result is a suggestion to review, not permission to fabricate a game version. `loaders` must be explicitly provided; an empty array is appropriate only when the normal project/package rules allow it.

## Results, errors, and no-overwrite publishing

Business tools provide both MCP `structuredContent` and the same serialized JSON in a text content block. Success shape:

```json
{ "ok": true, "data": { "id": "created-resource-id" } }
```

Normal permission/validation/service failures — including a ticket request rejected for authorization or schema reasons — return HTTP 200 MCP tool results with `isError: true` and:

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

When the shared release service identifies the conflicting field, `error.detail_code` preserves `VERSION_EXISTS` or `FILENAME_EXISTS` alongside the stable `release_conflict` code. The message and suggestion then identify the release version or artifact filename specifically, so a client can ask for the correct iteration. No arbitrary internal backend fields are forwarded. **A real duplicate `version_number`/`filename` can only be detected once the archive is actually present**, so for `sourcebucket_publish_release` this specific shape is now what the ticket's `upload_url` PUT returns as a plain REST `409` (see "Upload tickets" above) — the `sourcebucket_publish_release` tool call itself only ever fails this way for a request it can judge before any bytes exist, which a conflict is not.

Other stable business codes include `invalid_input`, `unauthorized`, `forbidden`, `not_found`, `conflict`, `upload_too_large`, `rate_limited`, and `unavailable`. HTTP authentication failures occur before protocol dispatch (401/403/429); clients must not interpret these as a successful tool call. Unknown tool names, invalid JSON-RPC, and schema-invalid arguments use the SDK's JSON-RPC errors.

For the **same project**, either an existing release `version_number` **or** an existing `filename` rejects publication. The ticket's PUT delegates to the same shared release path as REST; it never implements overwrite, deletes an earlier release, or treats retry as permission to replace a file. Iterate the release version and mint a new ticket; rename the built artifact if its filename conflicts. Different releases may target the same `mc_versions`, and names may be reused in different projects subject to normal REST rules. After an uncertain network result (the PUT's connection dropped before a response arrived), list/get releases to check whether the original operation committed before minting another ticket with new identifiers.

## Development verification

```text
go test ./internal/mcp ./internal/server ./internal/config
go test ./...
go build ./cmd/sourcebucket
```

The MCP tests exercise official-SDK initialize/notifications/list/call, strict schemas, upload-ticket minting and consumption (including a hash/size mismatch burning the ticket), invalid versions/tools, private disabled responses, mandatory header behavior, once-per-request quota, project/action scopes, revocation/expiry/IP policy, admin toggling, actual release project binding, and duplicate conflict iteration.
