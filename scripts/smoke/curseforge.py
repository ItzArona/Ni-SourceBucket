#!/usr/bin/env python3
"""Verify CurseForge compatibility over HTTP against the actual built binary.

Uses isolated SQLite/local storage and removes generated credentials and files.
--live additionally checks official schemas and responses with CURSEFORGE_API_KEY.
The upstream credential is never sent to the local server or written to disk.
"""

import argparse
from contextlib import closing
import hashlib
import json
import os
from pathlib import Path
import secrets
import sqlite3
import urllib.error
import urllib.parse
import urllib.request

from e2e import Client, Runtime, passed, token
from integration_acceptance import fabric, multipart, png


class CompatibilityClient:
    def __init__(self, runtime, sensitive, key=None):
        self.client = Client(runtime.base, sensitive)
        self.key = key

    def request(self, method, path, body=None, *, expected=200, headers=None, raw=False):
        outgoing = {"x-api-key": self.key} if self.key else {}
        outgoing.update(headers or {})
        data, response_headers, status = self.client.request(
            method, path, body, expected=expected, headers=outgoing, raw=True)
        cache = response_headers.get("Cache-Control", "")
        assert "private" in cache and "public" not in cache, "Private cache policy lost"
        assert response_headers.get("CDN-Cache-Control") == "no-store", "CDN cache policy lost"
        if path.startswith(("/v1/", "/v2/")) or status >= 400:
            assert cache == "private, no-store", "JSON API must not be cached"
        if raw:
            return data, response_headers, status
        assert "application/json" in response_headers.get("Content-Type", ""), "API reached SPA fallback"
        result = json.loads(data)
        assert ("data" in result) if status < 300 else ("error" in result), "Invalid JSON envelope"
        return result


def upload_release(admin, project, name, version, *, game="1.21.1", channel="release"):
    archive = fabric(version, game)
    data, content_type = multipart(name, archive, {
        "name": version, "version_number": version, "channel": channel,
        "changelog": "Release <script>\nSecond line", "backend": "local",
        "mc_versions": [game], "loaders": ["fabric"],
    })
    result = admin.request("POST", f'/api/v1/projects/{project["id"]}/versions', data,
                           headers={"Content-Type": content_type}, expected=201)
    return result, archive


def make_project(admin, slug, name, kind="mod"):
    return admin.request("POST", "/api/v1/projects", {
        "slug": slug, "name": name, "type": kind, "summary": "Compatibility fixture",
        "description": "Notes <script>\nSecond line", "tags": ["technology"],
        "mc_versions": ["1.21.1"], "loaders": ["fabric"],
    }, expected=201)


def validate_schema(value, schema, spec, label):
    """Validate the OpenAPI subset used by the official response objects."""
    if value is None and schema.get("nullable"):
        return
    if "$ref" in schema:
        target = schema["$ref"].split("/")[-1]
        validate_schema(value, spec["components"]["schemas"][target], spec, label)
        return
    for part in schema.get("allOf", []):
        validate_schema(value, part, spec, label)
    kind = schema.get("type")
    types = {"object": dict, "array": list, "string": str, "integer": int,
             "number": (int, float), "boolean": bool}
    if kind in types:
        assert isinstance(value, types[kind]), "Official schema type mismatch: " + label
        if kind in ("integer", "number"):
            assert not isinstance(value, bool), "Boolean used as number: " + label
    if "enum" in schema:
        assert value in schema["enum"], "Official enum mismatch: " + label
    if kind == "integer" and schema.get("format") == "int32":
        assert -(2 ** 31) <= value < 2 ** 31, "Identifier outside int32: " + label
    if kind == "object":
        properties = schema.get("properties", {})
        for key in schema.get("required", []):
            assert key in value, "Missing required official field: " + label + "." + key
        if schema.get("additionalProperties") is False:
            assert set(value) <= set(properties), "Nonofficial response fields: " + label
        for key, item in value.items():
            if key in properties:
                validate_schema(item, properties[key], spec, label + "." + key)
    if kind == "array":
        for item in value:
            validate_schema(item, schema.get("items", {}), spec, label + "[]")


def compare_live(cf, mod, file, api_key):
    assert api_key, "--live requires CURSEFORGE_API_KEY in the process environment"
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def upstream(path):
        request = urllib.request.Request("https://api.curseforge.com" + path,
                                         headers={"x-api-key": api_key, "Accept": "application/json"})
        try:
            with opener.open(request, timeout=40) as response:
                assert response.status == 200, "Official API did not return 200"
                return json.load(response)
        except urllib.error.HTTPError as error:
            raise AssertionError("Official API returned HTTP " + str(error.code)) from None

    spec = upstream("/swagger/v1/swagger.json")
    official_mod = upstream("/v1/mods/555295")["data"]
    official_file = upstream("/v1/mods/555295/files?pageSize=1&index=0")["data"][0]
    for name, local, remote in [("Mod", mod, official_mod), ("File", file, official_file)]:
        schema = spec["components"]["schemas"][name]
        validate_schema(local, schema, spec, name)
        assert set(remote) <= set(local), "Observed official fields missing from " + name
    for path in ["/v1/games/432", "/v1/categories?gameId=432&classesOnly=false",
                 "/v1/categories?gameId=432&classesOnly=true", "/v1/categories?gameId=432&classId=6",
                 "/v1/games/432/version-types", "/v1/games/432/versions", "/v2/games/432/versions"]:
        local, remote = cf.request("GET", path)["data"], upstream(path)["data"]
        assert local == remote, "Embedded snapshot differs from live catalog: " + path
    search = "/v1/mods/search?gameId=432&pageSize=2&sortField=4"
    default, ascending = upstream(search), upstream(search + "&sortOrder=asc")
    assert [x["id"] for x in default["data"]] == [x["id"] for x in ascending["data"]], "Official default name sorting changed"
    upstream("/v1/mods/search?gameId=432&pageSize=1&modLoaderType=4")
    passed("live official OpenAPI types/fields, seven catalog payloads, name sorting and loader-only search")


def run(args):
    root = args.runtime_root.resolve()
    root.mkdir(parents=True, exist_ok=True)
    password = secrets.token_urlsafe(24)
    username = "cf_" + secrets.token_hex(4)
    api_key = os.environ.get("CURSEFORGE_API_KEY", "") if args.live else ""
    sensitive = [password] + ([api_key] if api_key else [])
    runtime = Runtime(args.exe, root, sensitive)
    try:
        runtime.start()
        admin = Client(runtime.base, sensitive)
        admin.request("POST", "/api/v1/bootstrap", {"setup_token": runtime.setup_token,
                      "username": username, "password": password}, expected=201)
        admin.login(username, password)
        main = make_project(admin, "cf-main", "Zebra")
        pack = make_project(admin, "cf-datapack", "alpha", "datapack")
        private = make_project(admin, "cf-private", "Private")
        icon = png()
        data, content_type = multipart("icon.png", icon)
        admin.request("POST", f'/api/v1/projects/{main["id"]}/icon', data,
                      headers={"Content-Type": content_type})
        release, archive = upload_release(admin, main, "release.jar", "1.0.0")
        beta, _ = upload_release(admin, main, "beta.jar", "1.1.0", channel="beta")
        draft, _ = upload_release(admin, main, "draft.jar", "9.0.0", game="1.20.1")
        hidden, _ = upload_release(admin, private, "hidden.jar", "1.0.0")
        scope = [main["id"], pack["id"]]

        def client(name, actions, *, projects=None, limit=1000, ip=None):
            native, _ = token(admin, name, actions, scope if projects is None else projects, limit=limit, ip=ip)
            sensitive.append(native.bearer)
            return CompatibilityClient(runtime, sensitive, native.bearer)

        cf = client("CF reader", ["projects:read", "versions:read", "download"])
        projects_only = client("CF projects only", ["projects:read"])
        metadata_only = client("CF metadata only", ["projects:read", "versions:read"])
        download_only = client("CF download only", ["download"])
        limited = client("CF quota", ["projects:read", "versions:read", "download"], limit=1)
        wrong_ip = client("CF IP", ["projects:read"], ip=["198.51.100.7"])

        # Uploads publish normally. Model a pre-existing incomplete DB release only
        # while the process is stopped; no production database is ever touched.
        runtime.stop()
        with closing(sqlite3.connect(runtime.directory / "state" / "sourcebucket.db")) as db:
            with db:
                db.execute("UPDATE versions SET published=0 WHERE id=?", (draft["id"],))
                ids = {}
                for name, kind, native_id in [("private", "project", private["id"]),
                                               ("draft", "file", draft["id"]),
                                               ("hidden", "file", hidden["id"])]:
                    db.execute("INSERT INTO curseforge_ids(kind,native_id) VALUES(?,?)", (kind, native_id))
                    ids[name] = db.execute("SELECT numeric_id FROM curseforge_ids WHERE kind=? AND native_id=?",
                                           (kind, native_id)).fetchone()[0]
        runtime.start()
        anonymous = CompatibilityClient(runtime, sensitive)
        anonymous.request("GET", "/v1/games", expected=401)
        admin.request("GET", "/v1/games", expected=403)
        wrong_ip.request("GET", "/v1/games", expected=403,
                         headers={"CF-Connecting-IP": "198.51.100.7", "X-Forwarded-For": "198.51.100.7"})
        download_only.request("GET", "/v1/games", expected=403)
        cf.request("GET", "/v1/games", headers={"Authorization": "Bearer " + cf.key}, expected=401)
        bearer = Client(runtime.base, sensitive, cf.key)
        assert bearer.request("GET", "/v1/games")[0]["id"] == 432
        passed("API token required; sessions, spoofed IPs, missing actions and mixed credentials rejected")

        for path in ["/v1/games", "/v1/games/432", "/v1/games/432/version-types",
                     "/v1/games/432/versions", "/v2/games/432/versions",
                     "/v1/categories?gameId=432", "/v1/categories?gameId=432&classesOnly=false"]:
            assert cf.request("GET", path)["data"], "Empty catalog"
        classes = cf.request("GET", "/v1/categories?gameId=432&classesOnly=true")["data"]
        assert all(x["isClass"] for x in classes), "classesOnly returned nonclasses"
        categories = cf.request("GET", "/v1/categories?gameId=432&classId=6")["data"]
        assert categories and all(x["classId"] == 6 and x["id"] != 6 for x in categories)
        passed("official game, category, class and V1/V2 version catalog shapes")

        search = "/v1/mods/search?gameId=432&sortField=4"
        result = cf.request("GET", search)
        assert [x["name"] for x in result["data"]] == ["alpha", "Zebra"], "Default name sort or project scope failed"
        assert result["pagination"] == {"index": 0, "pageSize": 50, "resultCount": 2, "totalCount": 2}
        assert [x["name"] for x in cf.request("GET", search + "&sortOrder=desc")["data"]] == ["Zebra", "alpha"]
        by_slug = {x["slug"]: x for x in result["data"]}
        mod, data_pack = by_slug["cf-main"], by_slug["cf-datapack"]
        assert mod["classId"] == 6 and data_pack["classId"] == 6945
        mod_id = mod["id"]
        assert type(mod_id) is int and 0 < mod_id < 2 ** 31
        path = f"/v1/mods/{mod_id}"
        assert len(mod["latestFiles"]) == 2, "Draft leaked via latestFiles"
        assert len(projects_only.request("GET", path)["data"]["latestFiles"]) == 0
        cf.request("GET", f'/v1/mods/{ids["private"]}', expected=404)
        assert cf.request("GET", "/v1/mods/search?gameId=432&modLoaderType=4")["pagination"]["totalCount"] == 1
        assert cf.request("GET", "/v1/mods/search?gameId=432&gameVersion=1.20.1")["data"] == []
        assert cf.request("GET", "/v1/mods/search?gameId=432&classId=6945")["data"][0]["id"] == data_pack["id"]
        assert cf.request("GET", "/v1/mods/search?gameId=432&slug=cf-main")["data"][0]["id"] == mod_id
        query = urllib.parse.urlencode({"gameId": 432, "gameVersions": '["1.21.1"]', "modLoaderTypes": "[4]", "categoryIds": "[6]"})
        assert len(cf.request("GET", "/v1/mods/search?" + query)["data"]) == 1
        for base in ["/v1/games", search, path + "/files"]:
            separator = "&" if "?" in base else "?"
            empty = cf.request("GET", base + separator + "index=9999&pageSize=1")
            assert empty["data"] == [] and empty["pagination"]["resultCount"] == 0
        for query in ["pageSize=0", "pageSize=51", "index=-1", "index=9999&pageSize=2", "sortField=14", "modLoaderType=99"]:
            cf.request("GET", "/v1/mods/search?gameId=432&" + query, expected=400)
        passed("numeric IDs, datapacks, project allowlists, actual release filters, sorting and pagination bounds")

        files = cf.request("GET", path + "/files?modLoaderType=4")
        assert files["pagination"]["totalCount"] == 2
        file = next(x for x in files["data"] if x["fileName"] == "release.jar")
        file_id = file["id"]
        file_path = path + f"/files/{file_id}"
        assert file["modId"] == mod_id and file["releaseType"] == 1 and file["isAvailable"] is True
        assert file["fileLength"] == len(archive) and file["gameVersions"] == ["1.21.1", "Fabric"]
        assert file["hashes"] == [{"algo": 1, "value": hashlib.sha1(archive).hexdigest()}], "SHA1/MD5 enum mismatch"
        assert cf.request("GET", file_path)["data"] == file
        assert len(cf.request("GET", path + "/files?releaseTypes=2")["data"]) == 1
        assert cf.request("GET", path + "/files?gameVersion=1.20.1")["data"] == []
        for hidden_id in [ids["draft"], ids["hidden"]]:
            for suffix in ["", "/download-url", "/changelog"]:
                cf.request("GET", path + f"/files/{hidden_id}" + suffix, expected=404)
        projects_only.request("GET", path + "/files", expected=403)
        description = cf.request("GET", path + "/description")["data"]
        assert "&lt;script&gt;" in description and "<script>" not in description
        assert cf.request("GET", path + "/description?raw=true")["data"] == "Notes <script>\nSecond line"
        assert "&lt;script&gt;" in cf.request("GET", file_path + "/changelog")["data"]
        image_path = urllib.parse.urlsplit(mod["logo"]["url"]).path
        image, headers, _ = cf.request("GET", image_path, raw=True)
        assert image == icon and headers.get("Content-Type") == "image/png"
        passed("published-only detail/latest/filter paths, SHA1 enum, escaped descriptions, changelogs and protected icon")

        mods = cf.request("POST", "/v1/mods", {"modIds": [mod_id, ids["private"]], "filterPcOnly": True})
        assert [x["id"] for x in mods["data"]] == [mod_id]
        bulk = cf.request("POST", "/v1/mods/files", {"fileIds": [file_id, ids["draft"], ids["hidden"]], "signResponse": False})
        assert [x["id"] for x in bulk["data"]] == [file_id]
        for target, body in [("/v1/mods", {"modIds": []}), ("/v1/mods", {"modIds": [2 ** 31]}),
                             ("/v1/mods", {"modIds": [mod_id] * 51}),
                             ("/v1/mods/files", {"fileIds": [file_id], "signResponse": True})]:
            cf.request("POST", target, body, expected=400)
        passed("official bulk bodies, int32/size limits and draft/private omission")

        download_url = cf.request("GET", file_path + "/download-url")["data"]
        parsed = urllib.parse.urlsplit(download_url)
        assert f"{parsed.scheme}://{parsed.netloc}" == runtime.base and download_url == file["downloadUrl"]
        anonymous.request("GET", parsed.path, expected=401)
        metadata_only.request("GET", parsed.path, expected=403)
        metadata_only.request("GET", file_path + "/download-url", expected=403)
        downloaded, _, _ = cf.request("GET", parsed.path, raw=True)
        assert downloaded == archive, "Download bytes differ"
        limited.request("GET", file_path + "/download-url")
        limited.request("GET", file_path + "/download-url", expected=429)
        passed("same-origin authorized download with real byte/hash verification and once-per-request quota")

        if args.live:
            compare_live(cf, mod, file, api_key)
        runtime.stop()
        runtime.start()
        assert cf.request("GET", path)["data"]["id"] == mod_id
        assert cf.request("GET", file_path)["data"]["id"] == file_id
        for target, expected in [("/v1/missing", 404), ("/v2/missing", 404), ("/v1/games/1", 404)]:
            cf.request("GET", target, expected=expected, headers={"Accept": "text/html"})
        cf.request("DELETE", path, expected=405)
        assert admin.request("GET", "/api/v1/projects"), "Native API regressed"
        page, headers, _ = admin.request("GET", "/app/projects", headers={"Accept": "text/html"}, raw=True)
        assert "text/html" in headers.get("Content-Type", "") and b"<html" in page.lower()
        passed("restart preserves IDs/tokens; unknown routes stay JSON; native API and embedded UI remain available")
        log = (runtime.directory / "process.log").read_bytes()
        assert all(secret.encode() not in log for secret in sensitive), "Process log contains a secret"
    finally:
        runtime.cleanup()
    passed("private runtime and credentials removed; production data untouched")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--exe", type=Path, required=True)
    parser.add_argument("--runtime-root", type=Path,
                        default=Path(__file__).resolve().parents[2] / ".snow" / "smoke")
    parser.add_argument("--live", action="store_true")
    run(parser.parse_args())


if __name__ == "__main__":
    main()
