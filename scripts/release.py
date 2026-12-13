"""Build a release from clean HEAD, or verify a downloaded set against HEAD."""

import argparse
import gzip
import hashlib
import io
import json
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
import zipfile


ROOT = Path(__file__).resolve().parents[1]
TARGETS = ("windows-amd64", "linux-amd64", "darwin-arm64")
MANIFEST = "SHA256SUM.txt"


def pack(archive, name, data):
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive, "x") as bundle:
            bundle.writestr(zipfile.ZipInfo(name), data, zipfile.ZIP_DEFLATED, compresslevel=9)
        return
    info = tarfile.TarInfo(name)
    info.size = len(data)
    info.mode = 0o755
    with gzip.GzipFile(archive, "xb", mtime=0) as output:
        with tarfile.open(fileobj=output, mode="w") as bundle:
            bundle.addfile(info, io.BytesIO(data))


def unpack(archive, name):
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as bundle:
            if bundle.namelist() != [name]:
                raise ValueError(f"Unexpected contents: {archive}")
            return bundle.read(name)
    with tarfile.open(archive, "r:gz") as bundle:
        member, = bundle.getmembers()
        if member.name != name or not member.isfile() or member.mode != 0o755:
            raise ValueError(f"Expected only executable {name} in {archive}")
        return bundle.extractfile(member).read()


def check_binary(data, name, target, revision):
    system, arch = target.split("-")
    with tempfile.TemporaryDirectory() as tmp:
        binary = Path(tmp) / name
        binary.write_bytes(data)
        metadata = subprocess.check_output(["go", "version", "-m", binary], text=True)
    settings = {line.strip() for line in metadata.splitlines()}
    required = {f"GOOS={system}", f"GOARCH={arch}", "CGO_ENABLED=0",
                f"vcs.revision={revision}", "vcs.modified=false"}
    if not {f"build\t{item}" for item in required} <= settings:
        raise ValueError(f"Wrong build settings or revision for {target} at {revision}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag")
    parser.add_argument("--verify", type=Path, metavar="DIR", help="check existing archives without rebuilding")
    args = parser.parse_args()
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", args.tag):
        parser.error("expected vX.Y.Z")
    for package in (ROOT / "package.json", ROOT / "web/package.json"):
        if json.loads(package.read_text(encoding="utf-8"))["version"] != args.tag[1:]:
            parser.error(f"{package} does not match {args.tag}")
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    output = args.verify or ROOT / "releases" / args.tag
    build = ["node", "scripts/build-app.mjs"]
    if not args.verify:
        if subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT):
            parser.error("release builds require a clean worktree")
        output.mkdir(parents=True, exist_ok=False)
        subprocess.run([*build, "--web-only"], cwd=ROOT, check=True)

    checksums = []
    expected = {MANIFEST}
    for target in TARGETS:
        system, arch = target.split("-")
        windows = system == "windows"
        name = "ni-sourcebucket.exe" if windows else "ni-sourcebucket"
        suffix = ".zip" if windows else ".tar.gz"
        archive = output / f"ni-sourcebucket-{args.tag}-{target}{suffix}"
        if not args.verify:
            subprocess.run([*build, "--server-only", "--os", system, "--arch", arch], cwd=ROOT, check=True)
            source = ROOT / "bin" / f"ni-sourcebucket-{target}{Path(name).suffix}"
            pack(archive, name, source.read_bytes())
        check_binary(unpack(archive, name), name, target, revision)
        digest = hashlib.sha256(archive.read_bytes()).hexdigest()
        checksums.append(f"{digest}  {archive.name}\n")
        expected.add(archive.name)

    manifest = output / MANIFEST
    content = "".join(checksums).encode("ascii")
    if not args.verify:
        manifest.write_bytes(content)
    if set(p.name for p in output.iterdir()) != expected or manifest.read_bytes() != content:
        raise ValueError("Release assets or SHA256SUM.txt do not match")
    print(f"Verified {args.tag} at {revision}")
    print(content.decode("ascii"), end="")


if __name__ == "__main__":
    main()
