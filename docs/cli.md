<img src="assets/nixmug.png" width="28" alt="" align="absmiddle"> &nbsp;[NixMug](../README.md) · **CLI** · [Updates](updates.md) · [Mac apps](apps.md)

# Managing CLI tools

By default NixMug keeps one set of packages per user, independent of the working directory. For a separate toolchain, use [`mug --project DIRECTORY`](project-management.md).

Use `mug version` to see the version and the first eight characters of the Git commit ID. A release build prints the tag followed by the abbreviated commit ID in parentheses. When Go reports a commit between tags, the CLI adds `untagged` inside the parentheses. A modified checkout adds `modified` inside the parentheses. Builds without Git metadata omit the commit ID.

## Install a release

On an Apple Silicon Mac running macOS 13 or later, run this command in Terminal to install or update NixMug. It uses the latest [release](https://github.com/Twil3akine/nixmug/releases/latest). You can start without Git, Go or Nix.

```sh
curl -fsSL https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh | zsh -f
```

The [installer](https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh) checks the binary against its embedded SHA-256 before installing it in your account. It leaves your shell files alone. The binary uses an ad hoc signature and has not been notarized by Apple.

Follow any PATH instructions the installer prints. If another program already uses `mug`, the installer keeps it. In that case, use `nixmug` in place of `mug` throughout this guide.

```sh
mug version
mug doctor
```

You can inspect your Mac now. Run [`mug setup`](#setting-up-nix) when you want to install CLI tools.

## Verify or install offline

Download `install.sh`, `nixmug-darwin-arm64`, `NOTICES.txt` and `SHA256SUMS` from the same [release](https://github.com/Twil3akine/nixmug/releases/latest). To install offline, copy those files to the other Mac. Open their directory in Terminal, review `install.sh` and run the following commands.

```sh
shasum -a 256 -c SHA256SUMS &&
sh install.sh
```

The checksum list covers the other three files. Stop if a check fails. These checks detect damaged files. The script, binary and checksums come from the same publisher. Follow the PATH instructions and check `mug version`.

## Upgrade or uninstall

To upgrade, rerun the [release installer](../README.md#quick-start) or install a newer release offline. Run `mug version` and `mug doctor` afterward. After upgrading, open a new fish session to pick up updated [completions](#fish-completions). If you enabled them for one session only, run `mug completion fish | source` in the new session.

To remove just the CLI installed by this script, first inspect `ls -l ~/.local/bin/mug ~/.local/bin/nixmug`. Remove only links that point to your own `~/.local/share/nixmug/cli/nixmug`. A missing link is fine. Leave any unrelated command alone. In that `cli` directory, remove only the installer’s `nixmug` binary and `.nixmug-development-install` marker. Remove any NixMug completion or project hook lines you added to your shell.

This leaves Nix, installed tools, apps, backups, services and records in place. If you also want to remove managed software, preview each removal with `mug remove NAME --dry-run` while you still have the CLI. Removing a managed Mac app can move it to the Trash.

## Compatibility in 1.x

Within 1.x we aim to keep documented commands and flags, `mug` and the `nixmug` compatibility name, valid configuration files and existing JSON fields working. JSON consumers should ignore additional fields and avoid parsing human-readable output. Newer 1.x versions will read existing 1.x records or provide a documented migration. Keep a backup before upgrading. Older binaries may not understand newer records.

For a transfer, use the same or a newer supported release on the destination. Recreating an environment still depends on available artifacts, compatible hardware and any required accounts or system approvals. See [what moves automatically](transfer.md#what-moves-automatically).

## Fish completions

Run `mug completion fish | source` for the current session. Tab completes subcommands, options and registered tool or app names. Candidates come from local records, so completion works offline. Starship can keep rendering your prompt.

To load completions in future fish sessions, add this line to `~/.config/fish/config.fish` or your existing fish configuration.

```fish
mug completion fish | source
```

[Project switching](project-management.md) is a separate opt-in feature.

## Install from a checkout

To build from source, install Git, Go 1.22+ and Apple's command line tools with cgo enabled. Review the checkout first. To select a revision, check it out before building.

```sh
git clone https://github.com/Twil3akine/nixmug.git
cd nixmug
git log -1 --oneline
less install.sh
./install.sh
```

Follow the printed instructions before running `mug version`.

## Setting up Nix

Nix builds and provides the CLI tools you add with NixMug. To check your installation or set up Nix for the first time, run this command.

```sh
mug setup
```

NixMug looks for the Nix CLI on `PATH` and in standard locations. A working installation is reused. An incomplete installation, an unreadable installation record, or an uncertain state stops setup. The first `mug add` or `mug install` for a CLI tool can also start setup.

On an Apple Silicon Mac without Nix, NixMug explains the [official multi-user installation](https://nix.dev/manual/nix/2.36/installation/installing-binary.html). It sets up an APFS volume for `/nix`, mount entries in `/etc/synthetic.conf` and `/etc/fstab`, build users and a group, and a launchd daemon. The installer requires administrator authentication. NixMug asks you to type `yes` before downloading it and leaves the installer's own prompts intact.

The [installer settings](../internal/nix/install.go) pin the [Nix 2.36.0 Apple Silicon installer](https://releases.nixos.org/nix/nix-2.36.0/nix-installer-aarch64-darwin) to SHA-256 `ccb2ba98a044ec0725ae197206595ab25d2821a7680557203f763e2f19e3aac2`. A mismatch stops installation. NixMug enables `nix-command` and `flakes` only for the Nix processes it starts. It does not edit your Nix configuration.

If setup stops after the installer starts, inspect its output and `~/Library/Caches/nixmug/nix-install.json`. An unfinished or unreadable record pauses setup and package changes, even when `nix` is already on your path. Review the [official recovery and uninstall instructions](https://nix.dev/manual/nix/2.36/installation/uninstall.html) for your installation method. Removing Nix affects other tools that use it. Once you have verified that installation or recovery is complete, move the record to a backup location and run `mug setup` again.

## Add a tool or an app

`mug add ripgrep fd` accepts the same versions and aliases as `mug install`. Provide one app or installer at a time.

| Input | What happens |
| --- | --- |
| `mug add --app NAME` | Preview a catalog app or a compatible Cask. |
| `mug add ./Example.dmg`, `./Example.zip` or an HTTPS URL | Review a new installation before confirming. |
| `mug add /Applications/Example.app` | Check existing coverage, a Mac App Store receipt and exact catalog matches. Otherwise offer a private local copy. |
| `mug add /Applications/Example.app --from ./Example.dmg` | Verify the existing app against a supplied archive when saving. |
| `mug add ./Example.pkg --match-app` | Check a signed installer against the installed app and receipts. |

Existing apps and PKGs are previews. Append `--apply` to register them in place. A local copy preserves the installed files without certifying the publisher. A saved PKG does not run the installer. NixMug can initialize configuration when you opt in to saving a record.

After an in-app update, use the same app path again or run `mug sync --refresh-apps --dry-run` to check all recorded apps and tracked PKGs. Omit `--dry-run` to save verified updates, leaving unverified records in place. This mode runs separately from CLI sync. See [app verification and recovery](apps.md#after-an-in-app-update).

## Packages and commands

`mug add` treats names ending in `.app`, `.dmg`, `.pkg` or `.zip` as files. For a CLI package with one of those endings, specify the package explicitly with `mug install NAME`.

Use `mug help COMMAND`, `mug COMMAND --help` or `mug COMMAND -h`. Add `-v` or `--verbose` before the command or alongside its options to see paths, revisions and diagnostic output. For example, `mug remove rg --dry-run` shows the package, version and affected commands. `mug remove rg --dry-run -v` also shows the configuration entry and Nix roots when present.

After `mug run NAME`, flags belong to the program. For example, `mug run rg -v` passes `-v` to `rg`. To request NixMug details, put `-v` before `run`. JSON and generated shell code keep their original formats.

Invalid options stop the whole request before package changes. A missing target also stops a batch removal or upgrade. Use `mug list NAME` to inspect a target. **Check `mug version` before using removal options.** On v0.3.0 or earlier an option passed alongside a name can cause actual deletion. v0.3.1 rejects unsupported flags. Version 0.4.0 adds `mug remove NAME --dry-run`.

In an interactive terminal, a search, catalog check or package build that takes more than two seconds shows a short status message. These messages stay out of pipes and verbose logs.

`mug search node` searches top-level package names on your configured Nix channel and shows up to 20 results with versions. It needs Nix and may fetch package metadata. If GitHub limits API requests, search and installation can use Git to look up the channel revision and retry. A match does not guarantee that the package provides a command. For a typo, `mug add` shows Nix's suggested spelling when available.

Run `mug doctor` for one local report, or `mug doctor --json` for structured counts and findings. `Fix` indicates a problem and a nonzero exit code. `Review` includes session-specific PATH differences, app updates and ownership questions. Counts describe records and installation paths. One product can provide a CLI, an app and an installer. If you have saved backups, run `mug backup verify` for a deeper integrity check.

For a product with a CLI and a Mac app, use `mug doctor NAME` or `mug list NAME`. A saved installer with a recorded app location can be found by its app name, including quoted names with spaces. Use `mug update --offline NAME` to include other copies and inspect local version differences. [Read about signed extensions and recovery checks](updates.md#inspect-one-product).

`ripgrep` is a package name and `rg` is its command. After installation, use either with `list`, `doctor`, `run`, `upgrade`, `rollback` and `remove`. A command that belongs to a package selects that entire package for removal. If a CLI tool and an app share a name, `mug remove` asks you to choose `--cli` or `--app`.

```sh
mug add ripgrep fd
mug doctor ripgrep
mug run rg --version
mug list rg
mug remove rg --dry-run
```

Use `mug list` for one row per managed CLI package. The version comes from the record or the Nix output name. A suffix like `+2` counts additional commands. If another executable takes priority or the managed link is missing, the row suggests a `mug doctor` command. Multiple paths to the same managed executable count as one selection.

The Mac app table compares installed and saved versions for in-place apps, NixMug installations, local copies and App Store records. Use `mug app list` for just the apps and `mug app list -v` for names, paths and detailed archive checks. [Removing a managed app](apps.md#remove-a-mac-app) moves its bundle to the Trash. If you already deleted it, [`mug app recovery NAME`](apps.md#after-deleting-an-app-in-finder) shows how to keep or retire its saved copy. Provider counts reflect the declarations in your configuration. Check their availability with `mug config check`.

```sh
mug list codex rg
mug list -v codex
mug list --verbose
```

Filter by a package name, alias, or command. For example, `rg` selects its owner, `ripgrep`. The verbose view groups commands that have the same PATH entries, versions, and sources. `Active` marks the executable your shell finds first. `Same as 1` means the entry points to the same file as row 1, while `Other` marks a different executable. Use `mug doctor COMMAND -v` for full paths and evidence, or [`mug list --all`](updates.md) to include other managers.

`mug run` uses the recorded Nix attribute and revision for a package name. For a specific command like `rg`, it runs that executable from the verified package. Invoking `rg` directly uses your shell's command resolution. `mug doctor rg` examines executable files in `PATH` order without running any candidate. A shell alias, function, or cached path can still affect what you run. Use `type -a rg` in the affected terminal to check those cases.

If an operation on several packages fails partway through, check the per-package messages before retrying. Independent targets can succeed. A nonzero exit code can also indicate cleanup work left after a record was saved.

## Import from an existing Nix setup

Use the nixpkgs revision already pinned by your Mac to move tools without upgrading them.

```sh
mug import fish git
mug import fish git --apply
mug doctor git
```

The preview reads the direct `nixpkgs` input in `~/.config/nix/flake.lock`. It must point to `github:NixOS/nixpkgs` and be available locally. Each command in the package's default output must resolve to the same file on your current `PATH`. An unrelated executable, a missing command or an occupied destination skips the whole package. Each package is checked independently.

`--apply` registers the matching output, links its commands and updates an existing `config.toml`. Later upgrades follow the NixMug channel. NixMug leaves system declarations, services and login shells in place. Check any absolute paths in your configuration before retiring a previous package declaration. A system login shell still needs a working executable even if the user removes a package.

### Retire Home Manager entries

If you have no `config.toml` after importing the tools, run `mug config init` before previewing the cleanup. Both commands below use the same selection.

```sh
mug migrate --home-manager --host macbook fish git
mug migrate --home-manager --host macbook fish git --apply
```

After importing the matching CLI packages, use the name of your nix-darwin configuration as `--host`. Omit it for a standalone `homeConfigurations.USER` output. The preview compares two offline evaluations of `home.packages`. It requires identical executables, working Mug links and an exact match for every removed Nix output. It preserves commands still referenced directly by registered LaunchAgents. Review other scripts and absolute paths before activating.

The editor handles simple lists and direct `callPackage ./packages/NAME.nix { }` entries in `~/.config/nix/home.nix`. It skips app outputs and leaves module options, other files and dynamic declarations to their owners. `--apply` asks before saving a deduplicated configuration backup and editing the file. This never activates the system. Review the system build separately. The running generation can still expose the old paths until activation.

### Custom Nix packages

```sh
mug import mytool --flake "path:$HOME/.config/nix#mytool"
mug import mytool --flake github:example/tools#mytool --apply
mug import mytool --store /nix/store/HASH-mytool-1.2.0 --apply
```

Choose one source. Import checks every executable on PATH against an existing output. The flake form follows a local or GitHub package attribute. The store form pins an exact local output that may not be available on another Mac. Both keep a Nix GC root. `mug run` uses that recorded output and `mug sync` repairs the links. NixMug never looks up a custom name in nixpkgs.

Only declare flakes you trust. Import first checks the declaration, then evaluates the flake using Nix's `--offline` option. NixMug disables import from derivation and automatic flake configuration, and uses `--no-write-lock-file`. Online checks and builds can fetch inputs. `mug update` checks the declared output. `mug upgrade` follows the package as defined by its publisher or your local flake. It skips direct store pins and rejects incomparable or older flake releases. Updating a local package definition or its dependencies remains the flake author's responsibility.

## Configuration

`~/.config/nixmug/config.toml` is optional for CLI installs. `mug config init` creates it from your current CLI and app records and refuses to replace an existing file. Saving an app can create it automatically. Use `mug config` or `mug config path` to print the absolute path.

If the file is missing, run `mug config init` before `mug migrate --home-manager`, `mug pkg import`, or applying `mug service import` or `mug store import`. In v1.0.0, initialize the file before listing services or App Store apps, previewing these imports or fetching a PKG. Starting with v1.0.1, you can run these checks without a configuration. On a [transfer destination](transfer.md), leave the file absent until `mug sync --from` creates it.

```toml
[settings]
channel = "nixpkgs-unstable"

[packages]
ripgrep = "*"
codex = { channel = "master" }
nodejs = "24"
"python3Packages.huggingface-hub" = "*"

[aliases]
node22 = "nodejs@22"
rg14 = "ripgrep@14.1.1"

[apps]
rectangle = "cask"
```

A star follows the selected channel. Quote version numbers and dotted package names. A nested nixpkgs attribute such as `python3Packages.huggingface-hub` supports channel tracking only. Use `mug install python3Packages.huggingface-hub` to install it directly. An alias can specify its own channel with `node22 = { package = "nodejs@22", channel = "master" }`. Supported channels are `nixpkgs-unstable` and `master`.

1. Edit the file and run `mug sync --dry-run` or `mug config check`. This compares the declarations and local records without contacting providers.
2. Run `mug setup` if Nix is missing. Run `mug sync` to install missing entries, repair broken links and apply version or channel edits. Unchanged requests keep their locked revisions. On a new Mac, an unpinned request resolves from the current channel.
3. Use `mug upgrade` to fetch newer CLI versions. Removing a line leaves the package registered. `mug sync` can still repair its missing command links at the locked version without adding the line back. Use `mug remove NAME` to retire it.

For example, change `nodejs = "22"` to `nodejs = "24"` and run `mug sync --dry-run`. Each change builds separately. The old command stays usable if the new build fails. Explicit edits can select an earlier release. `mug rollback nodejs` restores the previous request and output, including the channel. NixMug keeps the two most recent alternatives on this Mac. Changes to the underlying package, alias identity or custom source require separate review.

With a config file, successful CLI installs, npm migrations, removals and new app registrations also update the corresponding entries. Use one assignment per line under a named section for automatic edits. NixMug checks that edits leave unrelated values intact. If the file changes during an edit, review it before retrying. Keep the file in a user-owned directory and avoid symlinks. Without a config file, the original lock-only workflow still works.

In `[apps]`, `"catalog"` and `"cask"` request a supported [NixMug app install](apps.md). An existing import uses `"import"` and a managed direct download uses `"dmg"`. These last two refer to local recovery records. They omit private paths and URLs. On a new Mac, use the original source with `mug app import` or `mug app install`. An import always stays in place.

## Existing providers

To transfer selected Casks, preview with `mug migrate --brew` and follow the [Cask migration guide](apps.md#move-a-homebrew-cask). Transferring a Cask retires its Homebrew registration after verification. The commands below keep the current provider.

Add an optional `[providers]` section for software you want to keep with its current manager. Discovery alone never opts a package in. For example, use `providers.cask` for an existing Homebrew installation and `[apps]` for a NixMug-managed DMG. Choose one per app.

```toml
[providers]
cask = ["zed", "orbstack"]
npm = ["@google/gemini-cli"]
uv = ["ruff"]
cargo = ["cargo-edit"]
```

```sh
mug upgrade --external --dry-run
mug upgrade --external zed ruff
mug sync --external --dry-run
```

- `mug upgrade --external` prints the native commands and asks for `yes`. With no names, it considers every declared provider package. A preview shows proposed commands even if a provider may find no updates. Cask upgrades require a single verifiable app in `/Applications` matching its Homebrew receipt. A version difference after an in-app update leaves the app untouched.
- Supported locations are `/opt/homebrew` for Casks, `~/.npm-global` for npm, the default uv tools directory with entry points in `~/.local/bin`, and crates.io installations in `~/.cargo`. Specify a custom Cask as `owner/tap/token` in the file and select it by `token` at the command line.
- `mug sync --external` can ask Homebrew to install missing official Casks. After confirmation it checks the signed catalog and refuses an existing app or an unverifiable destination. After a [verified transfer](transfer.md#restore-external-tools), this command can also install missing npm, uv and Cargo tools at their saved versions. Reinstall custom taps, fonts, PKG-only Casks and tools without suitable records with their original managers. Check the registry and explicitly name npm tools. You can pass several names together.
- Normal `mug sync` and `mug upgrade` never invoke these providers. Missing imports or provider installations make the sync result incomplete and return a nonzero status. Independent Nix packages can still sync.

Native package managers can run scripts, request administrator access, and restart apps. Review the proposed commands before confirming. Provider updates have no NixMug version pin or rollback.

## User services

If you have no `config.toml`, run `mug config init` before saving an import. You can still inspect and stop a registered job if its executable is missing. Starting, restarting and importing require a working executable.

```sh
mug service list
mug service import --all
mug service import --all --apply
mug service restart local.example
```

If a job exited unsuccessfully and launchd is scheduling another start,
`mug service list` and `mug doctor` show the exit code or signal and a next step.
Check the service log before repairing a runtime. A pending job can restart
as soon as the missing dependency is available.

NixMug reads existing macOS LaunchAgents under `~/Library/LaunchAgents`. By default, it saves a label and a SHA-256 digest under `[services]`. A bulk import only adds new labels. Use [script transfer](transfer.md#scheduled-python-scripts) to approve specific files. This also records a content digest, optional hook path and required command. `mug update` reports changes to registered definitions. Review the plist and run `mug service import LABEL --apply` to approve a change and return to tracking only the definition.

`start`, `stop` and `restart` preview a single job in the current GUI session. Add `--apply` and confirm to use `launchctl`. Stopping a job unloads it until it is started or the user logs in again. These commands leave the plist, login settings and system daemons alone. A job loaded from a different definition stays with its existing owner. The default digest covers the plist alone. Opt-in script and project declarations also check the selected files or launcher.

Use `mug service import LABEL --project-job` to review a [project login item](transfer.md#project-login-items). After a [verified transfer](transfer.md#review-one-login-item), `mug service restore LABEL` previews a saved user agent. Add `--apply` and confirm to save a new plist. This does not load the job.

## Versions and aliases

```sh
mug install nodejs@22 --as node22
mug install nodejs@22.1.0 --as node2210
mug list
mug upgrade node22
mug remove node22
```

- `node22` follows the 22.x series. `node2210` stays at 22.1.0. Both individual and bulk upgrades skip exact pins.
- `--as` requires a version condition. It exposes only the package's main command under the alias. Companion commands such as `npm` and `npx` stay where they were. Other versions and aliases remain independent.
- Use the alias as the managed name for `upgrade`, `run`, `rollback`, and `remove`. Run `mug doctor node22 -v` to check its path.
- Resolution checks versioned and ordinary nixpkgs attributes. Exact requests can also use the [historical catalog](../internal/cli/version.go), which currently includes Node.js 22.1.0 and 22.24.0, ripgrep 14.1.1, and GNU Hello 2.12.1. The resolver verifies the version before using a candidate. It fails when no match can be verified. Older packages can be unavailable on your Mac or blocked by nixpkgs policy.

## Updates and rollback

```sh
mug update rg fd
mug upgrade ripgrep fd
mug rollback ripgrep
```

The first command checks for new versions. The second changes registered packages. The third requires a successful change to a different version. Running `mug upgrade` without names or with `--all` targets all managed CLI packages except exact pins.

New packages normally use `nixpkgs-unstable`. Records from `master` keep that branch for updates, sync, and rollback. A GitHub rate limit can trigger one `git ls-remote` lookup on the same branch. Git must be available for that fallback. A new nixpkgs revision can point to the same executable, in which case the CLI says the executable is unchanged.

NixMug retains up to two earlier CLI versions or requests locally. Inspect them with `mug list -v ripgrep`. `mug rollback ripgrep` selects generation 1, the most recent alternative. `mug rollback ripgrep --generation 2` selects the other saved version. Each rollback puts the displaced version in slot 1, so you can undo it. The same options work in a project. A failed upgrade or a rebuild of the same version preserves history. Rollback uses the saved revision without looking up the newest one. If the old output is missing, NixMug tries to rebuild it and keeps the current version if the rebuild fails.

An upgrade skips a package if the candidate is older or NixMug cannot verify the version change. The current command and its rollback record stay in place. Other packages can still upgrade. The command exits with an error and shows how to retry the skipped packages.

### Refresh app recovery after an upgrade

`mug update` checks for changes. `mug sync --refresh-apps --dry-run` previews recovery work, and `mug sync --refresh-apps` verifies and saves eligible app copies and installer updates. The installed apps stay in place.

To include the same recovery step after a successful `mug upgrade` or `mug upgrade --all`, add the following setting to the existing `[settings]` table of your [user configuration](#configuration). Leave it out to keep refresh manual.

```toml
[settings]
refresh_apps_on_upgrade = true
```

Named package upgrades, external providers and projects skip this step. Refresh may download archives or save app copies and use additional disk space. A failed check keeps the affected recovery record, reports the problem and exits with an error. Completed CLI upgrades stay in effect. See [app history](apps.md#sync-and-restore) for retrieval and retention.

## Conflicts and npm migration

Use this only for a command installed globally with npm, such as a tool installed with `npm install -g`. You can skip migration if NixMug already manages that command. Replace `example` with the name you type in your terminal.

```sh
mug doctor example
mug migrate --help
mug migrate example
```

The preview reads npm metadata, reports other copies, and predicts which executable would win on `PATH`. It runs neither npm nor the command. Use the exact absolute path it reports. If the nixpkgs attribute differs from the command, supply `--to`.

```sh
mug migrate example --from /absolute/path/to/bin/example --to example
mug migrate example --from /absolute/path/to/bin/example --to example --apply
```

Switching requires `--from`, `--apply`, and confirmation. The npm link and its directories must pass ownership checks. The Nix package must expose exactly one executable matching the selected command. Some popular packages contain helper commands and therefore cannot migrate this way. When comparable numeric versions show a downgrade, NixMug asks again before switching.

NixMug switches only the selected npm link. The npm package, settings, and other copies remain in place. `mug remove NAME` can restore the original link if ownership still matches and the original path is vacant. If recovery cannot finish safely, keep both paths and the recovery record until you have reviewed the error. Home Manager, Homebrew, Nix profiles, and unidentified executables stay under their existing managers.

## State and recovery

To move to another Mac, start with [`mug export --dry-run`](transfer.md). A full transfer includes the current CLI closure and saved app recovery files. A configuration alone describes requests without the exact package bytes.

| Location | Purpose |
| --- | --- |
| `~/.config/nixmug/config.toml` | Optional editable package requests, aliases and app sources |
| `~/.local/share/nixmug/cli/nixmug` | NixMug executable installed by `install.sh` |
| `~/.local/share/nixmug/nixmug.lock` | CLI revisions, outputs, commands, and recovery history |
| `~/.local/share/nixmug/` | [Garbage collector roots](https://nix.dev/manual/nix/stable/command-ref/nix-store/realise) that keep selected Nix outputs available |
| `~/.local/bin/` | Command links alongside any unrelated local tools |
| `~/.local/share/nixmug/apps/` | Separate app records, restore inputs, and recovery state |
| `~/Applications/NixMug/` | Copies installed by NixMug |

Use `mug sync` to rebuild the recorded CLI revisions and repair their links. It also checks app state. Use `mug app sync` for [app recovery](apps.md). Rebuilding can require network access and upstream artifacts. A lock file alone does not back up package bytes, app data, or your Mac.

If the lock file is missing but the commands still work, keep the links in place.

```sh
mug sync --recover
mug sync --recover ripgrep --apply
mug sync --dry-run
```

Omit the names to check every unrecorded group. NixMug compares the user-owned links, Nix output, offline package identity and complete command list. It saves verified records together without replacing links. Restoring a trusted backup is preferable for missing pins, previous versions, npm recovery details or a corrupt lock. A Nix output alone cannot prove those details.

Both sync modes check known local command conflicts before installing. If an output is unavailable locally, the preview marks its command list as pending. NixMug checks the actual build again before publishing links.

To retire a managed tool, use `mug remove NAME` while NixMug can still read its records. This removes the tool's managed links and releases its current and previous roots. NixMug does not run a system-wide garbage collection. Keep the state directory while you depend on recorded tools, imported apps, or migration recovery data.

## Private backups

Use `mug backup create` before changing a Mac. It saves the regular files under
`~/.config/nix` (excluding Git internals, links and special files), NixMug's
configuration, CLI lock and app records. It does not copy the Nix store,
credentials held in Keychain, app data or empty directories. Treat exported
files as private, since a configuration can contain secrets. Save linked
files separately. NixMug reports skipped links except build results.

```sh
mug backup list
mug backup verify
mug backup restore config --to ./recovered
mug backup prune --keep 3
```

Files with identical contents share storage under
`~/.local/share/nixmug/backups`. An unchanged set of files reuses its
generation and moves it to the front of its group. If you save A, then B,
then A again, the default configuration restore selects A and
`mug backup prune --keep 1` proposes removing B. Older releases did not
record repeat saves. Before pruning after an upgrade, review the current
files and save the configuration you want to keep again.

When a configuration backup exists, `mug doctor` reports unsaved changes
under Review. `mug backup verify config` checks each stored generation and
compares current files with the most recent save. The count of verified
generations covers stored data only. Verification exits with status 1 for
a failed check or a live difference. Add `-v` to see which files changed.
If `config.toml` cannot be read, verification still reports the integrity
of stored generations and exits with status 1. You can restore to a new
directory to inspect a working configuration.

Check unexpected removals before saving a new generation. Both pruning
commands check the files to be removed before deleting any records. Stop
and investigate if a check fails.

Restored configuration files exclude group and other write permissions. For
example, a file with mode `0660` restores as `0640`. Saving and verifying
report this difference when it applies. The original file stays unchanged.

To restore a specific generation, find its ID with `mug backup list -v`
and add `--generation ID` to `restore`. The output directory must be new. Review restored files before
merging them, especially machine-specific paths and Nix roots.

Pruning is a preview until you add `--apply`. It preserves the requested
number of recent generations per group and every generation referenced in
`[recovery]` or `[archived]`. Pruning can release an [app recovery root](apps.md#recover-a-home-manager-app-from-nix)
when its last generation is removed. Manual backups, migration receipts
and other Nix roots stay in place.
This local recovery store cannot protect against loss of the disk.
