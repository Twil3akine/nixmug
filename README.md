# ![NixMug](docs/assets/banner.png)

<p align="center">
  <a href="go.mod"><img alt="Go 1.22+" src="https://img.shields.io/badge/Go-1.22%2B-007D9C?style=flat&amp;labelColor=152747"></a>
  <a href="#quick-start"><img alt="macOS on Apple Silicon" src="https://img.shields.io/badge/macOS-arm64-2362D3?style=flat&amp;labelColor=152747"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/License-MIT-B94D09?style=flat&amp;labelColor=152747"></a>
</p>

<p align="center">
  <strong>Install and roll back CLI tools on your Mac without writing Nix.</strong><br>
  Check for updates across Nix, Homebrew, and Mac apps from one terminal.
</p>

<p align="center">
  <a href="#quick-start"><strong>Quick start</strong></a> ·
  <a href="docs/cli.md">CLI</a> ·
  <a href="docs/updates.md">Updates</a> ·
  <a href="docs/apps.md">Mac apps</a>
</p>

Try Node.js 22 without changing `node`.

```console
$ node --version
v24.22.3
$ mug add nodejs@22 --as node22
node22 added (898d20e)
$ node22 --version
v22.24.0
$ node --version
v24.22.3
```

The new `node22` command follows the 22.x series. Your existing `node`, `npm`, and `npx` stay in place. Use an [exact version](docs/cli.md#versions-and-aliases) to keep it pinned.

## Quick start

**Apple Silicon Mac** · The [release installer](https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh) downloads a prebuilt binary and checks its SHA-256. You can start without Git, Go or Nix.

> The first binary release is pending. Until it is available, use the [source installation guide](docs/cli.md#install-from-a-checkout).

```sh
sh -c 'script=$(curl -qfsSL https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh) && test -n "$script" && sh -c "$script"'
```

Run `mug version` to check the installation. Both `mug` and `nixmug` use the same records in your home directory. If another tool owns `mug`, use `nixmug` instead.

<details>
<summary><strong>Shell can't find the command?</strong></summary>

Add `~/.local/bin` to the front of your current shell's `PATH`.

**zsh**

```sh
export PATH="$HOME/.local/bin:$PATH"
```

**fish**

```fish
set -gx PATH "$HOME/.local/bin" $PATH
```

The installer prints instructions for future terminals and leaves your shell configuration alone.

</details>

<details>
<summary><strong>Do I need Nix first?</strong></summary>

You can inspect your Mac without Nix. The first `mug install` reuses an existing Nix installation. If Nix is missing, NixMug explains the system changes and asks before downloading the pinned official installer. You can run `mug setup` separately. [Setup and recovery](docs/cli.md#setting-up-nix)

</details>

<details>
<summary><strong>How do I update NixMug itself?</strong></summary>

Rerun the same installation command or run `./install.sh` from an updated checkout. Your registered tools and app records stay in place.

</details>

## Everyday commands

| Command | What it does |
| --- | --- |
| `mug add ripgrep fd` | Install tools or [add a Mac app](docs/cli.md#add-a-tool-or-an-app) by path. |
| `mug remove fd` | Remove a managed CLI tool. |
| `mug list` | See versions and commands. |
| `mug update` | Check for updates without applying them. |
| `mug upgrade` | Update managed CLI tools except exact pins. |
| `mug rollback ripgrep` | Switch back to the previous recorded version. |
| `mug sync --dry-run` | Preview changes from your configuration. |
| `mug doctor` | Check this terminal, installed software and recovery coverage. |

For an existing app, run `mug add "/Applications/Example.app"` to preview how to save it. After apps update themselves, run `mug sync --refresh-apps --dry-run` to see which recovery records need updating. Omit `--dry-run` to verify and save matching releases.

## Keep your setup in one file

```sh
mug config init
mug config
mug sync --dry-run
```

Edit [`~/.config/nixmug/config.toml`](docs/cli.md#configuration) and run `mug sync`. NixMug installs missing tools, retains locked versions, and leaves undeclared tools in place. To uninstall a package, use `mug remove NAME`.

## Check first, then choose what to update

If you updated Codex through npm and your terminal still runs an older version, start here.

```sh
mug doctor codex
mug update --offline codex
```

`doctor` finds the first executable on `PATH` and shows which other paths lead to the same file. It never runs the command under inspection. `update --offline` checks local records without contacting providers.

| Command | What happens |
| --- | --- |
| `mug list` | See managed packages, versions, and commands. Use `mug list -v codex` for paths. |
| `mug list --all` | See software detected across your Mac. |
| `mug update` | Check for available updates and differences from recorded versions. |
| `mug update codex rg` | Limit the check to selected names. |
| `mug upgrade codex` | Update Codex if NixMug manages it. |
| `mug upgrade` | Update all managed CLI tools except exact pins. |
| `mug upgrade --external --dry-run` | Preview updates delegated to the providers you listed in your config. |

**`update` checks. `upgrade` changes managed CLI tools.** Use [`--external`](docs/cli.md#existing-providers) to ask Homebrew, npm, uv, or Cargo to update selected installations after confirmation. Those changes use each provider's own recovery options. [See coverage and network requests](docs/updates.md#coverage-and-network-requests).

## Install a tool and keep a way back

```sh
mug add ripgrep fd
rg --version
mug upgrade ripgrep fd
```

NixMug records the nixpkgs revision and keeps the current and previous distinct versions in the Nix store. Your tools are available across terminals for the same user. If a command already exists, NixMug stops before overwriting it.

| Goal | Command |
| --- | --- |
| Return to a previous version, if available | `mug rollback ripgrep` |
| Repair missing links from recorded revisions | `mug sync` |
| Preview importing the exact tools already on your PATH | [`mug import fish git`](docs/cli.md#import-from-an-existing-nix-setup) |
| Preview switching one global npm command to NixMug | [`mug migrate COMMAND`](docs/cli.md#conflicts-and-npm-migration) |
| Remove selected tools | `mug remove ripgrep fd` |

## What can I manage?

- **CLI tools** · Install, alias, upgrade, run, roll back, and remove [NixMug packages](docs/cli.md). Packages are per user. Automatic project switching is still a [proposal](docs/project-management.md).
- **Mac apps** · Install from the [catalog](apps/README.md), a compatible Cask, or a supported DMG or ZIP. Import an existing app in place and keep its verified restore archive in Nix. Preview in-app updates with [`mug app adopt --all`](docs/apps.md#after-an-in-app-update). Add `--apply` to refresh verified recovery records.
- **Signed installers** · Preview a [PKG import](docs/apps.md#signed-macos-installers) against the installed app and its receipts. Save a matching recovery package with `mug pkg import ./Example.pkg --apply`.
- **Mac App Store** · Track previously acquired apps by bundle ID. [Preview updates or reinstalls](docs/apps.md#mac-app-store) separately from local imports. Purchases and sign-in stay with Apple.
- **User services** · [Track LaunchAgents](docs/cli.md#user-services), detect definition changes and preview session controls with `mug service`.
- **Existing installations** · Import matching Nix CLI tools, including [custom flakes and local store outputs](docs/cli.md#custom-nix-packages). [Retire Home Manager entries](docs/cli.md#retire-home-manager-entries) after verifying the resulting package list. Preview a [Homebrew transfer](docs/apps.md#move-a-homebrew-cask) with `mug migrate --brew`. Move supported Casks, app commands, shell completions and fonts in place, or migrate global npm commands after confirmation. Homebrew is optional.

Installing from the public Cask index supports a subset of single-app DMGs. Existing apps can also use [local recovery](docs/cli.md#private-backups). For a local PKG, `mug pkg install` can open Apple's Installer after review. Arbitrary installation scripts and App Store purchases are outside the app installer. An unknown update result means the check was inconclusive.

---

[Behavior and limits](REQUIREMENTS.md) · [Contributing](CONTRIBUTING.md) · [MIT license](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
