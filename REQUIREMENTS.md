# NixMug behavior and limits

NixMug is a per-user package manager for Apple Silicon Macs. A user should be able to identify the executable their terminal will select, change one tool without rebuilding their entire Mac, and return to the previous version. The normal workflow requires no hand-written Nix expressions.

This document describes the current scope and the behavior changes must preserve. [Getting started](README.md) covers installation.

## Who owns each change?

| Area | NixMug can do today | Remains with the existing owner |
| --- | --- | --- |
| CLI tools installed with NixMug | Resolve, build, link, update, roll back, run, and remove registered packages | Shell functions, aliases, session settings, shell completions and system-wide paths |
| [Projects](docs/project-management.md) | Share CLI requests, exact outputs and literal environment variables. Switch on directory changes in opted-in shells | Team approval of changes, secrets, startup files and project scripts |
| Global npm tools | Preview multiple installations and switch one eligible executable link after confirmation | The npm package, npm settings, unselected copies, and unsupported links |
| Existing Nix profiles and Home Manager | Import matching executables and retire verified direct CLI entries in `home.packages` after confirmation | Profile changes, module settings, complex expressions and activation |
| nix-darwin | Read selected locks and the active system version | System packages, services, defaults, system generations, and Homebrew activation |
| Homebrew | Check releases, install eligible DMGs independently, transfer supported Casks with their CLI links, completions and fonts after a recovery check, or delegate selected Cask operations after confirmation | Formula management, Brewfiles, taps, hooks, privileged installation steps and unsupported receipts |
| Mac apps | Manage selected DMGs and ZIPs, verify in-app changes, keep local or Nix-backed recovery copies and track signed installers | Application settings, user files, installer scripts and vendor updates |
| Mac App Store | Track existing purchases by bundle ID and preview or request updates and reinstalls through `mas` | Purchases, account access, licensing and authentication |
| User LaunchAgents | Detect changes, control verified jobs and restore selected simple login items after confirmation | App-defined login settings, system services and the original plist files |
| Other tools | Discover supported installations and delegate updates of explicitly listed npm, uv and Cargo tools | Provider state, recovery, mise, vendor updaters and private registries |

The same app or command can have multiple records. A matching name, store path, or bundle ID is evidence for inspection. It never grants permission to overwrite another manager's files.

## Acceptance criteria

### Initial setup

- Provide a release installer for Apple Silicon Macs that verifies the prebuilt binary before installation without requiring Git, Go or an existing Nix installation.
- Route `mug add` by input. Preview existing app and PKG registrations before saving them. Keep the specialized commands available.
- Reuse an existing Nix CLI. Check standard paths even when the shell cannot find it.
- For a missing Nix installation, explain the system changes and administrator authentication before downloading the installer. Require explicit consent and verify the pinned installer hash.
- Preserve the system on refusal. Stop on an interrupted or ambiguous installation and provide recovery instructions.
- Leave shell configuration and the user's Nix settings alone. Enable the required experimental features only for subprocesses.
- Store user requests in `~/.config/nixmug/config.toml` when configured. Keep resolved versions and local recovery data separate. Preview sync without writing or pruning. Preserve a lock-only setup until the user opts in.
- Require explicit provider declarations, `--external`, and confirmation before invoking a native manager. Keep ordinary updates and sync independent of native changes.

### CLI packages

- Search package names on the configured channel. Show installed versions and published commands. Accept either a package or its unambiguous executable for subsequent actions.
- Make help and removal previews non-mutating. Reject invalid flags and unknown or ambiguous removal targets before acting on a batch. Offer local fish completions without invoking any provider.
- A command installed in one directory is available in other directories and new terminals with the same user `PATH`. Running it directly requires no wrapper.
- Keep the requested package name, version condition, actual version when known, alias, and selected executable distinguishable. Report unknown values honestly.
- Install `nodejs@22 --as node22` alongside `nodejs@22.1.0 --as node2210`. Update the first within its major series and skip the exact pin. Removing one alias preserves the other alias and the normal `node`, `npm`, and `npx`.
- Fail safely if a version cannot be verified, a name is reserved, or an existing executable would be overwritten. Keep unrelated commands and records intact.
- If an upgrade of one target fails, continue with independent targets. Preserve the failed package's working version when possible, report partial failure with a nonzero exit code, and explain how to retry. Distinguish cleanup failures after a successful save.
- Check `PATH` after upgrades, including when the package is already current. A refreshed nixpkgs revision with the same output must not be reported as a changed executable.
- Keep up to two earlier versions per managed name across upgrades. When sync applies a version or channel change, retain the previous request and output. Rollback restores both without querying the latest branch.

### Diagnosis and migration

- `mug doctor` summarizes local findings, separates problems from items to review and keeps CLI, app, service and recovery counts distinct.
- Detect orphaned command links in preview and execution. `mug sync --recover` can save the current records after offline verification and explicit approval.
- [Transfer current outputs](docs/transfer.md) to a fresh user setup. Verify saved media and reject conflicting files. Stage recovery files without activating apps or services. Only a verified transfer allows the separate `sync --restore-apps` step to publish compatible signed apps and register recovery records.
- Restore eligible native tool declarations and app refresh preferences only with an independent manifest digest. Require `sync --external` and confirmation before installing missing tools. Keep unsupported tools on the manual checklist.
- Export portable login settings only by request. Restore one verified NixMug command at a time after review, without launching anything or replacing existing definitions.
- `mug doctor NAME` inspects command selection, matching app and recovery versions, and supported system extensions without executing the target. Product lookup must never establish ownership for a change or imply that a background service is healthy.
- `mug migrate COMMAND` previews the npm source, package, version, unselected copies, and predicted path. Switching requires an explicit absolute source path, `--apply`, and confirmation. A known downgrade needs another confirmation.
- Reject an unsafe owner, a changed symlink, an occupied destination, or a Nix output that does not provide exactly the requested command. On failure, restore what can be safely restored and retain recovery information when needed.
- Never remove an unselected installation. A diagnostic does not alter registrations. A Home Manager or Cask migration needs a separate preview, verification and confirmation.

### Inventory and apps

- Keep `mug update` and `mug list --all` read-only with respect to software and management records. Provide local checks, provider-specific results, multiple-name filters, and structured JSON. Inconclusive checks must remain distinct from current versions.
- Distinguish an app's running code, on-disk contents, and verified restore input. Do not infer the running version from mutable metadata alone.
- Verify supported sources, bundles, hashes, and signatures before use. Keep Cask scripts out of the NixMug app installer. Refuse unsupported update metadata or mismatching app contents.
- Keep imported apps in place. A missing managed copy can be recreated with `mug app sync`. A changed copy must survive sync. Preserve the previous restore inputs if adoption fails. Retain two prior app archives and installer versions after verified updates. Refresh after a successful user-wide CLI upgrade only when explicitly configured.
- Stop conflicting app operations when a restore journal requires attention. App data is outside the rollback boundary.
- List registered apps, local recovery copies and App Store entries together. Only an explicit removal can move a verified managed app to the Trash. Preserve settings and reject running or ambiguous targets.
- Distinguish installed and saved versions. Keep missing apps eligible until the user chooses otherwise. Require explicit confirmation to archive or forget a record. Preserve history, skip archived apps on bulk restore and separately confirm removal of unchanged command links.
- Preserve existing apps during a snapshot. A Nix-backed copy must reproduce the installed contents from a pinned closure. Only restore a snapshot into a new directory.
- Allow a matching local PKG to be kept as recovery media. Verify notarization, installer team, app identity and component receipts. For a self-updated app, allow an older receipt only on request after comparing signed code in the single-app payload and the installed app at the recorded location. Only open macOS Installer after explicit confirmation. Never run scripts on import or restore.

### Project isolation

- Use per-user records by default. Only an explicit `--project DIRECTORY` selects a project for package operations. Keep links, rollback history and Nix roots private to its canonical directory.
- Keep `nixmug.toml` and `nixmug.lock` portable. Reuse matching locked outputs. Verify the planned commands before removing old links during sync. Preserve user-level packages and legacy project records.
- Load project variables only for an explicit run or an approved shell hook. A fresh checkout, a changed project file or a different directory cannot activate automatically. Never run project scripts on entry.

## Outside the current scope

NixMug cannot automatically move an entire flake, Home Manager configuration, Homebrew installation, or Mac into its own records. It does not deploy system configurations, replace launchd, run unattended upgrades, resolve arbitrary historical versions, or act as a general PKG or App Store installer. Linux test coverage does not imply full platform support.

Apple Silicon macOS remains the v1.0 target. After v1.0, evaluate Linux CLI tools on [WSL2](https://nix.dev/install-nix.html). Native Windows applications would need separate installation and recovery support.

See [CLI workflows](docs/cli.md), [provider coverage](docs/updates.md), and [app recovery](docs/apps.md) for the relevant checks and limitations.
