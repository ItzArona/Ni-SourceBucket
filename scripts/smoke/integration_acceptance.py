#!/usr/bin/env python3
"""Independent acceptance checks against the built, embedded SourceBucket binary.

Uses only private throwaway SQLite/local storage; never contacts a provider.
No payloads, passwords, keys, cookies or private process logs are printed.
"""

import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
import hashlib
import io
import json
from pathlib import Path
import secrets
import sqlite3
import struct
import sys
import threading
import time
import zlib
import zipfile

from e2e import Client, Runtime, passed, token


PROTOCOL = "2025-06-18"


def package(entries):
    output = io.BytesIO()
    with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED) as archive:
        for name, value in entries:
            archive.writestr(name, value)
    return output.getvalue()


def fabric(version="2.4.0", game="[1.20,1.22)"):
    return package([("fabric.mod.json", json.dumps({
        "schemaVersion": 1, "id": "acceptance_mod", "version": version,
        "name": "Acceptance Mod", "description": "Independent fixture",
        "environment": "*", "depends": {"fabricloader": ">=0.16", "minecraft": game},
    }))])


def png(width=32, height=24):
    def chunk(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))
    pixels = b"".join(b"\0" + bytes([30, 110, 190]) * width for _ in range(height))
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(pixels)) + chunk(b"IEND", b""))


def multipart(filename, data, fields=None):
    boundary = "NSBAcceptance" + secrets.token_hex(12)
    output = bytearray()
    for name, value in (fields or {}).items():
        if not isinstance(value, str):
            value = json.dumps(value)
        output.extend(f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n{value}\r\n'.encode())
    output.extend(f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="{filename}"\r\nContent-Type: application/octet-stream\r\n\r\n'.encode())
    output.extend(data)
    output.extend(f"\r\n--{boundary}--\r\n".encode())
    return bytes(output), "multipart/form-data; boundary=" + boundary


def upload(client, project_id, filename, archive, version, *, expected=201):
    data, content_type = multipart(filename, archive, {
        "version_number": version, "mc_versions": ["[1.20,1.22)"],
        "loaders": ["fabric"], "backend": "local", "channel": "release",
    })
    return client.request("POST", f"/api/v1/projects/{project_id}/versions", data,
                          headers={"Content-Type": content_type}, expected=expected)


def inspect(client, filename, archive, *, expected=200):
    data, content_type = multipart(filename, archive)
    return client.request("POST", "/api/v1/projects/inspect", data,
                          headers={"Content-Type": content_type}, expected=expected)


def create_project(admin, slug, *, kind="mod", games=None, loaders=None):
    return admin.request("POST", "/api/v1/projects", {
        "slug": slug, "name": "Acceptance " + slug, "type": kind,
        "mc_versions": games if games is not None else ["1.21.1"],
        "loaders": loaders if loaders is not None else ["fabric"],
    }, expected=201)


def blob_snapshot(runtime):
    root = runtime.directory / "state" / "blobs"
    return {str(path.relative_to(root)): hashlib.sha512(path.read_bytes()).hexdigest()
            for path in root.rglob("*") if path.is_file()} if root.exists() else {}


def rpc(client, method, params=None, *, key=None, expected=200, request_id=1, headers=None):
    message = {"jsonrpc": "2.0", "method": method}
    if request_id is not None:
        message["id"] = request_id
    if params is not None:
        message["params"] = params
    outgoing = {"Accept": "application/json, text/event-stream", "MCP-Protocol-Version": PROTOCOL}
    if key is not None:
        outgoing["Apikey"] = key
    outgoing.update(headers or {})
    data, response_headers, status = client.request(
        "POST", "/mcp", message, expected=expected, headers=outgoing, raw=True)
    cache_control = response_headers.get("Cache-Control", "").lower()
    assert "public" not in cache_control and "max-age" not in cache_control, "MCP response allows shared caching"
    assert any(directive in cache_control for directive in ("private", "no-store", "no-cache")), "MCP response lacks a private/revalidation cache policy"
    assert response_headers.get("CDN-Cache-Control") == "no-store", "MCP response allows CDN caching"
    if status == 202:
        assert data == b"", "Accepted MCP notification has a response body"
        return None
    if status >= 400:
        return {"http_status": status}
    return json.loads(data)


def tool(client, key, name, arguments, *, success=True):
    result = rpc(client, "tools/call", {"name": "sourcebucket_" + name, "arguments": arguments}, key=key)
    if "error" in result:
        assert not success, "Valid tool call returned protocol error"
        return result
    call = result.get("result", {})
    structured = call.get("structuredContent")
    if not success and structured is None and call.get("isError") is True:
        return {"ok": False, "protocol_error": True}
    assert isinstance(structured, dict), "MCP business result omitted structuredContent"
    assert structured.get("ok") is success, "MCP tool success/error state was incorrect"
    if not success:
        assert call.get("isError") is True, "MCP business error omitted isError"
    serialized = json.dumps(structured)
    assert '"storage"' not in serialized and '"storage_json"' not in serialized, "Tool exposed private storage references"
    return structured


def metadata_checks(admin, runtime):
    project = create_project(admin, "game-fields", games=["[1.20,1.22)"], loaders=["fabric"])
    assert project["mc_versions"] == ["[1.20,1.22)"], "Project game range was not persisted intact"
    first = upload(admin, project["id"], "game-fields-2.4.jar", fabric(), "2.4.0")
    assert first["version_number"] == "2.4.0", "Release version was confused with game version"
    assert first["mc_versions"] == ["[1.20,1.22)"], "Release game range was split or lost"
    edited = admin.request("PATCH", f'/api/v1/projects/{project["id"]}/versions/{first["id"]}', {
        "name": "Reviewed release", "channel": "beta", "changelog": "Compatibility reviewed",
        "mc_versions": ["1.21.1"], "loaders": ["fabric"],
    })
    assert edited["mc_versions"] == ["1.21.1"], "Release compatibility edit was not saved"
    assert edited["version_number"] == "2.4.0" and edited["filename"] == first["filename"], "Metadata edit changed immutable identity"
    admin.request("PATCH", f'/api/v1/projects/{project["id"]}/versions/{first["id"]}',
                  {"version_number": "3.0"}, expected=400)
    current = admin.request("GET", f'/api/v1/projects/{project["id"]}')
    assert current["mc_versions"] == ["[1.20,1.22)"], "Release edits overwrote project defaults"
    assert "1.21.1" in current["aggregate_mc_versions"], "Project aggregate omitted actual release compatibility"
    fixtures = [
        ("fabric.jar", fabric(), ["[1.20,1.22)"]),
        ("forge.jar", package([("META-INF/mods.toml", 'modLoader="javafml"\nloaderVersion="[47,)"\nlicense="MIT"\n[[mods]]\nmodId="acceptance"\nversion="2.4"\ndisplayName="Acceptance"\n[[dependencies.acceptance]]\nmodId="minecraft"\nmandatory=true\nversionRange="[1.20,1.22)"\nordering="NONE"\nside="BOTH"\n')]), ["[1.20,1.22)"]),
        ("neo.jar", package([("META-INF/neoforge.mods.toml", 'modLoader="javafml"\nloaderVersion="[1,)"\nlicense="MIT"\n[[mods]]\nmodId="acceptance"\nversion="2.4"\ndisplayName="Acceptance"\n[[dependencies.acceptance]]\nmodId="minecraft"\ntype="required"\nversionRange="[1.20,1.22)"\nordering="NONE"\nside="BOTH"\n')]), ["[1.20,1.22)"]),
        ("pack.mrpack", package([("modrinth.index.json", json.dumps({"formatVersion": 1, "game": "minecraft", "versionId": "2.4", "name": "Pack", "files": [], "dependencies": {"minecraft": "1.21.1", "fabric-loader": "0.16.0"}}))]), ["1.21.1"]),
    ]
    for filename, archive, expected_games in fixtures:
        result = inspect(admin, filename, archive)
        assert result["mc_versions"] == expected_games, "Declared compatibility was not preserved for " + filename
    for filename, archive in [
        ("datapack.zip", package([("pack.mcmeta", '{"pack":{"pack_format":48,"description":"Data"}}'), ("data/demo/function/test.mcfunction", "say hello")])),
        ("plugin.jar", package([("paper-plugin.yml", "name: Acceptance\nversion: '2.4'\nmain: example.Plugin\napi-version: '1.21'\n")])),
    ]:
        result = inspect(admin, filename, archive)
        assert not result["mc_versions"], "Uncertain metadata was guessed as exact compatibility"
        assert result["compatibility"]["requires_confirmation"] is True, "Uncertain metadata omitted confirmation requirement"
        assert result.get("warnings"), "Uncertain metadata omitted warnings"
    for archive in [b"not-a-zip", package([("../escape", "x")]), package([("fabric.mod.json", "{}"), ("Fabric.Mod.Json", "{}")])]:
        inspect(admin, "bad.jar", archive, expected=400)
    return project


def duplicate_checks(admin, runtime):
    project = create_project(admin, "duplicates")
    archive = fabric()
    original = upload(admin, project["id"], "artifact-1.jar", archive, "1.0")
    before = blob_snapshot(runtime)
    for filename, version in [("other.jar", "1.0"), ("artifact-1.jar", "1.1")]:
        error = upload(admin, project["id"], filename, archive, version, expected=409)
        assert error.get("error"), "Duplicate rejection omitted an actionable error"
        assert blob_snapshot(runtime) == before, "Rejected duplicate altered storage"
    for same_filename in [True, False]:
        barrier = threading.Barrier(4)
        def submit(index):
            client = Client(admin.base, admin.sensitive)
            for cookie in admin.cookies:
                client.cookies.set_cookie(cookie)
            client.csrf = admin.csrf
            barrier.wait(timeout=10)
            filename = "race.jar" if same_filename else f"race-version-{index}.jar"
            version = "race-" + str(index) if same_filename else "same-release"
            body, content_type = multipart(filename, archive, {
                "version_number": version, "mc_versions": ["1.21.1"], "loaders": ["fabric"],
            })
            _, _, status = client.request("POST", f'/api/v1/projects/{project["id"]}/versions', body,
                                          headers={"Content-Type": content_type}, expected=(201, 409), raw=True)
            return status
        with ThreadPoolExecutor(max_workers=4) as pool:
            statuses = list(pool.map(submit, range(4)))
        assert statuses.count(201) == 1 and statuses.count(409) == 3, "Concurrent release or filename duplicates were not atomic"
    after = blob_snapshot(runtime)
    assert all(after.get(name) == digest for name, digest in before.items()), "Concurrent duplicate overwrote an existing object"
    assert len(after) == len(before) + 2, "Concurrent duplicates leaked extra storage objects"
    raw, _, _ = admin.request("GET", f'/api/v1/projects/{project["id"]}/versions/{original["id"]}/download', raw=True)
    assert hashlib.sha512(raw).hexdigest() == original["sha512"], "Original archive changed after rejected duplicates"
    return project, original


def profile_checks(admin, runtime):
    me = admin.request("GET", "/api/v1/auth/me")
    updated = admin.request("PATCH", "/api/v1/auth/profile", {"display_name": "Independent Review"})
    assert updated["username"] == me["username"] and updated["display_name"] == "Independent Review", "Display name changed login username"
    image = png()
    for path in ["/api/v1/auth/avatar"]:
        body, content_type = multipart("image.png", image)
        admin.request("POST", path, body, headers={"Content-Type": content_type})
        raw, headers, _ = admin.request("GET", path, raw=True)
        assert raw == image and headers.get("Content-Type") == "image/png", "Private avatar bytes/type changed"
        assert "private" in headers.get("Cache-Control", "") and headers.get("CDN-Cache-Control") == "no-store", "Private avatar is publicly cacheable"
        admin.request("PATCH", "/api/v1/auth/profile", {"avatar": "data:image/png;base64," + base64.b64encode(b"<html>not image</html>").decode()}, expected=400)
    project = create_project(admin, "images")
    admin.request("PATCH", f'/api/v1/projects/{project["id"]}', {"icon": "data:image/png;base64," + base64.b64encode(b"not image").decode()}, expected=400)
    for data in [b"\x89PNG\r\n\x1a\ninvalid", png(5000, 1)[:33]]:
        body, content_type = multipart("invalid.png", data)
        admin.request("POST", f'/api/v1/projects/{project["id"]}/icon', body,
                      headers={"Content-Type": content_type}, expected=(400, 413))


def proxy_checks(admin, runtime):
    scoped, _ = token(admin, "IP boundary", ["projects:read"], ["*"], ip=["198.51.100.7"])
    scoped.request("GET", "/api/v1/projects", headers={"CF-Connecting-IP": "198.51.100.7", "X-Forwarded-For": "198.51.100.7"}, expected=403)
    stranger = Client(admin.base, admin.sensitive)
    _, headers, _ = stranger.request("POST", "/api/v1/auth/login", {"username": runtime.username, "password": runtime.password},
                                    headers={"X-Forwarded-Proto": "https", "CF-Visitor": '{"scheme":"https"}'}, raw=True)
    assert "secure" not in headers.get("Set-Cookie", "").lower(), "Direct forged proxy scheme changed Cookie security"
    for path in ["/api/v1/settings/cloudflared", "/api/v1/diagnostics/cloudflared"]:
        admin.request("GET", path, expected=404)


def mcp_checks(admin, runtime):
    client = Client(admin.base, admin.sensitive)
    publishing, token_id = token(admin, "MCP publisher", ["projects:read", "projects:write", "versions:read", "versions:write"], ["*"])
    key = publishing.bearer
    settings = admin.request("GET", "/api/v1/settings/runtime")
    assert settings["mcp_enabled"] is False, "MCP was not disabled by default"
    rpc(client, "tools/list", {}, key=key, expected=404)
    settings["mcp_enabled"] = True
    admin.request("PUT", "/api/v1/settings/runtime", settings)
    rpc(admin, "tools/list", {}, expected=401)
    rpc(publishing, "tools/list", {}, expected=401)
    rpc(admin, "tools/list", {}, key="invalid", expected=401)
    rpc(client, "tools/list", {}, key=key + "," + key, expected=401)
    rpc(client, "tools/list", {}, key=key, headers={"Origin": "https://untrusted.example"}, expected=403)
    rpc(client, "tools/list", {}, key=key, headers={"MCP-Protocol-Version": "2999-01-01"}, expected=400)
    initialized = rpc(client, "initialize", {"protocolVersion": PROTOCOL, "capabilities": {}, "clientInfo": {"name": "independent-acceptance", "version": "1"}}, key=key)
    assert initialized["result"]["protocolVersion"] == PROTOCOL, "MCP initialization negotiated wrong version"
    rpc(client, "notifications/initialized", key=key, request_id=None, expected=202)
    rpc(client, "tools/list", {}, expected=401)
    rpc(client, "notifications/initialized", request_id=None, expected=401)
    ip_restricted, _ = token(admin, "MCP restricted IP", ["projects:read"], ["*"], ip=["198.51.100.7"])
    rpc(client, "tools/list", {}, key=ip_restricted.bearer, headers={"CF-Connecting-IP": "198.51.100.7"}, expected=403)
    quota, _ = token(admin, "MCP one request", ["projects:read"], ["*"], limit=1)
    rpc(client, "tools/list", {}, key=quota.bearer)
    rpc(client, "tools/list", {}, key=quota.bearer, expected=429)
    listed = rpc(client, "tools/list", {}, key=key)
    names = {item["name"] for item in listed["result"]["tools"]}
    assert "sourcebucket_publish_release" in names and "sourcebucket_inspect_package" in names, "MCP discovery omitted publishing tools"
    for method in ["GET", "DELETE"]:
        client.request(method, "/mcp", headers={"Apikey": key}, expected=405, raw=True)
        client.request(method, "/mcp", expected=401, raw=True)
    tool(client, key, "workshop_capabilities", {"url": "http://127.0.0.1/private"}, success=False)
    tool(client, key, "inspect_package", {"filename": "safe.jar", "file_base64": base64.b64encode(fabric()).decode(), "path": "C:/private.env"}, success=False)
    inspected = tool(client, key, "inspect_package", {"filename": "safe.jar", "file_base64": base64.b64encode(fabric()).decode()})
    assert inspected["data"]["mc_versions"] == ["[1.20,1.22)"], "MCP inspection lost game range"
    project = tool(client, key, "create_project", {"name": "MCP Acceptance", "slug": "mcp-acceptance", "type": "mod"})["data"]
    arguments = {"project_id": project["id"], "version_number": "1.0", "mc_versions": ["1.21.1"], "loaders": ["fabric"],
                 "filename": "mcp-1.jar", "file_base64": base64.b64encode(fabric()).decode()}
    release = tool(client, key, "publish_release", arguments)["data"]
    before = blob_snapshot(runtime)
    for fields in [{"filename": "other.jar"}, {"version_number": "1.1"}]:
        error = tool(client, key, "publish_release", {**arguments, **fields}, success=False)
        assert error["error"]["code"] == "release_conflict" and error["error"].get("suggestion"), "MCP conflict omitted iteration guidance"
        assert blob_snapshot(runtime) == before, "MCP duplicate altered storage"
    outsider = create_project(admin, "outside-mcp-scope")
    limited, _ = token(admin, "MCP scoped", ["projects:read", "versions:read"], [outsider["id"]])
    tool(client, limited.bearer, "get_release", {"project_id": project["id"], "version_id": release["id"]}, success=False)
    tool(client, limited.bearer, "get_release", {"project_id": outsider["id"], "version_id": release["id"]}, success=False)
    limited.request("PUT", "/api/v1/settings/runtime", settings, expected=403)
    admin.request("DELETE", "/api/v1/tokens/" + token_id)
    rpc(client, "tools/list", {}, key=key, expected=401)
    settings["mcp_enabled"] = False
    admin.request("PUT", "/api/v1/settings/runtime", settings)
    rpc(client, "tools/list", {}, key=limited.bearer, expected=404)


def recovery_checks(admin, runtime):
    previous = admin.request("GET", "/api/v1/auth/me")
    new_user = "recovered_" + secrets.token_hex(4)
    new_password = secrets.token_urlsafe(24)
    runtime.sensitive.append(new_password)
    runtime.stop()
    original = runtime.config.read_text(encoding="utf-8")
    runtime.config.write_text(original + f"NSB_RESET_ADMIN_USER={new_user}\nNSB_RESET_ADMIN_PASS={new_password}\n", encoding="utf-8")
    runtime.start()
    admin.request("GET", "/api/v1/auth/me", expected=401)
    recovered = Client(runtime.base, runtime.sensitive)
    recovered.request("POST", "/api/v1/auth/login", {"username": runtime.username, "password": runtime.password}, expected=401)
    recovered.login(new_user, new_password)
    assert recovered.request("GET", "/api/v1/auth/me")["display_name"] == previous["display_name"], "Recovery lost display name"
    runtime.stop()
    # sqlite3's transaction context does not close the Windows file handle.
    with closing(sqlite3.connect(runtime.directory / "state" / "sourcebucket.db")) as database:
        encoded = database.execute("SELECT password_hash FROM users WHERE role='admin'").fetchone()[0]
        assert encoded.startswith("$2") and new_password not in encoded, "Recovery did not store a bcrypt hash"
    log = (runtime.directory / "process.log").read_bytes()
    for secret in [runtime.password, new_password]:
        assert secret.encode() not in log, "Startup log exposed an administrator password"
    runtime.config.write_text(original, encoding="utf-8")
    runtime.start()
    final = Client(runtime.base, runtime.sensitive)
    final.login(new_user, new_password)
    assert final.request("GET", "/api/v1/auth/me")["username"] == new_user, "Recovery did not survive clearing environment and restart"


def run(args):
    root = args.runtime_root.resolve()
    root.mkdir(parents=True, exist_ok=True)
    sensitive = []
    runtime = Runtime(args.exe, root, sensitive)
    runtime.username = "review_" + secrets.token_hex(4)
    runtime.password = secrets.token_urlsafe(24)
    sensitive.append(runtime.password)
    # Exercise the application's actual no-proxy default, not a test override.
    lines = runtime.config.read_text(encoding="utf-8").splitlines()
    runtime.config.write_text("\n".join(line for line in lines if not line.startswith(("NSB_TRUSTED_PROXIES=", "NSB_CF_"))) + "\n", encoding="utf-8")
    failures = []
    try:
        runtime.start()
        admin = Client(runtime.base, sensitive)
        admin.request("POST", "/api/v1/bootstrap", {"setup_token": runtime.setup_token, "username": runtime.username, "password": runtime.password}, expected=201)
        admin.login(runtime.username, runtime.password)
        checks = [
            ("game-version metadata, defaults, aggregates, release edits and archive rejection", metadata_checks),
            ("atomic release-version OR filename duplicates and unchanged storage", duplicate_checks),
            ("profile fields and validated private images", profile_checks),
            ("direct proxy header distrust and removed cloudflared routes", proxy_checks),
            ("real MCP lifecycle, scopes, per-request Apikey and disabled-state enforcement", mcp_checks),
            ("startup admin recovery, session invalidation, hash/privacy and restart", recovery_checks),
        ]
        for label, check in checks:
            try:
                check(admin, runtime)
                passed(label)
            except Exception as error:
                failures.append(label)
                # All authored assertions are static; avoid payload-rich third-party exceptions.
                message = str(error) if isinstance(error, AssertionError) else type(error).__name__
                for secret in sensitive:
                    message = message.replace(secret, "[redacted]")
                print("FAIL " + label + ": " + message[:350], flush=True)
        print("NOT RUN browser crop/zoom and responsive checks (separate integrated browser verification)", flush=True)
        print("NOT RUN real GitHub/tunnel or extreme-memory ZIP stress (no provider credentials/DoS workloads)", flush=True)
    finally:
        runtime.cleanup()
    return 1 if failures else 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--exe", type=Path, required=True, help="Built host executable with final embedded frontend")
    parser.add_argument("--runtime-root", type=Path, default=Path(".snow/integration-runtime"), help="Private disposable runtime parent")
    args = parser.parse_args()
    return run(args)


if __name__ == "__main__":
    sys.exit(main())
