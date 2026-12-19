<img src="assets/nixmug.png" width="28" alt="" align="absmiddle"> &nbsp;[NixMug](../README.md) · [CLI](cli.md) · **Updates** · [Mac apps](apps.md)

# Checking for updates

Run `mug update` to see available releases, unexpected differences, and possible duplicates across your Mac. It does not install updates, edit your flake, switch a system generation, or change ownership of a package.

## Pick a scope

| Goal | Command |
| --- | --- |
| List managed CLI packages and flag PATH mismatches | `mug list` or `mug list codex rg` |
| Check tools in [one project](project-management.md) | `mug --project . update` |
| Inspect revisions and all executable paths | `mug list --verbose` or `mug list -v codex` |
| List detected software across managers | `mug list --all` |
| Check local records without contacting providers | `mug update --offline` |
| Check for updates and show items needing attention | `mug update` |
| Include matching and inconclusive results | `mug update --all` |
| Check several names | `mug update codex rg "Visual Studio Code"` |
| Inspect a managed product | `mug doctor "Example Studio"` |
| See every copy of one command | `mug doctor codex -v` |
| Include public npm and PyPI lookups | `mug update --registries` |
| Read the full result as JSON | `mug update --json` or `mug list --all --json` |

Use `--all` to include more items. Add `-v` to inspect the sources, build numbers and commands selected on your PATH for the items shown. For example, `mug update --all -v` combines both. `--json` always returns the full structured result.

Names can be package names, executable names, aliases, app names, bundle identifiers, or installed Cask tokens. Quote names that contain spaces. Use `mug list --all rg` to find a command across managers. For `mug update`, choose either `--all` or a list of names. Choose at most one of `--offline` and `--registries`.

## Inspect one product

`mug doctor NAME` checks the matching command, app and recovery records. For an app with a saved PKG, the application line shows the signed copy on disk. The recovery line shows the version you can restore. `mug list NAME` includes matching installer records. Use `mug update --offline NAME` for the broader inventory and `-v` to see identifiers and builds.

NixMug uses a recorded app location, the signing team and bundle identity to associate an app with a PKG. Receipt-only packages are searchable by receipt ID. An unverified app may still appear by its bundle ID so you can diagnose the failure. NixMug offers a recovery refresh only after verifying ownership. For App Store apps, `mug doctor NAME` checks that the registered app is installed and has no conflicting copies. Matching names can return several independent results. A match here never expands a removal, upgrade or restore.

For supported system extensions, NixMug compares the version and build bundled with the app to the active macOS registration and, when visible, the signed bundle at the process path. The extension may use different version numbers from the host app. A pending change or a version difference can be temporary. Check again after the app finishes updating. An optional extension can have no active registration. An unreadable or unverifiable extension bundle is a failed check. An ambiguous registration or pending change appears under `Review`.

These local checks use code signatures, `systemextensionsctl list` and executable paths from `ps`. They do not run the inspected programs, inspect their arguments, change services, or test network connectivity. A process path identifies a bundle on disk and cannot prove which code is in memory. Use `mug list --all --json NAME` or `mug update --offline --json NAME` for structured details. `mug doctor --json` is for the whole Mac. In inventory JSON, `extensions` belongs to the app. The installer retains its recovery `path` and `version`, with separate `application` and `installed` fields when available.

## Read the results

Run `mug doctor` for one local check before upgrading. It counts installed apps and recovery records separately, checks command links against the current session's PATH, and compares live and recorded app versions. `Fix` indicates a missing or invalid record or another failed check. `Review` includes expected differences such as an in-app update or a shell that selects a different executable. Only issues make the command exit with status 1. Use `mug doctor --json` for the same summary in scripts. For a full content check, run `mug backup verify`. A verified backup can still differ from the newer app on disk.

One item may represent a package, an app, an executable, or a flake input. Multiple records can describe the same software. Counts measure inventory entries.

| Signal | Meaning |
| --- | --- |
| Update available | A provider reports a newer version. For a Nix package inferred from the running environment, the result can differ from what your flake would build. |
| Difference from record | The installed app differs from the installer's receipt, or a locked input differs from the running system. An in-app update can put the local app ahead of its receipt. |
| Possible duplicate | More than one candidate shares a name, command, or bundle ID. Check the first match on `PATH`. Shell functions and aliases are outside this check. |
| Reference only | A name match suggests a possible source, such as a Homebrew Cask. This does not count as an available update. |
| Unknown or missing | The source, installed version, or comparison could not be verified. A failed lookup does not establish that the software is current. |
| Not supported on this system | The published App Store version has a macOS requirement the check could not satisfy. |

Use `mug app list -v` to compare installed and saved versions. Its additional checks cover running processes for apps registered from managed archives. A suggested DMG source still needs full verification before import.

## Coverage and network requests

`mug list --all` and `mug update --offline` use local information. Online checks can populate caches. To verify an updater configuration, NixMug may mount an existing pinned DMG read-only. If an app has no supported feed and its contents match the recorded copy, NixMug skips the mount. The latest version can still be unknown.

| Source | What the check uses |
| --- | --- |
| Saved PKGs | Local Nix roots and installed component receipts. A match is a reference. It makes no claim about the latest release. Use `mug pkg restore ID` for a full media check. |
| Managed CLI tools | The recorded nixpkgs attribute, revision, branch and version constraints. A custom flake package follows its declared output. A direct store path stays pinned. |
| Nix profiles, Home Manager, nix-darwin | Active profile links and store references. For Home Manager and nix-darwin, NixMug infers attributes from output names. Public nixpkgs versions are estimates for custom or pinned configurations. |
| Flakes | Selected inputs in `~/.config/nix/flake.lock` compared with the running nix-darwin and nixpkgs revisions. Comparing these inputs reads the lock only. Checking a CLI explicitly registered with `--flake` evaluates its package without writing the lock. |
| Homebrew | Receipts under standard prefixes and `HOMEBREW_PREFIX`. NixMug checks the [signed Cask index](https://formulae.brew.sh/api/cask.jws.json) and [official Formula API](https://formulae.brew.sh/docs/api/). A custom tap remains separate from a same-named official package. |
| Mac apps | Registered paths, `/Applications`, `~/Applications`, and up to two levels below them. Supported signed apps can supply Sparkle or Electron HTTPS feed URLs. Private updaters and login-required feeds may be unavailable. |
| App Store | A bundle ID and, when available, the Mac's regional setting go to the [Apple lookup API](https://developer.apple.com/library/archive/documentation/AudioVideo/Conceptual/iTuneSearchAPI/LookupExamples.html). NixMug does not see account purchase history or phased rollout eligibility. |
| Other CLI tools | Local metadata for npm, uv, Cargo, mise, and common user directories. Public crates.io packages can be checked by default. Local detection does not guarantee an online source. |

**Package-name privacy.** `--registries` sends npm package names to the public npm registry and uv package names to PyPI. Omit this option if you have private names. Review JSON and diagnostics before sharing them. They can include paths, bundle IDs, tool names, and version details.

## Apply a change

- For registered CLI tools, use `mug upgrade NAME...`. An exact pin stays fixed. An alias follows its recorded version constraint. [CLI updates and rollback](cli.md#updates-and-rollback)
- For software explicitly listed under [`providers`](cli.md#existing-providers), use `mug upgrade --external --dry-run` to preview commands. Remove `--dry-run` to review and confirm them. The original manager owns the installation and recovery.
- For self-updating apps, use the app's own updater. Run `mug app adopt --all` to review changes to recorded apps and installers. Add `--apply` to refresh verified recovery sources. [App workflows](apps.md#after-an-in-app-update)

## Exit codes and JSON

A completed check returns `0` even when updates are available or an individual result is unknown. A missing requested target or an inventory warning returns `1`. Invalid options return `2`. JSON includes `online`, `items`, and any `warnings`. The `items` array includes entries omitted by the default text summary.
