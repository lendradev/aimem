#!/usr/bin/env bash
# Run a Go command with the right toolchain for this machine.
#
# The command runs in a podman container: the build must not write to the
# internal SSD, and the container keeps the toolchain and its caches on the
# external volume. The module cache and build cache are reused between runs,
# so dependencies are downloaded only once.
#
# The podman-sbx wrapper puts the image store on the external SSD. AIMEM_GO_RUNTIME
# can force "podman" or "host". AIMEM_GO_IMAGE picks the Go image.
#
# Usage:
#   ./scripts/go.sh build ./...
#   ./scripts/go.sh test ./...
#   ./scripts/go.sh vet ./...
#   ./scripts/go.sh run ./cmd/spike
#
# To run a shell snippet in the same sandbox, use the sh form:
#   ./scripts/go.sh sh -c 'go test ./... -count=1'
set -euo pipefail

PROJECT_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO_IMAGE="${AIMEM_GO_IMAGE:-golang:1.27.4-bookworm}"
GO_RUNTIME="${AIMEM_GO_RUNTIME:-podman}"

if [ "$#" -eq 0 ]; then
  echo "usage: $0 <go-subcommand> [args...]" >&2
  exit 2
fi

# The sh form runs an arbitrary command in the sandbox and is not prefixed
# with "go", because the caller writes the full command itself.
if [ "$1" = "sh" ]; then
  shift
  SANDBOX_CMD=(sh "$@")
else
  SANDBOX_CMD=(go "$@")
fi

if [ "$GO_RUNTIME" = "host" ]; then
  if ! command -v go >/dev/null 2>&1; then
    echo "go not found" >&2
    exit 1
  fi
  cd "$PROJECT_ROOT"
  exec "${SANDBOX_CMD[@]}"
fi

if ! command -v podman-sbx >/dev/null 2>&1; then
  echo "podman-sbx not found" >&2
  echo "install podman, or set AIMEM_GO_RUNTIME=host to build with a local Go toolchain" >&2
  exit 1
fi

case "$(uname -s)" in
  Darwin) DEFAULT_CACHE_ROOT="$HOME/Library/Caches/aimem-go" ;;
  *)      DEFAULT_CACHE_ROOT="${XDG_CACHE_HOME:-$HOME/.cache}/aimem-go" ;;
esac

# On this machine the build cache lives on the external volume so the Go
# toolchain does not write to the internal SSD. AIMEM_GO_CACHE still wins for
# anyone who wants a different location.
if [ -d /mnt/workstation ] && [ -w /mnt/workstation ]; then
  DEFAULT_CACHE_ROOT="/mnt/workstation/.cache/aimem-go"
fi

CACHE_ROOT="${AIMEM_GO_CACHE:-$DEFAULT_CACHE_ROOT}"

mkdir -p "$CACHE_ROOT/pkg/mod" "$CACHE_ROOT/pkg/sumdb" "$CACHE_ROOT/cache/go-build" "$CACHE_ROOT/tmp"

# The z option relabels the bind mounts for SELinux, which is enforcing on
# this machine. Without it the container cannot write the Go cache.
# keep-id maps the host uid into the container so the mounts stay writable
# without running as root.
podman-sbx external run --rm --name sbx-aimem-go \
  --userns=keep-id \
  --cap-drop=ALL --security-opt no-new-privileges --read-only \
  --memory 2g --cpus 2 --pids-limit 256 \
  --tmpfs /tmp:rw,exec,nosuid,nodev,size=512m,mode=1777 \
  --mount "type=bind,source=$CACHE_ROOT/pkg,target=/go/pkg,z" \
  --mount "type=bind,source=$CACHE_ROOT/cache/go-build,target=/go/.cache/go-build,z" \
  --mount "type=bind,source=$CACHE_ROOT/tmp,target=/gotmp,z" \
  -e HOME=/tmp -e GOPATH=/go -e GOMODCACHE=/go/pkg/mod -e GOCACHE=/go/.cache/go-build \
  -e GOTMPDIR=/gotmp -e GOFLAGS=-mod=mod \
  -e GOTELEMETRY=off -e XDG_CONFIG_HOME=/tmp/.config \
  -v "$PROJECT_ROOT":/w:z -w /w \
  "$GO_IMAGE" "${SANDBOX_CMD[@]}"
