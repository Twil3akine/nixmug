# Move NixMug to another Mac

Use a full transfer for an Apple Silicon Mac with a fresh NixMug setup. It keeps the CLI builds recorded by NixMug and a private folder of recovery files for apps you may want to reinstall.

Use the [Apple Silicon release](cli.md#install-a-release) or a macOS build with cgo enabled. Saving an export and restoring recovery files rely on a native operation that prevents replacing an existing directory. Builds without it can still estimate export size.

## On the source Mac

```sh
mug doctor
mug export --dry-run
```

The preview separates CLI tools, saved app choices, archive-only items, installers and files to copy by hand. The app choices include both local bundles and disk images. A choice is a candidate, not a completed installation. The follow-up count covers checklist entries, including one sign-in step for all App Store purchases. Registry requests and files to copy appear separately.

For a login item, NixMug checks the registered definition for a direct script, a working directory or a configuration file. It does not run the job, collect arguments into the transfer or infer every dependency. Check unverified dependencies on the source Mac. For a possible app helper, check whether the app registers it again before creating a duplicate. Save your Nix configuration and project files separately.

If a command points elsewhere, check `mug doctor NAME -v`. The transfer uses the recorded build. A different path alone does not establish a version difference. An unverifiable recorded output stops the export.

A full export and its preview compare saved apps and PKGs with the installed versions. The arrow points from the saved version to the installed one. Run `mug sync --refresh-apps --dry-run` to review eligible updates. To save them, run `mug sync --refresh-apps`. Export always uses the last saved copies and never updates them.

An app deleted in Finder stays eligible for restore by default. Use [`mug app recovery NAME`](apps.md#after-deleting-an-app-in-finder) to decide before exporting. A missing app, unreadable metadata and a different bundle ID each warrant review. None of them automatically changes the record.

The size estimate counts shared Nix dependencies once before compression. App copies are measured separately. Their actual size can differ after NixMug expands links in Nix-backed apps. A source URL may later serve different bytes or disappear. Full exports include the recorded archives even when a URL is known.

```sh
mug export "$HOME/Mug Transfer"
```

Choose a new directory. Save the **manifest SHA-256** printed on the source Mac separately from the transfer. Copy the entire directory over a trusted channel. Keep it private. Use a Mac filesystem or a copy method that preserves permissions, extended attributes and symbolic links. Nix outputs and bundled applications can contain private data.

By default, the checklist names registered user services. Add `--include-services` to the estimate and full export to carry simple login items that run one NixMug command and any explicitly approved [scheduled scripts](#scheduled-python-scripts) or [project login items](#project-login-items). Other jobs stay on the checklist. If a job is waiting to retry after a failed launch, fix it before exporting its login setting. The original plist stays on this Mac.

For a smaller CLI-only transfer use `mug export "$HOME/Mug Lock" --lock-only`. It includes the package requests and exact outputs without the actual packages or recovery media. It can fail if an output is unavailable on the destination and cannot be fetched or rebuilt exactly.

## On the destination Mac

1. [Install NixMug](../README.md#quick-start), run `mug setup` and put `~/.local/bin` first on `PATH`. Leave `mug config init` for later. The transfer creates the configuration.
2. Replace `SOURCE_DIGEST` below with the 64 hexadecimal characters saved separately on the source Mac. This checks the manifest against your original even if someone changed the whole folder. Use the actual path to your copy.
3. Preview the transfer.

```sh
mug sync --from "$HOME/Mug Transfer" --verify SOURCE_DIGEST --dry-run
```

If the preview lists commands like `git` that would take priority over existing commands elsewhere on `PATH`, review the names. To accept that order, append `--allow-shadow` to the preview and restore commands. This cannot overwrite files in `~/.local/bin`. If the destination already contains NixMug records, a configuration or a recovery folder, stop and review that setup.

```sh
mug sync --from "$HOME/Mug Transfer" --verify SOURCE_DIGEST
mug doctor
```

The preview checks file integrity and local conflicts. Nix checks signatures and availability on import. NixMug prepares all CLI outputs before publishing commands. A failed import may leave unused objects in the Nix store. It does not run a system rebuild or garbage collection.

## Restore missing apps

After a full transfer with `--verify`, you can disconnect the source disk. Keep `~/NixMug Recovery` in place if NixMug created it. A CLI-only transfer may have no recovery folder. The preview then reports no eligible apps. A `--lock-only` transfer cannot restore apps.

```sh
mug sync --restore-apps --dry-run
```

Choose the names you want from the preview, especially if an app was missing on the source Mac.

```sh
mug sync --restore-apps NAME OTHER_NAME
mug doctor
```

Omitting names restores **all eligible apps**, including missing apps that were still included on the source Mac. **Archive only** entries travel with the full export and stay out of bulk restoration. To review one explicitly, use `mug sync --restore-apps NAME --dry-run`. Omit `--dry-run` to restore that selection.

**Keep `~/NixMug Recovery` while you have archive-only apps.** After `sync --from` with `--verify`, each subsequent full export includes these saved bundles, DMGs and ZIPs. NixMug checks them against the verified transfer even during `export --dry-run`. If a copy is missing or damaged, recover it from the original export before trying again.

In `mug list` and `mug app list`, **Saved** shows the version of a transferred app bundle when available. DMGs and ZIPs show **Saved (version unknown)** because listing leaves them unopened. If you see **Check copy**, run `mug doctor NAME` to verify the files.

On the destination Mac, `mug app list` and `mug list NAME` show these entries as **Transferred copy**. Run `mug doctor NAME` to verify the saved files. You can repeat a named restore after a partial success. NixMug keeps the apps it already registered.

Use `mug app recovery NAME` to review the [current choice](apps.md#after-deleting-an-app-in-finder). Choose `include` to allow bulk restoration or `forget` to exclude the app from future exports and restore selections. Add `--apply` to save the choice. The staged files stay in place.

If a transferred copy's name also matches an installed app's short name, the exact name selects the transferred copy. Use the bundle ID shown by `mug app list -v` to select the installed app.

Both `archive` and `include` reserve the transferred name. If a new app would use it, NixMug stops before registration. To keep both, preview a separate local copy with `mug app snapshot other-name "/Applications/Example.app"`, then repeat with `--apply`. Check both entries with `mug app list -v` and `mug export --dry-run`. To restore the original, use `mug sync --restore-apps NAME --dry-run` and review the plan. Only a verified restore replaces the transfer entry, unless you explicitly release the name with `mug app recovery NAME forget --apply`.

The preview checks saved contents, signatures, compatibility and local conflicts. The actual installation also requires writable storage and, for archives, a working Nix store.

NixMug checks the staged files against the verified manifest in private state. Only compatible Developer ID apps go into `~/Applications/NixMug`. It preserves existing apps and registrations and skips running apps. Repeating the command keeps completed entries. If a file fails verification, review the error and the original transfer before retrying. No app opens and no installer runs.

Review the remaining items in `~/NixMug Recovery/NEXT-STEPS.txt`. Intel-only apps, ad-hoc signatures, installer scripts, logins and services require separate attention.

## Restore external tools

A full transfer with `--verify` can register npm, uv and Cargo tools. This step runs no native installers. Set up the providers and check which registries they use on this Mac. Preview the version requests.

```sh
mug sync --external --dry-run
```

Use `mug sync --external NAME` to select one tool. With no names, NixMug skips missing providers and lists npm tools for individual review. Global npm records can lack their original registry. Check that this Mac uses the correct source, then explicitly name each npm package you want to restore. You can pass several names together. A skipped npm package or missing provider makes the batch report an incomplete result. The provider runs after confirmation and may download dependencies or run scripts. NixMug checks the installed version and command names afterward. Existing installations stay in place.

If a tool already exists, both preview and restore compare its version, command names and any requested uv extras with the verified transfer. A mismatch or failed check leaves the installation in place and returns a nonzero status. Other results remain visible. Ordinary provider declarations do not require a transfer record.

The version is a request to the provider. Dependency versions, build results and registry availability can vary. NixMug cannot roll back a provider install. Follow `NEXT-STEPS.txt` for other tools.

## Scheduled Python scripts

For an existing user login item running `/usr/bin/python3` with one absolute script path and a positive `StartInterval`, review the code first. Scripts can contain secrets. Include only files you trust and keep the transfer private.

```sh
mug service import org.example.poll --script --hook "$HOME/tools/helper.py" --require rg
```

Omit `--hook` if no extra Python file is needed. Omit `--require` if the script does not depend on a specific NixMug command. Add `--apply` to record the reviewed selection, then check `mug export --include-services --dry-run`. Only the two named files can travel, each a regular UTF-8 `.py` file under your home directory up to 256 KiB. Changed files require another review with the same options. To stop including them, run `mug service import org.example.poll --apply`.

Restore using the steps below. Check that Python, any imported packages and local accounts are ready. NixMug preserves the schedule and login flag, rebases the paths under your new home, and writes private files for Python to read. It leaves script contents unchanged, including any hard-coded paths. It skips log destinations and never scans for credentials or session data. No Python code runs during transfer. Use the same or a newer NixMug version on the destination.

## Project login items

Run `mug service import org.example.worker --project-job` to review a project launcher and its prerequisites. Add `--apply` to approve that definition and launcher. Then preview `mug export --include-services --dry-run`. The transfer records the launch shape, relative paths and a launcher digest. It leaves project files, profiles and credentials on the original Mac.

Restore the project at the same path under the new home directory and review its code and dependencies. Supported forms are:

- A project executable with no arguments. For a Python project with `pyproject.toml` or `.venv`, prepare `.venv/bin/python`.
- A NixMug-managed `node` running a project `.js` file with `serve`. Restore the recorded Node output, install dependencies in `node_modules` and recreate `dist` if present on the source.
- A project executable with `run --profile-file FILE`. Prepare a private profile in the project and configure credentials separately. NixMug checks file permissions and presence. Only you can verify the account, endpoint and profile contents. Approving this login item can enable a connection at the next login.

The working directory must be a real directory under your home. NixMug checks the entry file, not the entire checkout. It preserves supported restart, session, throttle and umask settings. It drops log paths and replaces a declared HOME/PATH/SHELL environment with the destination home, the user bin and system paths, and `/bin/zsh`. Other environment keys, extra options and unsupported schedules require manual setup.

## Review one login item

If the source export included services, use the label in `NEXT-STEPS.txt` after restoring with `--verify`.

```sh
mug service restore org.example.agent
```

Review the executable, Nix output and whether the program runs at login. Use `mug service restore org.example.agent --apply` and confirm to save that one definition in `~/Library/LaunchAgents`. NixMug requires an unused label, free destinations and the original output of any required NixMug command. The service stays unloaded. It can run on the next login.

When ready, preview `mug service start org.example.agent`. Starting needs `--apply` and confirmation. Check `mug service list` and the service's own status afterward. A loaded job alone cannot prove that a connection works.

For app-managed helpers, recreate the login item in the app, review `mug service import LABEL`, then add `--apply` if the definition is correct. System daemons, macOS login approvals and app-specific settings remain manual.

## What moves automatically?

| Source | Result |
| --- | --- |
| Current CLI packages and aliases | Exact outputs and command names, with new per-user links. Channel and version requests are preserved. |
| Local flakes | Pinned to their current output. Your local checkout and absolute source path are omitted. Reconnect the source separately before following updates. |
| App Store | Tracked bundle IDs and names in the full transfer. Sign in with Apple and review `mug store sync --all`. |
| DMGs and ZIPs | Staged in `~/NixMug Recovery`. The optional app step pins verified archives in Nix and registers them as local media. Original download URLs are omitted. |
| Local and Nix-backed app copies | The optional app step restores eligible bundles and saves new, independent local recovery records. |
| Archive-only apps | Verification creates `[transfer_apps]` entries in the destination configuration. Full exports retain these copies until you restore them with `mug sync --restore-apps` or choose `forget`. |
| PKGs, fonts, completions and links | Staged for manual review. Use `mug pkg install` to review an installer. Check paths before restoring links. |
| External tools | A verified transfer adds eligible provider declarations. Installations require separate confirmation. |
| User services | A checklist by default. `--include-services` can save simple user login settings for individual restoration. |
| App recovery setting | A verified full transfer preserves `refresh_apps_on_upgrade`. A lock-only transfer omits it. |

The exported `config.toml` describes the portable CLI and App Store requests. After verification, NixMug adds eligible provider declarations and the app refresh setting from the manifest. Comments, registry configuration and original home directory paths stay on the source Mac. Rollback history, previous media, npm migration backups, credentials, app data, system settings and your Nix configuration are outside the transfer. Testing so far has used separate user directories on one Mac. A complete move to a second Mac still needs verification. Keep your original Mac and [private backups](cli.md#private-backups) until you have verified the result.

## Verification and trust

A digest from the source Mac identifies the manifest, which covers the portable lock, generated configuration, Nix cache and recorded recovery items. A digest obtained only from the transferred files cannot establish their origin.

For unsigned local builds, NixMug signs the exported [file cache](https://nix.dev/manual/nix/latest/store/types/local-binary-cache-store) with a [temporary Nix key](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-key-generate-secret). The private key stays outside the export and is removed before publication. Only a matching `--verify` enables that public key for the [Nix copy](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-copy) subprocess. NixMug never disables signature checking or edits system trust settings. A managed or multi-user Nix daemon can restrict additional keys. If it rejects a path, keep the source and consult the destination administrator about trusted signing keys.

### If a multi-user Nix daemon refuses a signing key

The preview reports a restricted Nix store when the daemon exposes that information. Existing or already trusted builds still work. If import fails, rerun with the digest from the source Mac. After verification, NixMug can print a cache-only `nix copy` command for a trusted administrator.

The administrator should verify the digest independently, confirm the cache path and use a trusted Nix executable in their own shell. The printed command authorizes the temporary public key for that copy. It does not install commands into a user's home. Once the cache is available, repeat `mug sync --from` with the same digest as your regular user. Keep signature verification enabled and never run NixMug as root.

Licensing and compatibility with a different macOS version still depend on the publisher. Confirm critical tools and applications before retiring your old setup.
