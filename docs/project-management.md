# Share a project environment

Keep two projects on different versions of the same tool without changing the commands in `~/.local/bin`. Project commands work on Apple Silicon macOS and require [Nix](cli.md#setting-up-nix) for builds. Use `mug setup` first if needed.

## Start in a trusted directory

```sh
mug --project . add nodejs@22 ripgrep
mug --project . list
mug --project . run node --version
mug --project . run rg --version
```

The first add creates `nixmug.toml` and `nixmug.lock`. Give both files to your teammates through version control. Your usual `mug add`, `mug list`, and `mug upgrade` still use your account, even inside a project.

## Reproduce a checkout

Read both project files before running commands in someone else's checkout. The lock selects executable software, and environment variables can change how programs behave.

```sh
mug --project . sync --dry-run
mug --project . sync
mug --project . doctor
```

For unchanged requests, sync uses the exact locked Nix output, including the build and command names. If it is unavailable locally, NixMug tries to reproduce it from its pinned nixpkgs revision. A missing build can require a network connection or fail. Sync stops if it cannot reproduce an output. It never substitutes a newer release for an unavailable pin.

New or changed requests are resolved during sync. The preview shows known changes and removals. Some command conflicts can only be checked after a build. Sync prepares the complete set before changing links. Removing a declaration from `nixmug.toml` retires that project's links at sync time. The [user configuration](cli.md#configuration) has a separate retention policy.

## Versions and variables

Edit the existing sections in `nixmug.toml`. The first `add` creates `[packages]`, `[aliases]` and `[env]`. Each heading should appear once. Here is a complete example that keeps Node.js 22 as `node` and adds Node.js 24 as `node24`.

```toml
[packages]
nodejs = "22"
ripgrep = "*"

[aliases]
node24 = "nodejs@24"

[env]
APP_ENV = "development"
```

Use the same [version rules](cli.md#versions-and-aliases) and nixpkgs channels as for per-user packages. A major version can advance within its series on upgrade. An exact version stays pinned. The availability of historical releases depends on nixpkgs. Projects accept nixpkgs tools, aliases, settings and variables. App management, custom flakes, external providers and services remain user operations.

Keep assignments on separate lines. Environment keys start with an uppercase letter and contain uppercase letters, digits or underscores. Use single-line strings of up to 512 bytes. Shell control variables, including `PATH` and `HOME`, are reserved. NixMug treats values literally, without interpolating shell expressions. Keep secrets out of shared files.

Preview and apply the edits before trying the alias and variable.

```sh
mug --project . sync --dry-run
mug --project . sync
mug --project . run node24 --version
mug --project . run -- /usr/bin/printenv APP_ENV
```

The first command after sync should print a v24 release. The second should print `development`.

| Goal | Command |
| --- | --- |
| Check for updates | `mug --project . update` |
| Upgrade ripgrep | `mug --project . upgrade ripgrep` |
| Undo a version change if a previous release is available | `mug --project . rollback ripgrep` |
| Preview removal of the alias | `mug --project . remove node24 --dry-run` |

`run` starts the specified command in the selected directory with project tools first on `PATH`. Use `run --` for a program outside the project, such as a system shell. Rollback restores the selected version and its request. Use `mug --project . list -v` to see up to two earlier versions kept on this Mac. `mug --project . rollback ripgrep --generation 2` selects the older one. Review the changes to both shared files before committing.

## Optional shell switching

No shell changes are required for `run`. To try automatic switching in the current terminal, choose the command for your shell.

| Shell | Enable for this session |
| --- | --- |
| fish | `mug hook fish \| source` |
| zsh | `eval "$(mug hook zsh)"` |
| Bash | `eval "$(mug hook bash)"` |

After reviewing and syncing the project, approve the current files on this Mac.

```sh
mug --project . trust
```

Leave and re-enter the directory. The hook selects the project tools and variables there, then restores the previous environment on leaving. Bash checks at the next prompt. The hook never installs packages or runs project scripts. It checks just the directory you enter. Child directories need their own configuration and approval.

Changes to either shared file invalidate approval on the next activation. Review the changes, sync, and trust again if appropriate. Run `mug --project . untrust` and leave the directory to stop switching there. Shell startup files are never edited.

## File locations

| Location | Contents |
| --- | --- |
| `nixmug.toml` | Shared requests, aliases and literal variables |
| `nixmug.lock` | Current Nix outputs, revisions and commands. Generated by NixMug |
| `~/.local/share/nixmug/projects/<directory hash>/` | Private links, Nix roots, local rollback history and optional shell approval |

A symlink to the same directory selects the same private records. A different checkout or a moved directory starts with its own records. Sync the shared files again there. The old directory's private records remain on the original Mac. A [Mac transfer](transfer.md) covers per-user packages. Share project files separately.

NixMug ignores legacy `nixbrew.lock` and `.nixbrew/` files and does not migrate or delete them.
