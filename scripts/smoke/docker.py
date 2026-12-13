#!/usr/bin/env python3
"""Smoke-test a built image with isolated Compose resources and no cloud credentials."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time

from e2e import Client, archive_bytes, multipart, passed


ROOT = Path(__file__).resolve().parents[2]


def docker(*args, env, capture=False):
    result = subprocess.run(
        ["docker", *args], cwd=ROOT, env=env, check=False,
        stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
    )
    if result.returncode != 0:
        # Container configuration and logs may contain one-time credentials.
        raise RuntimeError("Docker command failed; private output not printed")
    return result.stdout.strip() if capture else None


def run(args):
    project = "nsb-smoke-" + secrets.token_hex(6)
    env = {key: value for key, value in os.environ.items()
           if not key.startswith(("NSB_", "COMPOSE_"))}
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    base = f"http://127.0.0.1:{port}"
    username, password = "docker-admin", secrets.token_urlsafe(24)
    env.update(NSB_PUBLIC_URL=base, NSB_PUBLISHED_PORT=str(port),
               NSB_INIT_ADMIN_USER=username, NSB_INIT_ADMIN_PASS=password)
    sensitive = [password]
    with tempfile.TemporaryDirectory(prefix="nsb-docker-config-") as directory:
        private = Path(directory)
        config = private / "empty.env"
        config.write_text("", encoding="utf-8")
        override = private / "override.json"
        override.write_text(json.dumps({"services": {"sourcebucket": {"image": args.image}}}), encoding="utf-8")
        compose = ["compose", "--project-name", project, "--env-file", str(config),
                   "-f", str(ROOT / "compose.yaml"), "-f", str(override)]

        def command(*values, capture=False):
            return docker(*compose, *values, env=env, capture=capture)

        def container_id():
            value = command("ps", "--quiet", "sourcebucket", capture=True)
            assert value, "Compose service is not running"
            return value

        def inspect():
            return json.loads(docker("inspect", container_id(), env=env, capture=True))[0]

        def wait_healthy():
            deadline = time.monotonic() + 90
            while time.monotonic() < deadline:
                state = inspect()["State"]
                assert state["Running"], "Container exited; private logs not printed"
                if state.get("Health", {}).get("Status") == "healthy":
                    return
                time.sleep(1)
            raise AssertionError("Container did not become healthy")

        try:
            command("config", "--quiet")
            command("up", "--detach", "--no-build", "--wait", "--wait-timeout", "90")
            wait_healthy()
            info = inspect()
            assert info["Config"]["User"] == "10001:10001", "Container is not non-root"
            assert info["HostConfig"]["ReadonlyRootfs"], "Root filesystem is writable"
            assert "ALL" in info["HostConfig"]["CapDrop"], "Capabilities were not removed"
            assert info["HostConfig"]["PortBindings"]["8480/tcp"][0]["HostIp"] == "127.0.0.1", "Port is publicly exposed"
            passed("Docker healthy, non-root, read-only filesystem and loopback-only port")
            admin = Client(base, sensitive)
            admin.login(username, password)
            assert admin.request("GET", "/api/v1/settings/storage")["backends"] == ["local"], "Disconnected cloud offered"
            project_data = admin.request("POST", "/api/v1/projects", {
                "name": "Docker Persistence", "slug": "docker-persistence", "type": "mod",
                "summary": "Disposable container smoke fixture",
            }, expected=201)
            artifact = archive_bytes()
            body, content_type = multipart(artifact)
            version = admin.request("POST", f'/api/v1/projects/{project_data["id"]}/versions',
                                    body, headers={"Content-Type": content_type}, expected=201)
            assert version["sha512"] == hashlib.sha512(artifact).hexdigest(), "Upload hash mismatch"
            path = f'/api/v1/versions/{version["id"]}/download'
            content, headers, _ = admin.request("GET", path, raw=True)
            assert content == artifact and not headers.get("Location"), "Local file not self-hosted"
            partial, headers, _ = admin.request("GET", path, headers={"Range": "bytes=1-9"}, expected=206, raw=True)
            assert partial == artifact[1:10] and headers.get("Accept-Ranges") == "bytes", "Local Range unavailable"
            passed("Docker real login, upload, hash-verified download and Range")
            runtime = admin.request("GET", "/api/v1/settings/runtime")
            runtime.update(download_priority="cnb", auto_sync="off")
            admin.request("PUT", "/api/v1/settings/runtime", runtime)
            keys_before = docker("exec", container_id(), "sha256sum", "/data/.vault_keys", env=env, capture=True)
            # Remove first-start credentials and recreate, preserving only the named data volume.
            env.pop("NSB_INIT_ADMIN_USER")
            env.pop("NSB_INIT_ADMIN_PASS")
            command("up", "--detach", "--no-build", "--force-recreate", "--wait", "--wait-timeout", "90")
            wait_healthy()
            restored = Client(base, sensitive)
            restored.login(username, password)
            assert restored.request("GET", "/api/v1/settings/runtime")["download_priority"] == "cnb", "Runtime settings lost"
            content, _, _ = restored.request("GET", path, raw=True)
            assert content == artifact, "Version or file lost on recreation"
            keys_after = docker("exec", container_id(), "sha256sum", "/data/.vault_keys", env=env, capture=True)
            assert keys_before == keys_after, "Vault keys changed on recreation"
            passed("Docker recreate preserves admin, SQLite, local blobs, runtime settings and vault keys")
            assert docker("exec", container_id(), "test", "!", "-e", "/app/.env", env=env, capture=True) == "", "Host config included in image"
            passed("Docker image excludes host runtime configuration")
        finally:
            # The random project scopes cleanup to this script's containers and volume only.
            command("down", "--volumes", "--remove-orphans", "--timeout", "15")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", default="ni-sourcebucket:local", help="Already built runtime image")
    args = parser.parse_args()
    run(args)


if __name__ == "__main__":
    main()
