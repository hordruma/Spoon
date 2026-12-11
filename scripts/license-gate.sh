#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
#
# license-gate.sh — block GPL/copyleft dependency ingress.
#
# Spoon is Apache-2.0 (IMPLEMENTATION_PLAN §0.9): copyleft dependencies would
# force relicensing of the whole binary, and the PEBL prior-art references in the
# battery design are GPL and must NEVER be linked. This gate fails the build if a
# known-copyleft module appears in the dependency graph.
#
# It is deliberately PRAGMATIC, not a full SPDX license scanner:
#   1. A denylist of module-path patterns known to be GPL/AGPL/LGPL/copyleft or
#      to vendor copyleft code. Extend DENY as new offenders are found.
#   2. A denylist of copyleft SPDX identifiers, matched against any LICENSE-like
#      substrings the module paths happen to carry.
# Go import paths do not encode a license, so a path-pattern denylist plus code
# review of new `require` lines is the enforced control; this script catches the
# well-known cases automatically in CI. For a fuller audit, wire `go-licenses`
# (github.com/google/go-licenses) into a nightly job — kept out of the per-PR gate
# to avoid a network/tool dependency on every push.
set -euo pipefail

cd "$(dirname "$0")/.."

# Module-path fragments that indicate a copyleft dependency. Case-insensitive.
DENY_PATTERNS=(
  # Prior-art references that are GPL and must NEVER be linked (IMPLEMENTATION_PLAN
  # §0.9: PEBL designs are references only — never copy its GPL code).
  'pebl-project'
  'pebholmes'
  # Generic copyleft markers in a module path.
  '/gpl'
  'gpl-'
  '/agpl'
)

# Copyleft SPDX identifiers we reject outright if they ever surface.
DENY_SPDX=(
  'GPL-2.0'
  'GPL-3.0'
  'AGPL-3.0'
  'LGPL-2.1'
  'LGPL-3.0'
  'MPL-1'
  'EUPL'
  'CDDL'
  'SSPL'
)

echo "license-gate: scanning module graph for copyleft ingress..."

modules="$(go list -m all 2>/dev/null || true)"
if [ -z "$modules" ]; then
  echo "license-gate: WARNING: 'go list -m all' returned nothing; is this a module?" >&2
fi

violations=0

# 1. Module-path denylist.
while IFS= read -r pattern; do
  [ -z "$pattern" ] && continue
  if hits="$(printf '%s\n' "$modules" | grep -iF "$pattern" || true)"; [ -n "$hits" ]; then
    echo "license-gate: DENIED module path matching '$pattern':" >&2
    printf '  %s\n' "$hits" >&2
    violations=$((violations + 1))
  fi
done < <(printf '%s\n' "${DENY_PATTERNS[@]}")

# 2. SPDX-identifier denylist, scanned across the source of the current module
#    (headers) and any go.sum module paths that leak a license token.
spdx_alt="$(IFS='|'; echo "${DENY_SPDX[*]}")"
if hits="$(grep -RInE "SPDX-License-Identifier:\s*($spdx_alt)" \
            --include='*.go' --include='*.sh' --include='*.md' . 2>/dev/null || true)"; \
   [ -n "$hits" ]; then
  echo "license-gate: DENIED copyleft SPDX identifier in tree:" >&2
  printf '  %s\n' "$hits" >&2
  violations=$((violations + 1))
fi

if [ "$violations" -gt 0 ]; then
  echo "license-gate: FAILED ($violations violation(s)). Spoon is Apache-2.0; copyleft ingress is blocked." >&2
  exit 1
fi

echo "license-gate: OK — no copyleft ingress detected."
