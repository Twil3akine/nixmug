# App catalog and update verification

NixMug reads an optional JSON array from `~/.config/nixmug/catalog.json`. It contains the [distribution fields](../internal/macapp/catalog.go) for apps you have verified yourself. Keep this file private, writable only by your account. Copy it separately to another Mac if you rely on these definitions. Never commit your definitions or bundle them in a release.

Use a unique `name` for each entry. A catalog describes a release you have already checked. An entry with no feed stays pinned. With a feed, the recorded release sets the minimum version for a new install and can still match an installed build after the feed drops it.

| Fields | What to record |
| --- | --- |
| `name`, `version`, `bundle_name` | A short app name or Cask token, the release version and the exact filename ending in `.app`. |
| `dmg_url`, `dmg_size`, `dmg_sha256` | A public HTTPS URL, a positive byte count and 64 lowercase hex digits. An optional `dmg_sha512` uses 128 lowercase hex digits. |
| `bundle_id`, `bundle_version`, `bundle_build`, `minimum_os`, `architectures` | The reverse-DNS identifier, both version strings, the minimum macOS version and a nonempty architecture list from the bundle. |
| `signature_team_id` or `ad_hoc_signature` | Use a ten-character Developer ID team identifier (uppercase letters and digits) or set `ad_hoc_signature` to `true` for a fixed, ad hoc signed release. Choose one. |
| `feed_kind`, `feed_url` | Set both to track a Developer ID release. The HTTPS feed and its selected DMG must have the same host and port as the catalog download. |
| `sparkle_public_key`, `sparkle_ed25519` | Supply both in Base64 for Sparkle. The first is the public key and the second signs the known DMG. Omit both for Electron. |

A matching hash establishes that the downloaded DMG has the recorded bytes. It does not establish that the publisher or software is trustworthy. Signature checks verify the recorded signing requirements. They do not establish notarization status unless a separate check says so.

Add an app only after checking its official distribution source and the actual DMG. Record only metadata that can be verified. A missing catalog entry or a mismatch in the DMG, bundle identity, architecture, operating-system requirement, or signature must not be treated as a verified app.

## Adopting self-updated versions

`mug app adopt NAME` verifies a newer release already on disk. For a catalog entry with a feed, NixMug uses the catalog's trusted settings. For other supported updates it reads settings from the previously verified archive. The updated app on disk cannot supply its own trust settings. When no supported feed exists, see [direct publisher archives](../docs/apps.md#after-an-in-app-update).

### Sparkle

A **catalog** entry with `feed_kind` set to `sparkle` requires a signed HTTPS `.xml` appcast and a signed DMG on the catalog host. A **feed read from a signed bundle** uses `SUFeedURL`, `SUPublicEDKey` and the optional boolean `SURequireSignedFeed`. An absent flag means the feed signature is optional. NixMug verifies any signature it receives. The DMG signature is always required.

The [Sparkle parser](../internal/macapp/sparkle.go) accepts an appcast up to 2 MiB and needs one matching full `.dmg` with the expected version, build, size and Ed25519 signature. Relative links must stay under the appcast directory. Only a feed read from the pinned bundle can select an absolute HTTPS enclosure on a different public host. ZIP files, deltas and ambiguous matches cannot supply the recovery DMG.

### Electron

Use `electron` with an HTTPS URL ending in `/latest-mac.yml`. For settings read from a pinned app, the [Electron parser](../internal/macapp/electron.go) accepts `Contents/Resources/app-update.yml` up to 16 KiB with plain, unquoted `provider: generic` and `url` fields and an optional `updaterCacheDirName`. Use LF line endings, no tabs, and a normalized HTTPS directory URL. The release manifest must fit in 2 MiB and identify one matching DMG under that directory with a size and SHA-512. NixMug rejects unsupported providers and ambiguous downloads.

For either updater, NixMug checks the HTTPS source, Developer ID Team, version, build, architecture, CDHash, and full bundle contents. It compares the candidate in the DMG with the app already on disk. The digest includes symlink targets. Links that escape the bundle and unsupported file types are rejected. A successful adoption records the verified DMG for restoration and keeps up to two earlier versions. It does not move, replace, launch, or edit the app at its existing path, and it does not change app data. If verification, pinning, or state recording fails, the prior record and root are preserved.

For an externally placed app, `mug app restore NAME [--previous | --generation N]` revalidates and prints the pinned DMG path. It does not write to the external `.app`. The user can inspect the DMG manually. The external app stays at its original path.

See [the app lifecycle and command guide](../docs/apps.md) for supported installation, import, synchronization, and restore workflows. Updater format references include [Sparkle configuration](https://sparkle-project.org/documentation/customization/), [Sparkle feeds and signatures](https://sparkle-project.org/documentation/), and [electron-builder auto-update](https://www.electron.build/docs/features/auto-update/).
