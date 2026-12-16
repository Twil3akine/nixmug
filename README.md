# NixMug

**Find out which copy of a command your Mac runs. Check for updates across package managers. Install and roll back CLI tools with Nix.**

NixMug is a terminal tool for Apple Silicon Macs. It works alongside Home Manager, nix-darwin, Homebrew, and other installers. You can try it without writing a Nix expression or changing your system configuration.

**Status** · Early development · Build from source · [MIT](LICENSE)

[Install](#install) · [CLI guide](docs/cli.md) · [Update checks](docs/updates.md) · [Mac apps](docs/apps.md) · [Limitations](#current-limits)

## Did the right copy get updated?

Suppose you updated Codex through npm, but your terminal still runs an older version. Start with the command your shell can find.

```sh
mug doctor codex
mug update --offline codex
```

`doctor` shows the first executable on `PATH`, other candidates, and which links point to the same file. It inspects the command without running it. `update --offline` checks local records. Neither command switches your installation.

## Install

You need an **Apple Silicon Mac**, Git, and **Go 1.22 or newer**. For Mac app management, build with cgo and the Apple command line tools. NixMug can help set up Nix when you first need it.

```sh
git clone https://github.com/Twil3akine/nixmug.git
cd nixmug
./install.sh
"$HOME/.local/bin/nixmug" help
```

The installer builds the CLI locally. It links `nixmug` in `~/.local/bin` and adds `mug` when that name is free. Both names use the same records. If you already have another `mug`, use `nixmug` throughout this guide.

If `~/.local/bin` is missing from `PATH`, add it to your current shell.

```sh
# zsh
export PATH="$HOME/.local/bin:$PATH"
```

```fish
# fish
set -gx PATH "$HOME/.local/bin" $PATH
```

The installer prints instructions for future terminals and leaves your shell files alone. To update NixMug itself, rerun `./install.sh` from an updated checkout.

## Try it

**See what is installed.** These commands work before you register any packages.

```sh
mug list --all
mug update --offline
mug update
```

**`mug update` checks. `mug upgrade` makes changes.** Online checks contact package and app providers. See [what gets sent and what can be checked](docs/updates.md). Use `--offline` to stay local.

**Install a tool.** If you already have `rg`, run `mug doctor rg` first. NixMug refuses to overwrite an existing command.

```sh
mug install ripgrep
rg --version
mug list
mug upgrade ripgrep
```

On the first install, NixMug reuses an existing Nix installation. If Nix is missing, it explains the system changes and asks for approval before downloading the pinned official installer. You can run `mug setup` separately. [See setup and recovery](docs/cli.md#setting-up-nix).

**Keep two versions side by side.** Only the main command gets the alias. The usual `node`, `npm`, and `npx` keep their existing paths.

```sh
mug install nodejs@22 --as node22
node22 --version
mug upgrade node22
```

`@22` tracks the 22.x series. An exact request such as `@22.1.0` stays pinned. Availability depends on nixpkgs and a [small set of verified historical versions](docs/cli.md#versions-and-aliases).

## Everyday commands

| Goal | Command |
| --- | --- |
| Check updates for several tools | `mug update codex rg` |
| Show all results as JSON | `mug update --json` |
| Install multiple packages | `mug install ripgrep fd` |
| Upgrade selected managed tools | `mug upgrade ripgrep fd` |
| Upgrade all managed CLI tools except exact pins | `mug upgrade` |
| Return to a previous distinct version, when available | `mug rollback ripgrep` |
| Repair links from recorded revisions | `mug sync` |
| Preview a global npm migration | `mug migrate COMMAND` |
| Remove managed CLI tools | `mug remove ripgrep fd` |

## What NixMug manages

| Software | What you can do |
| --- | --- |
| NixMug CLI packages | Install, alias, upgrade, run, roll back, remove, and rebuild recorded commands. |
| Existing Nix profiles, Home Manager, and nix-darwin | Inspect active packages, detect duplicates, and compare selected flake inputs with the running system. |
| Homebrew, App Store, and other installers | Check supported local records and available releases. Keep the existing manager for updates. |
| Supported Mac apps | Install from a [catalog](apps/catalog.json), a compatible Cask, or a DMG. Import an existing app in place and keep its verified restore DMG in Nix. |

Mac apps can update themselves. If verification succeeds, `mug app adopt NAME` records the updated version for recovery. Read the [app guide](docs/apps.md) before installing or importing an app.

## Current limits

- Packages are per user. There is no automatic project switching or system configuration manager.
- `mug upgrade` updates managed CLI packages only. It does not run Homebrew upgrades, install app updates, or switch a nix-darwin generation.
- `mug migrate` handles a limited class of global npm links. There is no general import of Home Manager or Homebrew configurations.
- Cask support covers a subset of single-app DMGs. PKG installers, ZIP archives, arbitrary install scripts, and App Store purchases are outside the app installer.
- Update coverage depends on the provider. An unknown result means the check was inconclusive.

See the [behavior and limitations](REQUIREMENTS.md), [contribution guide](CONTRIBUTING.md), and [third-party notices](THIRD_PARTY_NOTICES.md).
