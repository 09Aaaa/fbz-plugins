#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

go_binary=${GO_BINARY:-go}
if ! command -v "$go_binary" >/dev/null && [[ -x /opt/homebrew/bin/go ]]; then
  go_binary=/opt/homebrew/bin/go
fi

if [[ $# -gt 1 || (${1:-} != "" && ${1:-} != "--host") ]]; then
  printf 'Usage: %s [--host]\n' "$0" >&2
  exit 2
fi

mkdir -p bin
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" "$go_binary" build -trimpath -ldflags="-s -w" \
    -o "bin/fbz-aiying-linux-$arch" ./cmd/fbz-aiying
done

if [[ ${1:-} == --host ]]; then
  CGO_ENABLED=0 "$go_binary" build -trimpath -ldflags="-s -w" -o bin/fbz-aiying-host ./cmd/fbz-aiying
fi
