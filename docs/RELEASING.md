<!-- SPDX-License-Identifier: Apache-2.0 -->

# Releasing Spoon

This document describes how Spoon is built, evaluated, and distributed. It
implements the delivery decisions in `IMPLEMENTATION_PLAN.md` §3.9 (delivery /
cross-cutting), §6 R2 (static cross-compilation), and §0.9 (Apache-2.0
with a copyleft-blocking CI gate).

## One static binary per platform

Spoon ships as a single artifact: the **CLI** (`spoon`, `cmd/spoon`), which
includes the terminal desk. It is built with `CGO_ENABLED=0` as a **static
binary**, one per platform, and cross-compiles from a single machine.

The entire stack is **cgo-free** (pure-Go crypto, storage, tools, providers),
which is what makes that possible. This repository's release tooling
(`Makefile`, `scripts/build-release.sh`) builds exactly that binary.

## Versioning

The version is a single string stamped into the binary at link time via:

```
-ldflags "-X github.com/hordruma/spoon/internal/ui/cli.version=<VERSION>"
```

`internal/ui/cli.version` defaults to `0.0.0-dev` and is printed by
`spoon version`. Both the `Makefile` and `scripts/build-release.sh` resolve
`VERSION` in this order:

1. the `VERSION` environment variable / make variable, if set;
2. `git describe --tags --always --dirty` (e.g. `v0.3.1-2-gabc1234`);
3. `0.0.0-dev` as a fallback.

## Local development

```sh
make build        # host-only: build bin/spoon and bin/spoon-eval for this machine
make release      # cross-compile the CGO-free CLI for all platforms into dist/
make install      # go install the CLI with the version stamped in
make run          # build and run the CLI (pass args via ARGS="run ...")
make test         # go test ./...
make vet          # go vet ./...
make fmt          # gofmt -w .
make fmt-check    # fail if anything is unformatted
make tidy-check   # fail if go.mod / go.sum are not tidy
make eval         # run the offline evaluation harness
make license-gate # block GPL/copyleft ingress
make check        # the full local gate: fmt-check + vet + test + license-gate + eval
make all          # check + build
make clean        # remove bin/ and dist/
make help         # list documented targets
```

`bin/` (host builds) and `dist/` (release builds) are build outputs and are
gitignored.

## Cutting a release

1. Ensure `main` is green in CI and `make check` passes locally.
2. Tag the release: `git tag v1.2.3 && git push origin v1.2.3`.
3. Build the cross-platform CLI binaries:

   ```sh
   make release                 # uses git-describe for VERSION
   # or pin explicitly:
   VERSION=v1.2.3 make release
   ```

   This runs `scripts/build-release.sh`, which cross-compiles the CGO-free CLI
   for:

   - `linux/amd64`, `linux/arm64`
   - `darwin/amd64`, `darwin/arm64`
   - `windows/amd64`

   Output lands in `dist/` as `spoon-<version>-<os>-<arch>[.exe]`, built with
   `-trimpath` and `-s -w` (stripped) for reproducible, compact static binaries.

4. Attach the `dist/` artifacts to the GitHub release. (CI also uploads them as a
   build artifact on every run of the `cross-build` job — see below.)

## Continuous integration

`.github/workflows/ci.yml` runs on every push to `main` and every pull request.
It has three jobs, all cgo-free (`CGO_ENABLED=0`):

- **build-test** — `gofmt` check (fails if unformatted), `go build ./...`,
  `go vet ./...`, `go test ./...`, and the **offline eval harness**
  (`go run ./cmd/spoon-eval`).
- **license-gate** — runs `scripts/license-gate.sh` (see below).
- **cross-build** — runs `scripts/build-release.sh` and uploads the CLI binaries
  as a build artifact, so every PR proves the CLI still cross-compiles for all
  targets.

## The evaluation harness

The eval harness (`internal/eval`, driven by `cmd/spoon-eval`) is a
SWE-bench-style capability check (IMPLEMENTATION_PLAN §3.9). Each fixture is a
`Task`: a set of workspace files, a prompt, and a `Check` predicate that must go
from failing to passing once the agent has done its work (SWE-bench's
FAIL_TO_PASS gating idea).

- **Offline (CI default):** fixtures are driven by a `ScriptedProvider` — canned,
  deterministic tool calls — so they run with **no API key and no network**. This
  is what CI executes on every push/PR. `spoon-eval` exits non-zero if any task
  fails, so it gates the pipeline.
- **Live (planned):** no live-provider eval mode exists today.
  `eval.OfflineTasks()` exposes the task definitions as an extension point so a
  real-provider runner could be built on them, but nothing consumes it yet.

`spoon-eval` writes a JSON report (`--out report.json`) with a per-task pass/fail
verdict, a diagnostic detail string, and an aggregate score. Grow the suite by
adding scenarios in `internal/eval/fixtures.go`; the `Runner` and `Check`
machinery do not change.

## License gate (Apache-2.0, block copyleft)

Spoon is **Apache-2.0** (`IMPLEMENTATION_PLAN` §0.9). A copyleft dependency would
force relicensing of the whole binary, and the PEBL battery designs referenced as
prior art are **GPL and must never be linked or copied**.

`scripts/license-gate.sh` enforces this pragmatically (it is a targeted denylist,
not a full SPDX scanner):

1. A **module-path denylist** matched against `go list -m all` — catches the
   PEBL prior-art modules and generic `gpl`/`agpl` path markers.
2. A **copyleft SPDX-identifier denylist** blocking exactly these ids:
   `GPL-2.0`, `GPL-3.0`, `AGPL-3.0`, `LGPL-2.1`, `LGPL-3.0`, `MPL-1`, `EUPL`,
   `CDDL`, `SSPL` — scanned across the tree's `*.go`, `*.sh`, and `*.md` files
   only.

The gate **fails the build** on any hit. Because Go import paths don't encode a
license, the enforced control is this automated denylist **plus code review of
every new `require` line**. For a deeper periodic audit, wire
[`go-licenses`](https://github.com/google/go-licenses) into a nightly job — it is
kept out of the per-PR gate to avoid a network/tool dependency on every push.
Extend the `DENY_PATTERNS` / `DENY_SPDX` lists in the script as new offenders are
found.
