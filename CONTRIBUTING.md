# Contributing to NixMug

NixMug targets Apple Silicon Macs. A useful bug report starts with the command you ran, the executable you expected, and the one your terminal selected.

## Report a problem

1. Include your macOS version, architecture, shell, and NixMug commit if known.
2. Give the smallest sequence that reproduces the problem and the actual exit code. For a path conflict, include the relevant lines from `mug doctor COMMAND`.
3. Remove usernames, home paths, credentials, private package names, internal hostnames, and signed URL parameters. Inventory JSON, npm configuration, and lock files can reveal more than the command you ran.

Use [GitHub Issues](https://github.com/Twil3akine/nixmug/issues) for ordinary bugs. For suspected vulnerabilities, follow the [security policy](SECURITY.md).

## Project layout

[main.go](main.go) passes arguments and the exit code between the shell and [internal/cli](internal/cli). Run `go test ./...` from the root to include every package.

| Where to look | What it handles |
| --- | --- |
| [internal/cli](internal/cli) | Commands, CLI package state, links, and the combined inventory |
| [internal/nix](internal/nix) | Nix detection, setup, command execution, and nixpkgs revision lookup |
| [internal/macapp](internal/macapp) | App installs, restore records, and update feeds |
| [internal/cask](internal/cask) | Signed Homebrew metadata and compatible disk images |
| [internal/macos](internal/macos) | Native macOS operations and fallbacks when cgo is disabled |
| [apps](apps) | Personal catalog format and verification rules. Use fictional test data only |

Tests live beside the code they cover. Shared test helpers live in [internal/testfixture](internal/testfixture).

## Build and test

Use Go 1.22 or later and Apple's command line tools. A local build can run directly from a checkout.

```sh
go build -o ./mug .
./mug help
go test -count=1 ./...
go test -race -count=1 ./...
CGO_ENABLED=0 go test -count=1 ./...
go vet ./...
sh tests/install.sh
git diff --check
```

On macOS 26.2, Go 1.22.12 can produce test binaries that fail to start with `missing LC_UUID load command`. [Go 1.24 and later](https://go.dev/doc/go1.24#linker) include the identifier by default. If you need to test with Go 1.22.12, run `CGO_ENABLED=1 go test -count=1 -ldflags=-linkmode=external ./...` to use Apple's linker.

Format changed Go files with `gofmt`. Keep unrelated changes out of the diff. The cgo-disabled tests cover fallback paths. Test signing, quarantine, running-app identity, and bundle exchange on macOS with cgo enabled.

The installer test simulates a GitHub checkout locally and builds the real CLI in a temporary home. It checks cleanup after a failed download, isolation from the caller's working directory, and preservation of the existing binary after a failed rebuild.

For a local CLI smoke test, use a temporary home and an existing working Nix installation. Avoid putting the host's `~/.local/bin` on the test path. In a fresh directory, install `ripgrep`, open another shell using the same temporary home, and run `rg --version`. Confirm that `mug doctor rg` selects the test link, `mug sync` can repair a missing managed link, and `mug remove ripgrep` leaves unrelated files intact. If the environment already supplies `rg`, test the refusal to overwrite it.

## Linux arm64 checks in OrbStack

An isolated container can test the Go logic without mounting the checkout or the Mac's Nix store. This optional example assumes that the `ubuntu:24.04` arm64 image is already available locally. Run it from the repository root in a POSIX shell.

```sh
(
  set -eu
  work=$(mktemp -d)
  container=
  cleanup() {
    if [ -n "$container" ]; then
      docker --context orbstack rm -f "$container" >/dev/null
    fi
    rm -rf "$work"
  }
  trap cleanup EXIT
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o "$work/" ./...
  container=$(docker --context orbstack create --pull=never --init --network none \
    --platform linux/arm64 ubuntu:24.04 /bin/sh -ec '
      for suite in /tmp/*.test; do
        echo "$suite"
        "$suite"
      done')
  docker --context orbstack cp "$work/." "$container":/tmp/
  docker --context orbstack start -a "$container"
  test "$(docker --context orbstack inspect -f '{{.State.ExitCode}}' "$container")" = 0
)
```

This check runs the test binaries for every package with tests. Real Nix resolution needs a separate environment with Nix and access to its inputs. Linux does not exercise Apple's native app APIs.

## Before submitting a change

Use the [pull request template](.github/pull_request_template.md) to explain the effect on users, any compatibility risks and what you tested. The [macOS workflow](.github/workflows/ci.yml) verifies modules, checks Go code, runs the tests and exercises the installer. Version tags also trigger a local packaging check on the runner. Releases are published separately.

- Include a regression test for the failure you fixed. Use a temporary home and fixtures for destructive paths. Do not run the real Nix installer in a test.
- Keep the CLI and its diagnostics in English. Preserve JSON keys and the ability to read existing records. Include an explicit migration plan if a storage format changes.
- Treat an unchecked source, an ambiguous version, and a failed lookup as distinct from a confirmed match.
- Preserve existing files, recovery data, and user control over migrations. Test a refusal or failed verification as well as the successful path.
- Check [the current constraints](REQUIREMENTS.md) and [app catalog requirements](apps/README.md) when adding a provider. Explain the input format, trust checks, network requests, and behavior on failure.
- Update the relevant guide and verify each example on the platform it targets.

## Release format

On an Apple Silicon Mac, use `sh scripts/package-release.sh /path/to/new-directory` from a clean tagged checkout. Confirm the tag matches `sourceVersion`. Verify the executable with `mug version` in a test home. Package and review `install.sh`, `nixmug-darwin-arm64`, `NOTICES.txt` and `SHA256SUMS` together. The generated script pins the exact release URL and digest. If you sign the executable separately, regenerate the digest and installer for the final bytes. The packaging script makes no changes on GitHub.

The release script includes `$GOROOT/LICENSE` in `NOTICES.txt`. Toolchains that omit that file use the [bundled Go license](scripts/GO_LICENSE.txt). When changing the release toolchain, compare the bundled text with the license for that exact [upstream Go release](https://github.com/golang/go/blob/go1.27.5/LICENSE).

Use the Git tag `vMAJOR.MINOR.PATCH` and the title `NixMug vMAJOR.MINOR.PATCH` for every release. Keep work in progress on branches. Set `sourceVersion` in `internal/cli/build.go` to the same version for source archives. Test a clean checkout of the tag in a temporary home and compare `mug version` with the tag and the first eight characters of the commit ID.

Use [GitHub Releases](https://github.com/Twil3akine/nixmug/releases) for shipped versions. Early milestones grouped features by development order. For example, [milestone v0.4](https://github.com/Twil3akine/nixmug/milestone/4) covered version selection and aliases, which shipped in [v0.2.0](https://github.com/Twil3akine/nixmug/blob/v0.2.0/docs/cli.md#versions-and-aliases).

Update the README release badge and the pinned download in the CLI guide when you change `sourceVersion`. The public Quick start always uses the latest release. For private releases, verify the assets using the authenticated download in the CLI guide. Check the reported build against the tag and refresh the example output in the README and CLI guide.

Write release notes in English. Use these level-two headings in order for every release.

| Heading | Include |
| --- | --- |
| Overview | What this release helps a user do. |
| Highlights | User-visible changes and concrete commands. |
| Install | Requirements and a copyable install command for this exact tag. |
| Verification | Platform, Go version, checks performed and untested operations. |
| Known limitations | Compatibility, migration and recovery boundaries. |
| Links | Tagged documentation, source, commit and a comparison with the previous release when available. |

## Before a public release

- Check the exact files, Git history, tag metadata, issues, and release notes that will become public. Look for personal email addresses, machine-specific paths, credentials, and private links.
- Check the repository URL in the installation steps, the issue tracker, and the HTTP user agent. Confirm that the support and private reporting channels are available.
- Test the installation steps in a clean environment on an Apple Silicon Mac. Verify `mug doctor`, `mug update --offline`, a CLI install, and recovery from a missing link.
- Recheck the Nix installer digest, the Homebrew verification key, and app metadata against their upstream sources. Include [LICENSE](LICENSE) and [third-party notices](THIRD_PARTY_NOTICES.md) in source distributions.
- Identify the tested revision and known limits in the release notes. If distributing binaries, document how users can verify each artifact.

## First-use and transfer trials

For a first-use trial, give someone unfamiliar with Nix the README and access to a release. Use a disposable account. Ask them to install NixMug, add and run ripgrep, preview registration of an existing Mac app and check what would move to another Mac. Have them predict each outcome before running the command. Note unexpected results, requests for help and the first unclear instruction. Stop before any unapproved system installation or app changes.

For a second-Mac trial, use a clean Apple Silicon Mac without Nix. Follow the [transfer guide](docs/transfer.md). Keep the source preview, version list and SHA-256 separately. Check the verified preview before applying. Compare executable paths and versions, a catalog app, a local copy, DMG, ZIP and PKG files. Confirm that archive-only apps stay uninstalled and survive re-export. Check npm, uv and Cargo restores twice, then repeat with conflicting versions in a separate home. Review login items individually and get consent before starting anything that can connect externally.

Record each outcome as restored, awaiting user action, excluded, failed or untested. Include the expected result, observed difference and next step. Redact private details and keep transfer contents out of reports.

## Verify public downloads

Once release assets are publicly accessible, test the README shortcut without credentials in a fresh home. Confirm that the installer and binary both download successfully. To check the exit status and reject an empty response before running the script, also test the command below.

```sh
sh -c 'script=$(curl -qfsSL https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh) && test -n "$script" && sh -c "$script"'
```
