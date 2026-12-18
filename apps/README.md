# App catalog and update verification

NixMug reads an optional JSON array from `~/.config/nixmug/catalog.json`. It contains the [distribution fields](../internal/macapp/catalog.go) for apps you have verified yourself. Keep this file private, writable only by your account. Copy it separately to another Mac if you rely on these definitions. Never commit your definitions or bundle them in a release.

The catalog names a known release for each app. A tracking entry also declares a trusted HTTPS `feed_url` and a `feed_kind` of `sparkle` or `electron`. The known release sets a lower bound for new installs and can still match an installed build after the feed drops it. Routine releases need no catalog edits. Entries without a feed remain pinned. Each entry names the app and its `.app` bundle, gives a public HTTPS download URL and exact DMG size and SHA-256, and records the bundle ID, version, build, supported architectures, minimum macOS version, and expected signing Team ID or an explicit ad hoc signature. SHA-512 and Sparkle Ed25519 values are recorded when available. The bundle name inside the DMG must match `bundle_name`.

A matching hash establishes that the downloaded DMG has the recorded bytes. It does not establish that the publisher or software is trustworthy. Signature checks verify the recorded signing requirements. They do not establish notarization status unless a separate check says so.

Add an app only after checking its official distribution source and the actual DMG. Record only metadata that can be verified. A missing catalog entry or a mismatch in the DMG, bundle identity, architecture, operating-system requirement, or signature must not be treated as a verified app.

## Adopting self-updated versions

`mug app adopt NAME` verifies a newer version already present at a managed app path and records its DMG as a Nix-pinned restore input. Catalog feeds and feeds from pinned bundles use the same format parsers. Other managed apps can use this command only when NixMug can reverify the old Nix-pinned DMG and GC root and read a supported updater configuration from the signed app in that DMG. Settings in the mutable, self-updated app are never used to establish the feed URL or verification keys.

Sparkle support requires a public HTTPS `SUFeedURL` and a valid `SUPublicEDKey`. If `SURequireSignedFeed` is absent, Sparkle's default of `false` applies. If present, it must be a boolean. A feed signature is verified whenever one is provided, and is required when the setting is `true`. The candidate DMG must always have a valid Ed25519 signature from the configured key.

Electron support is limited to the generic HTTPS provider in `Contents/Resources/app-update.yml`. NixMug accepts one DMG from `latest-mac.yml` and checks its size and SHA-512. Other providers, signature manifest formats, ambiguous artifacts, malformed configuration, and unsafe paths are rejected. Electron updater configuration is stored in plain text in the app. Do not put secrets in it.

For either updater, NixMug checks the HTTPS source, Developer ID Team, version, build, architecture, CDHash, and full bundle contents. It compares the candidate in the DMG with the app already on disk. The digest includes symlink targets. Links that escape the bundle and unsupported file types are rejected. A successful adoption records the verified DMG for restoration and keeps up to two earlier versions for restoration. It does not move, replace, launch, or edit the app at its existing path, and it does not change app data. If verification, pinning, or state recording fails, the prior record and root are preserved.

For an externally placed app, `mug app restore NAME [--previous | --generation N]` revalidates and prints the pinned DMG path. It does not write to the external `.app`. The user can inspect the DMG manually. The external app stays at its original path.

See [the app lifecycle and command guide](../docs/apps.md) for supported installation, import, synchronization, and restore workflows. Updater format references include [Sparkle configuration](https://sparkle-project.org/documentation/customization/), [Sparkle feeds and signatures](https://sparkle-project.org/documentation/), and [electron-builder auto-update](https://www.electron.build/docs/features/auto-update/).
