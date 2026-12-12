#!/usr/bin/env python3
"""Exercise the built Go executable, its real SQLite/local storage, and embedded UI.

Requires Python Playwright and an installed Edge channel (or --browser-channel).
All generated credentials and runtime files are private, temporary, and removed.
No GitHub credential or contract server is used; provider network tests live in Go.
"""

import argparse
import hashlib
import http.cookiejar
import io
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
import zipfile


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Client:
    def __init__(self, base, sensitive, bearer=None):
        self.base = base
        self.sensitive = sensitive
        self.bearer = bearer
        self.csrf = ""
        self.cookies = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({}),
            urllib.request.HTTPCookieProcessor(self.cookies),
            NoRedirect(),
        )

    def request(self, method, path, body=None, *, expected=200, headers=None, raw=False):
        outgoing = {"Accept": "application/json"}
        if self.bearer:
            outgoing["Authorization"] = "Bearer " + self.bearer
        if method not in ("GET", "HEAD"):
            outgoing["Origin"] = self.base
            if self.csrf:
                outgoing["X-CSRF-Token"] = self.csrf
        if body is not None and not isinstance(body, bytes):
            body = json.dumps(body).encode()
            outgoing["Content-Type"] = "application/json"
        outgoing.update(headers or {})
        req = urllib.request.Request(self.base + path, body, outgoing, method=method)
        try:
            response = self.opener.open(req, timeout=15)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            data = response.read()
            status = response.status
            response_headers = response.headers
        allowed = (expected,) if isinstance(expected, int) else tuple(expected)
        display_path = "/api/v1/downloads/[redacted]" if path.startswith("/api/v1/downloads/") else path.split("?")[0]
        assert status in allowed, f"{method} {display_path}: HTTP {status}, expected {allowed}"
        # Never include response payloads in assertions: they can contain capabilities.
        for value in self.sensitive:
            assert value.encode() not in data, "HTTP response exposed a configured secret"
        if raw:
            return data, response_headers, status
        assert "application/json" in response_headers.get("Content-Type", ""), "API returned non-JSON"
        payload = json.loads(data)
        if 200 <= status < 300:
            assert "data" in payload and "error" not in payload, "Invalid success envelope"
            return payload["data"]
        assert "error" in payload, "Invalid error envelope"
        return payload

    def login(self, username, password):
        result = self.request("POST", "/api/v1/auth/login", {"username": username, "password": password})
        self.csrf = result["csrf_token"]
        assert self.csrf, "Login omitted CSRF token"
        cookie = next(cookie for cookie in self.cookies if cookie.name == "nsb_session")
        assert cookie.has_nonstandard_attr("HttpOnly"), "Session is not HttpOnly"
        assert cookie.get_nonstandard_attr("SameSite", "").lower() == "lax", "Session SameSite must match the Lax plus same-origin CSRF contract"


def passed(name):
    print("PASS " + name, flush=True)


def archive_bytes():
    output = io.BytesIO()
    with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED) as archive:
        archive.writestr("fabric.mod.json", json.dumps({
            "schemaVersion": 1, "id": "nsb_smoke", "version": "1.2.3",
            "name": "Real Fabric Smoke", "description": "Real executable integration fixture",
            "environment": "*", "license": "MIT", "authors": ["Smoke Test"],
            "depends": {"fabricloader": ">=0.16.0", "minecraft": "~1.21"},
        }))
        archive.writestr("assets/nsb_smoke/fixture.txt", "fixture, not executable mod code\n")
    return output.getvalue()


def multipart(archive):
    boundary = "NSBSmoke" + secrets.token_hex(12)
    output = bytearray()
    for name, value in {"channel": "release", "backend": "local", "changelog": "Real E2E"}.items():
        output.extend(f'--{boundary}\r\nContent-Disposition: form-data; name="{name}"\r\n\r\n{value}\r\n'.encode())
    output.extend(f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="fixture.jar"\r\nContent-Type: application/java-archive\r\n\r\n'.encode())
    output.extend(archive)
    output.extend(f"\r\n--{boundary}--\r\n".encode())
    return bytes(output), "multipart/form-data; boundary=" + boundary


class Runtime:
    def __init__(self, executable, root, sensitive):
        self.executable = executable.resolve(strict=True)
        self.directory = Path(tempfile.mkdtemp(prefix="nsb-exe-e2e-", dir=root))
        self.process = None
        self.log = None
        self.sensitive = sensitive
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            self.port = sock.getsockname()[1]
        self.base = f"http://127.0.0.1:{self.port}"
        self.setup_token = secrets.token_urlsafe(32)
        sensitive.append(self.setup_token)
        self.config = self.directory / ".env"
        self.config.write_text("\n".join([
            "NSB_HOST=127.0.0.1", f"NSB_PORT={self.port}", f"NSB_PUBLIC_URL={self.base}",
            "NSB_DATA_DIR=./state", "NSB_DB_PATH=./state/sourcebucket.db",
            "NSB_STORAGE_DIR=./state/blobs", "NSB_MAX_UPLOAD_MB=8",
            f"NSB_SETUP_TOKEN={self.setup_token}", "NSB_TRUSTED_PROXIES=",
            "NSB_CF_REQUIRE_TUNNEL=false", "NSB_CF_ACCESS_REQUIRE_EMAIL=false",
            "NSB_DEFAULT_STORAGE=local", "NSB_GITHUB_AUTH_MODE=none",
        ]) + "\n", encoding="utf-8")

    def start(self):
        env = {key: value for key, value in os.environ.items() if not key.startswith("NSB_")}
        self.log = (self.directory / "process.log").open("ab")
        self.process = subprocess.Popen(
            [str(self.executable), "-config", ".env"], cwd=self.directory,
            env=env, stdin=subprocess.DEVNULL, stdout=self.log, stderr=self.log,
        )
        deadline = time.monotonic() + 25
        while time.monotonic() < deadline:
            assert self.process.poll() is None, f"Go executable exited during startup ({self.process.returncode}); private log not printed"
            try:
                Client(self.base, self.sensitive).request("GET", "/healthz")
                return
            except (OSError, urllib.error.URLError):
                time.sleep(0.1)
        raise AssertionError("Go executable did not become healthy in 25 seconds")

    def stop(self):
        if self.process is not None:
            if self.process.poll() is None:
                self.process.terminate()
                try:
                    self.process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    self.process.kill()
                    self.process.wait(timeout=5)
            self.process = None
        if self.log is not None:
            self.log.close()
            self.log = None

    def cleanup(self):
        self.stop()
        shutil.rmtree(self.directory)


def token(admin, name, actions, projects, *, ip=None, limit=1000, expiry=None):
    result = admin.request("POST", "/api/v1/tokens", {
        "name": name, "actions": actions, "project_ids": projects,
        "ip_allowlist": ip or [], "rate_limit": limit,
        "expires_at": expiry or int(time.time()) + 600,
    }, expected=201)
    assert result["secret"].startswith("nsb_key_"), "Token secret missing"
    assert "secret" not in result["token"] and "hash" not in result["token"], "Token metadata exposed secret/hash"
    return Client(admin.base, admin.sensitive, result["secret"]), result["token"]["id"]


def link(admin, project_id, version_id, uses=1):
    result = admin.request("POST", "/api/v1/signed-links", {
        "project_id": project_id, "version_id": version_id,
        "expires_at": int(time.time()) + 600, "max_uses": uses,
    }, expected=201)
    parsed = urllib.parse.urlsplit(result["url"])
    assert f"{parsed.scheme}://{parsed.netloc}" == admin.base, "Signed URL has unexpected origin"
    assert parsed.path.startswith("/api/v1/downloads/"), "Signed URL has wrong route"
    return parsed.path, result["id"]


def browser_checks(runtime, username, password, project, fixture, channel, artifacts):
    from playwright.sync_api import expect, sync_playwright

    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(channel=channel, headless=True)
        try:
            context = browser.new_context(viewport={"width": 1440, "height": 1000})
            page = context.new_page()
            errors = []
            page.on("pageerror", lambda error: errors.append(str(error)))
            page.goto(runtime.base + "/login")
            page.wait_for_load_state("networkidle")
            assert page.get_by_role("heading", name="\u767b\u5f55\u6863\u6848\u5ba4", exact=True).is_visible(), "Embedded login UI did not render"
            page.locator('input[name="username"]').fill(username)
            page.locator('input[name="password"]').fill(password)
            page.locator('button[type="submit"]').click()
            page.wait_for_url("**/app")
            page.wait_for_load_state("networkidle")
            page.goto(runtime.base + "/app/projects")
            page.wait_for_load_state("networkidle")
            page.get_by_text(project["name"], exact=True).first.wait_for()
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "Desktop layout overflows horizontally"
            if artifacts:
                page.screenshot(path=str(artifacts / "desktop-projects.png"), full_page=True)
            page.goto(runtime.base + "/app/projects/" + project["id"])
            page.wait_for_load_state("networkidle")
            page.get_by_role("heading", name=project["name"], level=1, exact=True).wait_for()
            assert "1.2.3" in page.inner_text("body"), "Published fixture is absent from UI"

            page.goto(runtime.base + "/app/projects?new=1")
            page.wait_for_load_state("networkidle")
            page.locator('input[name="name"]').fill("Browser Real Archive")
            page.locator('input[name="slug"]').fill("browser-real-archive")
            page.locator('input[name="summary"]').fill("Created using the real embedded UI")
            with page.expect_response(lambda response: response.url == runtime.base + "/api/v1/projects" and response.request.method == "POST") as created:
                page.locator('button[type="submit"]').click()
            assert created.value.status == 201, "Browser project creation failed"
            browser_project = created.value.json()["data"]
            page.wait_for_url("**/app/projects/" + browser_project["id"])
            page.goto(runtime.base + "/app/projects/" + browser_project["id"] + "/publish")
            page.wait_for_load_state("networkidle")
            page.locator('input[type="file"]').set_input_files(str(fixture))
            page.locator('input[name="version_number"]').fill("browser-1.0")
            page.get_by_role("button", name="\u5b58\u50a8\u540e\u7aef", exact=True).click()
            page.get_by_role("option", name="\u672c\u5730\u52a0\u5bc6\u5b58\u50a8", exact=True).click()
            expect(page.locator('input[type="hidden"][name="backend"]')).to_have_value("local")
            version_url = runtime.base + "/api/v1/projects/" + browser_project["id"] + "/versions"
            with page.expect_response(lambda response: response.url == version_url and response.request.method == "POST") as uploaded:
                page.locator('button[type="submit"]').click()
            assert uploaded.value.status == 201, "Browser multipart upload failed"
            page.get_by_role("heading", name="\u6838\u5bf9\u5df2\u53d1\u5e03\u7248\u672c", exact=True).wait_for()
            assert uploaded.value.json()["data"]["sha512"] == hashlib.sha512(fixture.read_bytes()).hexdigest()
            page.get_by_role("button", name="\u786e\u8ba4\u6838\u5bf9\u5b8c\u6210", exact=True).click()
            page.get_by_role("heading", name="\u5df2\u53d1\u5e03\u7248\u672c\uff0c\u6838\u5bf9\u5b8c\u6210\u3002", exact=True).wait_for()
            versions = context.request.get(version_url).json()["data"]
            assert len(versions) == 1, "Browser confirmation duplicated the version"
            page.goto(runtime.base + "/app/tokens")
            page.wait_for_load_state("networkidle")
            assert "Token" in page.inner_text("body"), "Token page failed to render"
            page.goto(runtime.base + "/app/settings")
            page.wait_for_load_state("networkidle")
            assert not errors, "Desktop browser JavaScript error"
            context.close()
            mobile = browser.new_context(viewport={"width": 390, "height": 844}, is_mobile=True, device_scale_factor=2, has_touch=True)
            page = mobile.new_page()
            page.on("pageerror", lambda error: errors.append(str(error)))
            page.goto(runtime.base)
            page.wait_for_load_state("networkidle")
            assert page.get_by_role("heading").first.is_visible(), "Mobile landing did not render"
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "Mobile landing overflows horizontally"
            page.goto(runtime.base + "/login")
            page.wait_for_load_state("networkidle")
            page.locator('input[name="username"]').fill(username)
            page.locator('input[name="password"]').fill(password)
            page.locator('button[type="submit"]').click()
            page.wait_for_url("**/app")
            page.wait_for_load_state("networkidle")
            page.get_by_role("button", name="\u6253\u5f00\u5bfc\u822a", exact=True).click()
            page.get_by_role("navigation").wait_for(state="visible")
            expect(page.locator('.sidebar.is-open')).to_have_css('left', '0px')
            if artifacts:
                page.screenshot(path=str(artifacts / "mobile-navigation.png"), full_page=False)
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "Mobile app overflows horizontally"
            page.locator('.sidebar nav a[href="/app/projects"]').click()
            page.wait_for_url("**/app/projects")
            page.wait_for_load_state("networkidle")
            expect(page.locator('.sidebar')).to_have_css('left', '-250px')
            page.get_by_text(project["name"], exact=True).first.wait_for()
            if artifacts:
                page.screenshot(path=str(artifacts / "mobile-projects.png"), full_page=True)
            assert page.evaluate("document.documentElement.scrollWidth <= innerWidth"), "Mobile projects overflow horizontally"
            assert not errors, "Mobile browser JavaScript error"
            mobile.close()
        finally:
            browser.close()
    passed("real embedded UI: desktop login/create/Fabric upload/publish confirmation/tokens/settings and mobile login/navigation")


def run(args):
    sensitive = []
    username = "smoke_admin"
    password = "Smoke_" + secrets.token_urlsafe(22)
    sensitive.append(password)
    root = args.runtime_root or Path(tempfile.gettempdir())
    root.mkdir(parents=True, exist_ok=True)
    artifacts = args.artifacts.resolve() if args.artifacts else None
    if artifacts:
        artifacts.mkdir(parents=True, exist_ok=True)
    runtime = Runtime(args.exe, root, sensitive)
    try:
        runtime.start()
        public = Client(runtime.base, sensitive)
        boot = public.request("GET", "/api/v1/bootstrap/status")
        assert not boot["initialized"], "Fresh database already initialized"
        for path in ("/api/v1/projects", "/api/v1/tokens", "/api/v1/settings/github", "/api/v1/settings/runtime"):
            public.request("GET", path, expected=401)
        for path in ("/api/v1/bootstrap/status?setup_token=probe", "/.env", "/state/sourcebucket.db"):
            public.request("GET", path, expected=(200, 404), raw=True)
        setup = {"username": username, "password": password, "setup_token": runtime.setup_token}
        public.request("POST", "/api/v1/bootstrap", {**setup, "setup_token": "wrong-setup-token-value"}, expected=401)
        public.request("POST", "/api/v1/bootstrap", setup, expected=201)
        public.request("POST", "/api/v1/bootstrap", setup, expected=409)
        public.request("POST", "/api/v1/auth/login", {"username": username, "password": password}, expected=403, headers={"Origin": "https://attacker.invalid"})
        admin = Client(runtime.base, sensitive)
        admin.login(username, password)
        assert admin.request("GET", "/api/v1/auth/me")["csrf_token"] == admin.csrf
        passed("real exe boot, unauthorized 401, no HTTP setup-secret leak, one-time bootstrap, login origin and session cookie")

        project_input = {"slug": "real-fabric-smoke", "name": "Real Fabric Smoke", "summary": "E2E archive", "description": "Real Go process", "type": "mod", "icon": "", "tags": ["smoke"]}
        admin.request("POST", "/api/v1/projects", project_input, expected=403, headers={"X-CSRF-Token": ""})
        admin.request("POST", "/api/v1/projects", project_input, expected=403, headers={"Origin": "https://attacker.invalid"})
        project = admin.request("POST", "/api/v1/projects", project_input, expected=201)
        project_path = "/api/v1/projects/" + project["id"]
        other = admin.request("POST", "/api/v1/projects", {**project_input, "slug": "other-smoke", "name": "Other Smoke"}, expected=201)
        writer, _ = token(admin, "write-only", ["projects:write"], [project["id"]])
        writer.request("GET", project_path, expected=403)
        updated = writer.request("PATCH", project_path, {"summary": "Written using write-only scope"})
        assert updated["name"] == project["name"] and updated["summary"] == "Written using write-only scope"
        passed("session CSRF and project create/PATCH with write-only token")

        fixture = archive_bytes()
        fixture_path = runtime.directory / "fixture.jar"
        fixture_path.write_bytes(fixture)
        body, content_type = multipart(fixture)
        version = admin.request("POST", project_path + "/versions", body, expected=201, headers={"Content-Type": content_type})
        version_path = project_path + "/versions/" + version["id"]
        download_path = version_path + "/download"
        assert version["version_number"] == "1.2.3" and "fabric" in version["loaders"]
        assert version["sha1"] == hashlib.sha1(fixture).hexdigest()
        assert version["sha512"] == hashlib.sha512(fixture).hexdigest()
        assert version["size"] == len(fixture) and "storage" not in version
        for _ in range(2):
            assert admin.request("POST", version_path + "/publish", {})["id"] == version["id"]
        assert len(admin.request("GET", project_path + "/versions")) == 1
        downloaded, headers, _ = admin.request("GET", download_path, raw=True)
        assert downloaded == fixture and "attachment" in headers.get("Content-Disposition", "")
        passed("Fabric jar multipart upload, atomic publish/idempotent confirmation, metadata SHA1/SHA512 and exact download")

        downloader, download_id = token(admin, "download-only", ["download"], [project["id"]], ip=["127.0.0.1/32"])
        assert downloader.request("GET", download_path, raw=True)[0] == fixture
        downloader.request("GET", version_path, expected=403)
        downloader.request("GET", project_path, expected=403)
        meta, _ = token(admin, "metadata-only", ["projects:read", "versions:read"], [project["id"]])
        assert meta.request("GET", version_path)["id"] == version["id"]
        assert [item["id"] for item in meta.request("GET", "/api/v1/projects")] == [project["id"]]
        meta.request("GET", "/api/v1/projects/" + other["id"], expected=403)
        meta.request("GET", download_path, expected=403)
        empty, _ = token(admin, "empty-scope", ["projects:read", "download"], [])
        empty.request("GET", download_path, expected=403)
        empty_list = empty.request("GET", "/api/v1/projects", expected=(200, 403))
        if isinstance(empty_list, list):
            assert not empty_list, "Empty project scope exposed projects"
        wildcard, _ = token(admin, "explicit-all", ["projects:read"], ["*"])
        assert len(wildcard.request("GET", "/api/v1/projects")) == 2
        denied_ip, _ = token(admin, "denied-ip", ["download"], [project["id"]], ip=["192.0.2.0/24"])
        denied_ip.request("GET", download_path, expected=403, headers={"X-Forwarded-For": "192.0.2.1", "CF-Connecting-IP": "192.0.2.1"})
        passed("download-only, metadata-only, project whitelist, empty-deny, explicit wildcard and untrusted IP forwarding")

        expiring, _ = token(admin, "expires", ["download"], [project["id"]], expiry=int(time.time()) + 3)
        expiring.request("GET", download_path, raw=True)
        time.sleep(3.1)
        expiring.request("GET", download_path, expected=401)
        if time.time() % 60 > 57:
            time.sleep(4)
        limited, _ = token(admin, "rate-two", ["download"], [project["id"]], limit=2)
        limited.request("GET", download_path, raw=True)
        limited.request("GET", download_path, raw=True)
        limited.request("GET", download_path, expected=429)
        admin.request("DELETE", "/api/v1/tokens/" + download_id)
        downloader.request("GET", download_path, expected=401)
        token_list = admin.request("GET", "/api/v1/tokens")
        assert all("secret" not in item and "hash" not in item for item in token_list)
        passed("real token expiry, rate limiting, immediate revoke and metadata redaction")

        signed_path, _ = link(admin, project["id"], version["id"])
        assert public.request("GET", signed_path, raw=True)[0] == fixture
        public.request("GET", signed_path, expected=(401, 403))
        revoked_path, revoked_id = link(admin, project["id"], version["id"], uses=2)
        admin.request("DELETE", "/api/v1/signed-links/" + revoked_id)
        public.request("GET", revoked_path, expected=(401, 403))
        logout_path, _ = link(admin, project["id"], version["id"], uses=2)
        admin.request("POST", "/api/v1/auth/logout")
        admin.request("GET", "/api/v1/auth/me", expected=401)
        public.request("GET", logout_path, expected=(401, 403))
        admin.login(username, password)
        passed("single-use second-request denial, explicit link revoke, creator logout invalidates link/session")

        settings = admin.request("GET", "/api/v1/settings/runtime")
        settings["trusted_proxies"] = ["127.0.0.1/32"]
        settings["default_storage"] = "local"
        admin.request("PUT", "/api/v1/settings/runtime", settings)
        dummy_pat = "smoke-noncredential-" + secrets.token_urlsafe(22)
        sensitive.append(dummy_pat)
        github = {"auth_mode": "pat", "token": dummy_pat, "repo": "smoke-owner/private-fixture", "branch": "smoke-branch", "app_id": "", "installation_id": "", "private_key": ""}
        github_status = admin.request("PUT", "/api/v1/settings/github", github)
        assert github_status["token_configured"] and "token" not in github_status and "private_key" not in github_status
        github.pop("token")
        admin.request("PUT", "/api/v1/settings/github", github)
        assert admin.request("GET", "/api/v1/settings/github")["token_configured"]
        runtime.stop()
        database = runtime.directory / "state/sourcebucket.db"
        assert dummy_pat.encode() not in database.read_bytes(), "GitHub PAT stored as plaintext in SQLite"
        assert (runtime.directory / "state/.vault_keys").is_file(), "Generated vault keys were not persisted"
        runtime.start()
        assert public.request("GET", "/api/v1/bootstrap/status")["initialized"]
        admin.login(username, password)
        assert admin.request("GET", "/api/v1/settings/runtime")["trusted_proxies"] == ["127.0.0.1/32"]
        restored = admin.request("GET", "/api/v1/settings/github")
        assert restored["repo"] == "smoke-owner/private-fixture" and restored["branch"] == "smoke-branch" and restored["token_configured"]
        assert admin.request("GET", download_path, raw=True)[0] == fixture
        passed("runtime/GitHub write-only settings, omitted-secret preservation, vault persistence and restart recovery")
        # Remove the inert dummy provider secret before opening settings in a browser.
        admin.request("PUT", "/api/v1/settings/github", {"auth_mode": "none", "repo": "", "branch": "main", "app_id": "", "installation_id": ""})

        html, headers, _ = public.request("GET", "/", headers={"Accept": "text/html"}, raw=True)
        assert b"/assets/" in html and "text/html" in headers.get("Content-Type", "")
        assets = re.findall(rb'(?:src|href)="(/assets/[^\"]+)"', html)
        assert assets
        for asset in assets:
            assert public.request("GET", asset.decode(), raw=True)[0]
        assert public.request("GET", "/app/projects", headers={"Accept": "text/html"}, raw=True)[0] == html
        public.request("GET", "/assets/missing.js", expected=404, raw=True)
        admin.request("GET", "/api/v1/not-a-real-endpoint", expected=404)
        public.request("GET", "/api/v1/not-a-real-endpoint", expected=(401, 404))
        public.request("POST", "/not-an-api", {}, expected=(404, 405), raw=True)
        passed("embedded production JS/CSS, SPA navigation fallback, missing assets/API and POST boundaries")
        browser_checks(runtime, username, password, project, fixture_path, args.browser_channel, artifacts)

        saw_rate_limit = False
        for _ in range(80):
            body, _, status = public.request("POST", "/api/v1/auth/login", b"{", expected=(400, 429), headers={"Content-Type": "application/json"}, raw=True)
            if status == 429:
                saw_rate_limit = True
                break
        assert saw_rate_limit, "Malformed public login requests bypassed request-level rate limiting"
        passed("public malformed login requests are rate limited before credential parsing")
        print("LIMITATION no real GitHub/Cloudflare cloud credential was supplied; Go provider HTTP/storage tests cover those boundaries, not live-provider E2E", flush=True)
    finally:
        runtime.cleanup()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--exe", type=Path, required=True, help="Built host Go executable with real embedded web/dist")
    parser.add_argument("--runtime-root", type=Path, help="Private D-drive temporary directory; defaults to TEMP")
    parser.add_argument("--browser-channel", default="msedge", help="Installed Playwright Chromium browser channel")
    parser.add_argument("--artifacts", type=Path, help="Optional ignored screenshots directory; never put secrets or artifacts in Git")
    run(parser.parse_args())


if __name__ == "__main__":
    main()
