#!/usr/bin/env bash
set -Eeuo pipefail

# Resolve the repository from this script, not the caller's working directory.
root="$(CDPATH= cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
web="$root/web"
keep="$web/dist/.keep"
if [[ $# -gt 2 ]]; then
    printf 'Usage: bash scripts/build.sh [GOOS [GOARCH]]\n' >&2
    exit 2
fi
for command in node pnpm go; do
    command -v "$command" >/dev/null || { printf 'Required command not found: %s\n' "$command" >&2; exit 1; }
done
if [[ ! -f "$keep" ]]; then
    printf 'Missing tracked web/dist/.keep; restore the placeholder before building.\n' >&2
    exit 1
fi
keep_content="$(cat -- "$keep")"
restore_keep() {
    if [[ ! -f "$keep" ]]; then
        mkdir -p -- "$web/dist"
        printf '%s\n' "$keep_content" > "$keep"
    fi
}
trap restore_keep EXIT
trap 'printf "Build failed at line %s; no later build step was run.\n" "$LINENO" >&2' ERR

pnpm --dir "$root" install --frozen-lockfile
pnpm --dir "$web" run build
restore_keep
node "$root/scripts/check-dist.mjs"
pnpm --dir "$web" run test

export CGO_ENABLED=0 GOWORK=off
host_os="$(go env GOHOSTOS)"
host_arch="$(go env GOHOSTARCH)"
target_os="${1:-${GOOS:-$host_os}}"
target_arch="${2:-${GOARCH:-$host_arch}}"
if [[ ! "$target_os" =~ ^[a-z0-9]+$ || ! "$target_arch" =~ ^[a-z0-9]+$ ]]; then
    printf 'Target OS and architecture must be Go target names.\n' >&2
    exit 2
fi

# go -C allows arbitrary invocation directories without changing the caller.
GOOS="$host_os" GOARCH="$host_arch" go -C "$root" mod verify
GOOS="$host_os" GOARCH="$host_arch" go -C "$root" test -mod=readonly -count=1 ./...
name="ni-sourcebucket-$target_os-$target_arch"
if [[ "$target_os" == windows ]]; then name+='.exe'; fi
mkdir -p -- "$root/bin"
GOOS="$target_os" GOARCH="$target_arch" go -C "$root" build -mod=readonly -trimpath '-ldflags=-s -w' -o "$root/bin/$name" ./cmd/sourcebucket
printf 'Built self-contained binary: %s\n' "$root/bin/$name"
