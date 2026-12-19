#!/usr/bin/env bash
set -euo pipefail

requested="${1:-}"
ver="$requested"
if [ -z "$ver" ]; then
  ver="$(awk '/^go[[:space:]]+[0-9]+/ { print $2; exit }' go.mod)"
fi
if [[ ! "$ver" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]]; then
  echo "Unable to determine Go version from go.mod" >&2
  exit 1
fi

version_ge() {
  [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n1)" = "$2" ]
}

version_ok() {
  if [ -n "$requested" ]; then
    [ "$1" = "$ver" ] # a shared Web build requires this exact patch version
  else
    version_ge "$1" "$ver"
  fi
}

# DNS/connect failures are usually transient. Bound both retries and each request.
go_curl() {
  curl -fsSL --retry 4 --retry-all-errors --connect-timeout 12 \
    --max-time 120 --retry-max-time 180 "$@"
}

if command -v go >/dev/null 2>&1; then
  cur="$(GOTOOLCHAIN=local go env GOVERSION 2>/dev/null | sed 's/^go//' || true)"
  if [ -n "$cur" ] && version_ok "$cur"; then
    echo "Using preinstalled Go ${cur} (requires >= ${ver})"
    if [ -n "${GITHUB_ENV:-}" ]; then
      echo "GOTOOLCHAIN=local" >> "$GITHUB_ENV"
      if [ -n "${RUNNER_TEMP:-}" ]; then
        echo "GOMODCACHE=${RUNNER_TEMP}/go-mod" >> "$GITHUB_ENV"
        echo "GOCACHE=${RUNNER_TEMP}/go-build" >> "$GITHUB_ENV"
      fi
    fi
    exit 0
  fi
fi

toolchain_dir="${RUNNER_TEMP:-${TMPDIR:-/tmp}}"
mkdir -p "$toolchain_dir"
stage="$(mktemp -d "$toolchain_dir/go-stage.XXXXXX")"
trap 'rm -rf -- "$stage"' EXIT

# Resolve 2-part version (e.g. 1.27) to latest patch release from go.dev.
if [[ "$ver" =~ ^[0-9]+\.[0-9]+$ ]]; then
  go_curl --output "$stage/versions.json" 'https://go.dev/dl/?mode=json'
  resolved="$(python3 -c '
import json, sys
prefix = "go" + sys.argv[1] + "."
for item in json.load(sys.stdin):
    v = item.get("version", "")
    if v.startswith(prefix):
        print(v[2:])
        break
' "$ver" < "$stage/versions.json")"
  if [[ ! "$resolved" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    echo "Failed to resolve latest Go ${ver}.x release" >&2
    exit 1
  fi
  ver="$resolved"
fi

case "$(uname -s)" in
  Linux) os="linux" ;;
  Darwin) os="darwin" ;;
  *) echo "Unsupported OS for setup-go.sh: $(uname -s)" >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64|amd64) arch="amd64" ;;
  arm64|aarch64) arch="arm64" ;;
  *) echo "Unsupported arch for setup-go.sh: $(uname -m)" >&2; exit 1 ;;
esac

dest="$toolchain_dir/go-toolchain-${ver}"
if [ ! -x "$dest/go/bin/go" ]; then
  # Do not stream a retry into tar: a partially transferred archive would
  # otherwise prefix the fresh attempt. Install only a fully extracted toolchain.
  url="https://dl.google.com/go/go${ver}.${os}-${arch}.tar.gz"
  echo "Downloading Go ${ver} (${os}/${arch})"
  go_curl --output "$stage/go.tar.gz" "$url"
  tar -xzf "$stage/go.tar.gz" -C "$stage"
  test "$(GOTOOLCHAIN=local "$stage/go/bin/go" env GOVERSION)" = "go$ver"
  rm -rf -- "$dest"
  mkdir -p "$dest"
  mv "$stage/go" "$dest/go"
fi

if [ -n "${GITHUB_PATH:-}" ]; then
  echo "$dest/go/bin" >> "$GITHUB_PATH"
fi
if [ -n "${GITHUB_ENV:-}" ]; then
  echo "GOTOOLCHAIN=local" >> "$GITHUB_ENV"
  if [ -n "${RUNNER_TEMP:-}" ]; then
    echo "GOMODCACHE=${RUNNER_TEMP}/go-mod" >> "$GITHUB_ENV"
    echo "GOCACHE=${RUNNER_TEMP}/go-build" >> "$GITHUB_ENV"
  fi
fi
export PATH="$dest/go/bin:$PATH"
export GOTOOLCHAIN=local
go version
