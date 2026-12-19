# ![NixMug](docs/assets/banner.png)

<p align="center">
  <a href="https://github.com/Twil3akine/nixmug/releases/tag/v1.0.0"><img alt="Release v1.0.0" src="https://img.shields.io/badge/release-v1.0.0-2563EB?style=flat&amp;labelColor=152747"></a>
  <a href="https://github.com/Twil3akine/nixmug/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/Twil3akine/nixmug/actions/workflows/ci.yml/badge.svg"></a>
  <a href="go.mod"><img alt="Go 1.22+" src="https://img.shields.io/badge/Go-1.22%2B-007D9C?style=flat&amp;labelColor=152747"></a>
  <a href="#quick-start"><img alt="macOS 13+ on Apple Silicon" src="https://img.shields.io/badge/macOS-13%2B_arm64-2362D3?style=flat&amp;labelColor=152747"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/License-MIT-B94D09?style=flat&amp;labelColor=152747"></a>
</p>

<p align="center">
  <strong>A package manager for this Mac and your next.</strong><br>
  Install CLI tools, save recovery copies of your apps and move your setup to a new Mac.
</p>

<p align="center">
  <a href="#quick-start"><strong>Quick start</strong></a> ·
  <a href="https://github.com/Twil3akine/nixmug/wiki">Wiki</a> ·
  <a href="https://github.com/Twil3akine/nixmug/wiki/Japanese">日本語</a> ·
  <a href="docs/cli.md">CLI</a> ·
  <a href="docs/project-management.md">Projects</a> ·
  <a href="docs/updates.md">Updates</a> ·
  <a href="docs/apps.md">Mac apps</a> ·
  <a href="docs/transfer.md">Move to a new Mac</a>
</p>

## Quick start

**Apple Silicon · macOS 13+**. The installer downloads a prebuilt CLI and checks its SHA-256. You can inspect your Mac without Git, Go or Nix. **Installing CLI tools requires Nix.** If needed, `mug setup` explains the system changes and asks before starting the administrator-approved installation.

```sh
curl -fsSL https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh | zsh -f
```

[Review the release script](https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh) · [Verify or install offline](docs/cli.md#verify-or-install-offline) · [Upgrade or uninstall](docs/cli.md#upgrade-or-uninstall) · [Release notes](https://github.com/Twil3akine/nixmug/releases/latest)

The binary has an ad hoc signature and has not been notarized by Apple.

If the installer prints a PATH command, run it in this terminal first. NixMug installs `mug` into `~/.local/bin` and leaves your shell settings alone. If another program already uses that name, follow the [installer's instructions](docs/cli.md#install-a-release).

<details>
<summary>Set up your shell</summary>

For **zsh**, run this now and add it to `~/.zprofile` for future sessions.

```sh
export PATH="$HOME/.local/bin:$PATH"
```

For **fish**, add the directory and enable [Tab completion](docs/cli.md#fish-completions) in this session.

```fish
fish_add_path "$HOME/.local/bin"
mug completion fish | source
```

</details>

## Check this Mac

```sh
mug version
mug doctor
```

`doctor` checks what your terminal runs and flags problems with recovery records. `mug list` shows what you manage. Use `mug list --all` to include software found elsewhere.

Add `-v` or `--verbose` when you need details. For example, `mug doctor rg` shows the active copy and flags conflicts. `mug doctor rg -v` shows each path and how NixMug identified it.

If a product has a command and a Mac app, try `mug doctor NAME`. It shows matching tools and recovery versions together. A working command alone tells you little about the app's background service. [Read the checks](docs/updates.md#inspect-one-product).

## Add your first tools

```sh
mug setup
mug add ripgrep fd
rg --version
fd --version
```

NixMug reuses Nix if it is present. On a new Mac, [Nix setup](docs/cli.md#setting-up-nix) creates a volume at `/nix`, build accounts and a background service. You can decline before anything is installed.

```console
$ mug list rg
PACKAGE  VERSION  COMMANDS
ripgrep  16.0.0   rg
```

`ripgrep` provides `rg`. Either name works with `list`, `doctor`, `run` and `remove`. Try `mug search node` to find packages by name. Your versions may differ.

## Keep an existing Mac app

Substitute the path of an app you use. First, see how NixMug can recover it.

```sh
mug add "/Applications/Example.app"
```

If the plan looks right, save the record and check the result. The app stays in place.

```sh
mug add "/Applications/Example.app" --apply
mug list example
```

Compare **Installed** with **Saved**. After an in-app update, preview a new recovery copy with the same path.

```sh
mug add "/Applications/Example.app"
```

Add `--apply` after reviewing the version. A [full export](#move-to-another-mac) carries the saved copy to a new Mac. The configuration alone contains no app files. App Store purchases require a new download.

For a **Local copy**, use `mug app restore example --to "$HOME/Recovered Example"` to extract it to a new directory. Keep a separate backup of settings and documents.

Already deleted the app in Finder? Run `mug app recovery example` to [keep it for restore, archive it or stop managing it](docs/apps.md#after-deleting-an-app-in-finder).

## Update, undo or remove

| Command | What happens |
| --- | --- |
| `mug update` | Check for updates across your Mac. Nothing is installed. |
| `mug upgrade rg fd` | Update the selected CLI tools. Exact pins stay put. |
| `mug rollback rg` | Switch back to the previous CLI version. Use `mug list -v rg` to see both saved generations. |
| `mug sync --refresh-apps --dry-run` | Preview new recovery records after apps update themselves. |
| `mug remove fd --dry-run` | Preview removal on v0.4.0 or later. |
| `mug remove fd` | Remove the managed tool and its commands. |
| `mug remove example` | Move a [verified managed app](docs/apps.md#remove-a-mac-app) to the Trash and unregister it. Settings and documents stay in place. |

When an app updates itself, `mug sync --refresh-apps --dry-run` shows which recovery records need attention. [Optionally refresh them after a full CLI upgrade](docs/cli.md#refresh-app-recovery-after-an-upgrade).

Use `mug help COMMAND` for options. To update NixMug itself, rerun the release installer. Your records stay in place.

## Manage your configuration

You can add CLI tools without writing a configuration file. `mug config` prints the path to [`~/.config/nixmug/config.toml`](docs/cli.md#configuration). Saving a Mac app can create it for you.

If the file is missing, run `mug config init` before editing it, retiring Home Manager entries, using `mug pkg import` or saving App Store and service imports. **Moving to a new Mac?** Leave the destination empty. `mug sync --from` creates the configuration there.

```sh
mug config
mug sync --dry-run
```

Review the plan, then use `mug sync` to apply it. Removing a line leaves installed tools in place.

## Share a project environment

By default, tools are available to your account in every terminal. Use `--project .` to keep them in one project.

```sh
mug --project . add nodejs@22 ripgrep
mug --project . run node --version
```

Commit `nixmug.toml` and `nixmug.lock` together. A teammate can review the files and run `mug --project . sync`. [Project variables and optional shell switching](docs/project-management.md)

## Move to another Mac

Check storage requirements, outdated app copies and installers, and any manual steps first.

```sh
mug export --dry-run
```

Choose a **new, private directory** with enough space for the tools, dependencies and recovery files.

```sh
mug export "$HOME/Mug Transfer"
```

Save the printed SHA-256 separately. On the new Mac, follow the [transfer guide](docs/transfer.md) to check the copy with `--verify` and restore your CLI tools. If the transfer includes apps, preview recovery with `mug sync --restore-apps --dry-run`, then select the names you want. [External tools](docs/transfer.md#restore-external-tools) and [login items](docs/transfer.md#review-one-login-item) have separate confirmation steps.

## More ways to use Nix

- **Run two versions.** `mug add nodejs@22 --as node22` adds only `node22`. Your usual `node`, `npm` and `npx` stay in place. [Version rules](docs/cli.md#versions-and-aliases)
- **Inspect a package.** `mug list -v rg` shows the locked revision and all copies on your PATH.
- **Bring existing tools.** Preview [Nix and Home Manager imports](docs/cli.md#import-from-an-existing-nix-setup), [Homebrew transfers](docs/apps.md#move-a-homebrew-cask) or [global npm migration](docs/cli.md#conflicts-and-npm-migration).
- **Manage apps and services.** Explore [DMG, ZIP, Cask, PKG and App Store support](docs/apps.md) and [user LaunchAgents](docs/cli.md#user-services). Some installers and services need separate steps.

---

[Compatibility](docs/cli.md#compatibility-in-1x) · [Changes](CHANGELOG.md) · [Security](SECURITY.md) · [Behavior and limits](REQUIREMENTS.md) · [Contributing](CONTRIBUTING.md) · [MIT license](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md)
