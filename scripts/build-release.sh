#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# build-release.sh — cross-compile the CGO-free Spoon CLI for every supported
# platform and stamp the version into the binary.
#
# Per IMPLEMENTATION_PLAN §6 R2 and §3.9: the CLI is a single static, cgo-free
# binary per platform, so it cross-compiles cleanly from one machine (see
# docs/RELEASING.md).
#
# Version resolution order:
#   1. $VERSION environment variable, if set.
#   2. `git describe --tags` (e.g. v0.3.1-2-gabc1234).
#   3. "0.0.0-dev" fallback.
# The version is injected via -ldflags -X into internal/ui/cli.version, matching
# the var the `spoon version` command prints (do not rename without updating both).
set -euo pipefail

cd "$(dirname "$0")/.."

MODULE="github.com/hordruma/spoon"
LDFLAG_VAR="${MODULE}/internal/ui/cli.version"
CMD="./cmd/spoon"
DIST="${DIST:-dist}"

VERSION="${VERSION:-}"
if [ -z "$VERSION" ]; then
  if VERSION="$(git describe --tags --always --dirty 2>/dev/null)"; then
    :
  else
    VERSION="0.0.0-dev"
  fi
fi

# Trim the module import path so the linker flag is unambiguous; -s -w strip the
# symbol table and DWARF for a smaller static binary.
LDFLAGS="-s -w -X ${LDFLAG_VAR}=${VERSION}"

# platform list: GOOS/GOARCH pairs. macOS is cross-compilable for the CLI because
# it is cgo-free.
PLATFORMS=(
  "linux/amd64"
  "linux/arm64"
  "darwin/amd64"
  "darwin/arm64"
  "windows/amd64"
)

echo "build-release: version=${VERSION}"
mkdir -p "$DIST"

for platform in "${PLATFORMS[@]}"; do
  goos="${platform%/*}"
  goarch="${platform#*/}"
  out="${DIST}/spoon-${VERSION}-${goos}-${goarch}"
  if [ "$goos" = "windows" ]; then
    out="${out}.exe"
  fi
  echo "build-release: building ${goos}/${goarch} -> ${out}"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "$LDFLAGS" -o "$out" "$CMD"
done

echo "build-release: done. Artifacts in ${DIST}/:"
ls -1 "$DIST"
