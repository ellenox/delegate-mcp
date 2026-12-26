#!/usr/bin/env bash
# Cross-compile static release binaries and checksums into dist/ for GitHub Releases.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/dist"
rm -rf "$OUT"
mkdir -p "$OUT"

TARGETS=(
  "linux amd64 delegate-mcp-linux-amd64"
  "linux arm64 delegate-mcp-linux-arm64"
  "darwin amd64 delegate-mcp-darwin-amd64"
  "darwin arm64 delegate-mcp-darwin-arm64"
  "windows amd64 delegate-mcp-windows-amd64.exe"
)

cd "$ROOT"
for entry in "${TARGETS[@]}"; do
  read -r goos goarch name <<< "$entry"
  echo "Building $name ($goos/$goarch)..."
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" go build -trimpath -ldflags="-s -w" -o "$OUT/$name" .
done

(cd "$ROOT" && tar -czf "$OUT/delegate-mcp-skills.tar.gz" skills/delegate-*)
(cd "$OUT" && sha256sum delegate-mcp-* > SHA256SUMS.txt)
echo "Release artifacts written to $OUT:"
ls -lh "$OUT"
