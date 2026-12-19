<img src="assets/nixmug.png" width="28" alt="" align="absmiddle"> &nbsp;[NixMug](../README.md) · [CLI](cli.md) · [Updates](updates.md) · **Mac apps**

# Managing Mac apps

NixMug keeps a verified disk image (DMG) or ZIP archive in the Nix store so a supported app can be recovered later. The copy you launch stays writable and can use its own updater. App management requires Apple Silicon macOS and a build with cgo.

## Choose where the app lives

| You want to | Command | What NixMug can change |
| --- | --- | --- |
| Inspect the catalog and recorded apps | `mug app list` | Reports state without launching apps. |
| Install a new copy | `mug app install SOURCE` | Places a verified app in `~/Applications/NixMug`. |
| Keep using an existing copy | `mug app import /Applications/Example.app` | Records a matching restore archive and leaves the external app in place. |
| Capture an in-app update | `mug app adopt NAME` | Verifies the updated app and changes the restore record. |
| Recover a missing managed copy | `mug app sync NAME` | Recreates only a missing NixMug-installed app. |
| Return to the previous recorded version | `mug app restore NAME --previous` | Asks before replacing a matching managed copy. For imports it prints a verified archive path. |

An app's settings, documents, keychain entries, and other user data are outside this recovery process. Keep a separate backup of those files.

`mug list NAME` and `mug app list` compare the installed version and build with the saved release. A version match only compares metadata. Saving, restoring and removing apps still require the relevant identity and content checks. An App Store registration has no saved copy. For a transferred copy, the dash is under **Installed**. **Saved** shows the saved version when available, `Saved (version unknown)` or `Check copy`.

After an in-app update, preview `mug add "/Applications/Example.app"` again. Add `--apply` to verify and record the new release. To compare several apps at once, use `mug sync --refresh-apps --dry-run`.

- For a NixMug installation, `mug app restore NAME --previous` asks before switching releases.
- For a local copy, `mug app restore NAME --to "$HOME/Recovered Example"` extracts the files into a new directory.
- For an imported app, `mug app restore NAME` shows the verified DMG or ZIP path. For a PKG, `mug pkg restore ID` verifies and locates the installer. Neither command runs an installer.

## After deleting an app in Finder

`mug app recovery NAME` shows the current choice. A missing app remains eligible for restoration until you change its record. Preview one of these choices.

| Preview | What changes after `--apply` |
| --- | --- |
| `mug app recovery NAME include` | Keep the saved app in the normal restore selection, or bring an archived app back into that selection. |
| `mug app recovery NAME archive` | Keep the copy and verify its integrity without requesting a repair. A [full transfer](transfer.md#restore-missing-apps) carries it to the new Mac, where restoration requires its name. |
| `mug app recovery NAME forget` | End management and omit the app from future exports. Leave saved history in place. |

For example, after reviewing the archive preview, run `mug app recovery NAME archive --apply`. Existing exports stay unchanged. These choices do not move an app or erase its data. Use `mug remove NAME --dry-run` if the app is still installed.

If you put the same app back at its recorded location, run `mug app recovery NAME include` to preview returning it to active management. Add `--apply` to confirm. If the name, location or bundle ID conflicts with a saved copy, review that record before adding another copy.

Recorded command links stay in place by default. Add `--unlink` to the archive or forget preview to see which links could be removed. With `--apply`, NixMug asks separately before removing a link and skips missing or replaced links.

## Remove a Mac app

Use the same command as for a CLI tool. Check the target first if you are unsure. These examples require v0.4.0 or later.

```sh
mug list example
mug remove example --dry-run
```

Use `mug remove example --dry-run -v` to see the exact app path, bundle ID and registration before you proceed.

To uninstall, quit the app and run `mug remove example`. This moves the verified bundle to the macOS Trash, removes its NixMug registration and releases the associated archive roots. NixMug also removes recorded launchers in `~/.local/bin` that still point into the app. A missing or replaced launcher stops removal. For a local copy, the saved backup remains in `mug backup list`. The app's settings and documents stay in place. This also applies to apps you originally imported in place.

You can use the display name in quotes, a unique first word, the short name shown by `mug app list -v`, or the bundle ID. A conflict between app and CLI names requires `--app` or `--cli`. If several apps match, choose a bundle ID. An app discovered only by `mug list --all` is outside this operation.

NixMug checks the recorded location under `/Applications` or `~/Applications` and refuses to remove a running, ambiguous or changed bundle. Review changed recovery files with `mug sync --refresh-apps --dry-run`. NixMug does not force-quit apps, run vendor uninstallers, remove system extensions or uninstall the contents of a PKG.

## Install a new app

### Personal catalog

You can install a Cask or a verified archive without creating a catalog. If you have a trusted definition for a particular app, put it in [your personal catalog](../apps/README.md) at `~/.config/nixmug/catalog.json`. NixMug ships without personal app definitions.

A catalog entry can track a publisher's stable update feed or specify an exact DMG. For tracking entries, a new install checks the feed and refuses an older or ambiguous release. An existing import must match the version and build on disk. A restore uses the saved DMG and never selects a different release from the feed.

### Homebrew Cask

For other names, NixMug looks up the token in [Homebrew's signed public Cask catalog](https://formulae.brew.sh/api/cask.jws.json). For example, this command asks for the current Rectangle entry.

```sh
mug app install rectangle
```

`mug app` can use this catalog without installing or running Homebrew. It accepts a compatible, checksummed HTTPS DMG that installs a single `.app`. It rejects unsupported conditions, multiple install artifacts, language variants, extra binaries, wrappers, and scripts such as preflight or postflight steps. It never executes Cask Ruby. The separate [`--external` commands](cli.md#existing-providers) can invoke Homebrew after confirmation. See the [Cask format](https://docs.brew.sh/Cask-Cookbook) and [Homebrew's signing model](https://docs.brew.sh/Homebrew-Security-and-Supply-Chain).

An entry can pass the metadata checks and still fail verification of the downloaded app. Cask definitions also change over time. Before installing, review the displayed source, hash, version, signing team, and destination. Type `yes` only if they match what you intended to install.

### Local or remote DMG or ZIP

```sh
mug app install ./Example.dmg
mug app install ./Example.zip
mug app install https://downloads.example.org/Example.dmg
```

Replace the example with a file or URL you trust. NixMug copies a local regular file or downloads from a public HTTPS URL. It calculates a SHA-256 digest, mounts a DMG read-only or extracts a ZIP into a private directory, and checks the bundle, architecture, minimum macOS version, Developer ID signature, and team. It rejects symlink inputs and links that escape the bundle. It asks for `yes` before pinning the input and installing a copy.

A locally calculated hash lets NixMug recognize the same bytes later. Check that the source and signing team belong to the publisher you intended. If a local DMG disappears from the Nix store, you may need the original file again. A remote source can be fetched again only if it still matches the recorded input.

## Import an existing app

Supply the absolute path. A signed app can stay open when its running path, identifier and code hash all match. Otherwise quit it first. Let NixMug look up a unique source or select one explicitly. These are independent examples.

```sh
mug app import /Applications/Rectangle.app
mug app import /Applications/Rectangle.app --from cask:rectangle
mug app import /Applications/Example.app --from catalog:example
mug app import /Applications/Example.app --from ./Example.dmg
```

The source can also be a ZIP or an HTTPS URL. NixMug compares the existing bundle with the distribution copy, including its filename, bundle ID, version, build, signing identity, code directory hash (CDHash), and contents. A similar name or a newer release is insufficient. NixMug asks before registering the verified restore archive. It leaves the external app, its existing manager, and its settings alone.

For an existing Developer ID-signed Intel-only app, pass its exact DMG with `--from`. NixMug can retain recovery media on Apple Silicon without installing or starting Rosetta. Running the Intel app still requires [Rosetta](https://support.apple.com/102527). An existing signed app that requires a newer macOS can also be recorded for recovery. This does not confer compatibility. New installs still require arm64 and a supported macOS version.

## Move a Homebrew Cask

```sh
mug migrate --brew
mug migrate --brew one another --apply
mug migrate --brew --all --apply
mug migrate --brew example --from ./Example-1.2.zip --apply
mug migrate --brew example --snapshot --apply
```

The first command previews the local receipts on Apple Silicon without
running Homebrew or downloading anything. Start with `mug config init` if
you have no configuration. Each transfer requires a separate confirmation.
A failure keeps that registration and does not roll back earlier transfers.

For an app, the installed version and build take precedence over a stale
receipt. NixMug can locate the matching archive using version fields in a
publisher URL from the signed public index. It verifies the downloaded
bundle against the installed app before recording any archive in Nix.
If discovery fails, supply an exact DMG, ZIP or public HTTPS URL with
`--from`. The preview checks the local file or URL and shows the chosen source.
The full verification runs when you add `--apply`. For a single PKG in the Caskroom it checks the installer signature,
app and macOS receipts.

Existing apps and fonts stay in place. Supported app binaries and simple
wrappers become links in `~/.local/bin`. Fish completions go under
`~/.config/fish/completions`. Zsh and Bash files go under
`~/.local/share/zsh/site-functions` and
`~/.local/share/bash-completion/completions`. Make sure these directories
are in your shell's completion search path. Generated completions are copied
without running generators. Review them as shell code.

Use `--snapshot` for a local app recovery copy, including a custom tap app where
the original archive cannot be reproduced. You can also supply an exact publisher archive for a custom tap app with `--from`. A PKG requires its original installer. NixMug checks the local code
signature, code hash and bundle tree, then rehearses a restore in a private
directory. A local snapshot can include ad hoc signatures. It does not
establish publisher authenticity, system compatibility or launchability.
Fonts, supplementary files and snapshots use the private
[recovery store](cli.md#private-backups). Use `mug backup verify` to check them.
Only public distribution files go into the shared Nix store.

The handoff preserves existing login items, application settings and
services. No Ruby, uninstall script, postflight or zap action runs. If a
custom setup is ever needed on a fresh Mac, consult its publisher. Pinned,
ambiguous or dependent Casks, redirected links, destination conflicts and
unsupported layouts stop that transfer.

The CLI removes the selected provider declaration and moves the Cask
registration and old prefix links into a private directory under
`~/.local/share/nixmug/homebrew-backups/`. It attempts to reverse moves
if the transfer fails. If the process stops unexpectedly, preview
`mug migrate --brew --recover TOKEN`. Check the proposed changes before adding
`--apply` to restore the original registration and prefix links. In v1.0.0,
`--apply` starts recovery immediately. Starting with v1.0.1, NixMug asks for
confirmation first. Already published local files are preserved. To undo a completed transfer while Homebrew is installed and
idle, check the saved registration and files under `prefix/` against the
current app, restore them only into absent paths, and merge just the affected
settings from the saved configuration. Do not overwrite newer files.

Before removing Homebrew itself, check the Cellar, running services, taps,
shell startup and nix-darwin's Homebrew module. Retire any remaining
dependencies and apply the configuration without the module first.
NixMug never runs a system uninstaller as a side effect of transferring a Cask.

## Signed macOS installers

To keep a recovery copy for software already installed on this Mac, use a trusted local flat `.pkg` file. If the publisher supplies a DMG, open it and use the package inside. Create a [configuration](cli.md#configuration) with `mug config init` first if you have none.

```sh
mug pkg import ./Example.pkg
mug pkg import ./Example.pkg --apply
mug pkg list
mug pkg restore org.example.product
```

Use the ID shown by `mug pkg list` for the last command. Import checks a private snapshot with `pkgutil` and Gatekeeper. It requires a notarized Developer ID Installer and signed metadata for an installed top-level app in `/Applications`. The app's bundle ID, version, build, signature and signing team must match. By default, every installed component receipt must also match the package version.

If an in-app update left an older receipt, get the publisher's PKG for the **version installed now**. Preview it with `mug pkg import ./Example.pkg --match-app`. This mode requires one component with a single app in its payload, an existing receipt at that app's exact location, and a matching signed code hash (CDHash) in the installer and on disk. It rejects newer receipts and versions it cannot compare. Add `--apply` to save the PKG. The app keeps running and its macOS receipt stays unchanged. This checks the signed app only. It cannot verify changes made by installer scripts.

`--apply` saves the package in the Nix store and records its SHA-256, team and package receipts under `[installers]` in `config.toml`. In `--match-app` mode, NixMug also records the app name and CDHash. Run `mug pkg list` to detect later changes. Import refuses to overwrite an existing record. Keep your original installer for use on another Mac. A configuration alone cannot replace missing media. Nix store contents can be readable by other local users.

After an update, use the publisher's new local PKG to refresh a saved record. If you saved the installer with `--match-app`, keep using it for every `adopt`, even if the receipt is now current. You can omit it when the record uses receipts alone and those receipts match.

```sh
mug pkg adopt ./Example.pkg --match-app
mug pkg adopt ./Example.pkg --match-app --apply
mug pkg restore org.example.product --previous
```

Adoption requires the original signing team, receipt IDs, app paths and bundle IDs. The primary package version must advance without downgrading any components. The same PKG can add signed app checks to a receipt-only record without creating another copy. NixMug retains up to two prior releases. Use `mug pkg list -v` to see them, then `mug pkg restore ID --generation 2` for the earlier one. `--previous` selects generation 1. When the publisher no longer offers the matching file, the existing recovery package stays pinned.

`mug doctor "Example App"` shows the installed version next to the saved PKG when the signed app can be identified. `mug sync --refresh-apps --dry-run` lists the recovery updates to verify and counts app and installer candidates separately. Use `-v` to inspect source URLs. The preview makes no downloads.

To keep up with a publisher that uses versioned URLs, register a public HTTPS path for an existing recovery package. A direct PKG and a DMG containing one regular top-level PKG are supported.

```sh
mug pkg track org.example.agent 'https://downloads.example.com/agent-{version}.pkg'
mug pkg track org.example.agent 'https://downloads.example.com/agent-{version}.pkg' --apply
mug pkg fetch --all
mug pkg fetch --all --apply
```

Previews of `mug pkg track` and `mug pkg fetch` use local data. Downloads start only with `--apply`. Tracking first downloads the installed release and requires the same SHA-256 as the verified recovery package. The template is saved with the installer in `config.toml`. A fetch uses the version of the installed signed app or the main package receipt. It only downloads newer releases with `--apply`. The same checks run during `mug app adopt --all --apply`. If the publisher changes the URL format, the package cannot be authenticated, or the installed components differ, the existing recovery record stays in place. This workflow follows installations on this Mac and never runs downloaded installer scripts.

`mug pkg restore ID` checks the stored file, signature and receipts in the package again and prints its path. macOS may contact Apple during a trust check. Preview, import, adoption, sync and restore never run package scripts.

To install a local PKG, run `mug pkg install ./Example.pkg`. Review the team, digest and components. Typing `yes` opens a quarantined copy in macOS Installer, where you choose whether to continue. An installation may run privileged scripts, change system services or add drivers. NixMug cannot undo those changes. When Installer closes, use `mug pkg import` to check the actual installation before recording recovery media.

## Mac App Store

If `config.toml` is missing, run `mug config init` before saving the selection with `--apply`. On v1.0.0, do this before listing apps or previewing the import.

```sh
mug store list
mug store import --all
mug store import --all --apply
mug store upgrade Keynote Pages
mug store sync --all
```

Import saves bundle IDs and display names under `[app_store]` in `config.toml`. NixMug checks for receipts in Applications even when Spotlight is incomplete. It does not copy receipts, passwords or App Store binaries. Remove a declaration to stop managing an app.

`mug update` checks Apple's regional catalog. A missing lookup result does not mean the app is current. An update that requires a newer macOS is skipped. `mug store upgrade` offers eligible updates and `mug store sync` offers missing previously acquired apps. Use names, bundle IDs or `--all`. Both operations preview by default. Add `--apply` and confirm to invoke [mas](https://github.com/mas-cli/mas) from `mug install mas`. Apple may require sign-in and administrator authorization. Purchases, account changes, and automatic Spotlight indexing are excluded. If mas cannot see an installation, use the App Store and check `mug store list` again. Normal `mug sync` only reports missing Store apps.

## After an in-app update

`mug app list` shows managed apps separately from the personal catalog. With `-v`, the total includes local copies and App Store registrations. The separate `Archive checks` section only covers apps with a recorded DMG or ZIP. Catalog entries are available for installation. A managed record distinguishes the running code, the app on disk, and the recorded restore version. They can differ until you restart an updated app. The running check uses process and signature information. Ambiguous or unverifiable results are reported as unknown or unverified.

Compare installed versions and build numbers with the recovery records. Previewing this list only reads local files. To refresh the records of newer apps, add `--apply`. Each app is verified independently. If a release cannot be verified, its current recovery copy stays in place.

```sh
mug app adopt --all
mug app adopt --all --apply
mug app adopt NAME
```

For a signed app without a supported updater, NixMug can try the same publisher URL with the installed version in its path. You can also supply the exact archive with `mug app adopt NAME --from SOURCE`. Neither option can bypass a configured feed or a signature failure. The app can stay open if its running identity and path match the record.

When there is no matching archive, `mug app snapshot NAME /Applications/Example.app` previews a private local copy. If you have no configuration, run `mug config init` before adding `--apply` to save it. This also works under `~/Applications`. App Store purchases use a separate workflow. A snapshot preserves the app bundle only. It cannot establish publisher provenance. Automatic refresh requires a matching Developer ID and bundle ID. For ad-hoc code, review each new version and repeat the explicit snapshot command. Use `mug backup restore NAME --to NEW_DIRECTORY` to recover a copy without replacing the active app.

When a trusted feed is configured, omit `--from`. A catalog Sparkle feed must be signed and its DMG must stay on the catalog host. When a catalog entry specifies a feed, NixMug uses its trusted settings. For other apps, NixMug rechecks the previous pinned DMG and reads supported Sparkle or Electron update settings from its signed app. It verifies the new DMG against the updated bundle on disk. A different running path, an unknown running state, unsupported metadata, or a mismatch stops adoption. See [updater verification](../apps/README.md).

A successful adoption keeps up to two previous restore records. It does not replace the installed bundle or restart a running process. An update notification from `mug update` alone never changes the restore version.

### Recover a Home Manager app from Nix

If `config.toml` is missing, run `mug config init` before saving a snapshot. If Home Manager copied an app from the Nix store, you can keep its original output as the recovery source. This is useful for unsigned or wrapped apps. Choose the output containing `Applications/Example.app`.

```sh
app="$HOME/Applications/Home Manager Apps/Example.app"
mug app snapshot example "$app" --store /nix/store/HASH-example-1.2
mug app snapshot example "$app" --store /nix/store/HASH-example-1.2 --apply
mug backup verify example
mug backup restore example --to ./recovered
```

Replace the example path with the exact store output. Preview reproduces a writable copy in a temporary directory and compares file contents, permissions and symlinks with the installed app. Applying repeats the check and pins the output against Nix garbage collection. It leaves your app in place. A matching output establishes local reproducibility only. If an in-app update changes the bundle, `mug sync --refresh-apps` keeps the saved Nix output and reports the app for review. Repeat the snapshot with the matching new output, or preview `mug add "$app"` to switch to a verified local copy. Only add `--apply` if you want that change.

## Sync and restore

`mug sync` checks app state and applies missing catalog and Cask declarations from [config.toml](cli.md#configuration), if present. `mug app sync [NAME]` checks recorded apps, leaves existing bundles in place, and can restore missing managed copies. A missing or mismatched external app is reported and left alone.

```sh
mug app restore NAME
mug app restore NAME --previous
```

The first command checks the current managed copy. The second requires a previous record, a matching current app, a known stopped state, verified inputs, and explicit confirmation. If a restore is interrupted, preserve the journal and both bundles until the result is understood. A pending restore blocks further app changes.

Use `mug app list -v` for saved archive versions. `--previous` means `--generation 1`. To select the second saved version, use `mug app restore NAME --generation 2`. Restoring a managed app makes the displaced version generation 1, so the operation can be reversed. When a new archive is adopted, NixMug releases the oldest archive root only after saving the updated history.

For local copies, `mug app restore NAME --generation 2 --to NEW_DIRECTORY` restores the second most recent alternative for that bundle and location into a new directory. The active record stays unchanged. Local backups keep their separate [retention policy](cli.md#private-backups), and `mug backup list -v` still exposes the full generation IDs.

For an imported app, the restore command revalidates and prints the selected archive's Nix store path. It never writes to the external app. You decide whether to use that archive.

[Overview](../README.md) · [Update checks](updates.md) · [Verification details](../apps/README.md)
