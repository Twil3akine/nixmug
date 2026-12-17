# Move NixMug to another Mac

Use a full transfer for an Apple Silicon Mac with a fresh NixMug setup. It keeps the exact CLI builds you use today. It also gives you a private folder of recovery files for apps you may want to reinstall.

## On the source Mac

```sh
mug doctor
mug export --dry-run
```

Review any missing records or pending CLI changes. If an app updated itself, `mug sync --refresh-apps --dry-run` previews recovery updates. Omit `--dry-run` to verify and save matching releases first. Otherwise the transfer contains the last recorded copies.

The size estimate counts shared Nix dependencies once before compression. App copies are measured separately. Their actual size can differ after NixMug expands links in Nix-backed apps. A source URL may later serve different bytes or disappear. Full exports include the recorded archives even when a URL is known.

```sh
mug export "$HOME/Mug Transfer"
```

Choose a new directory. Save the **manifest SHA-256** printed on the source Mac separately from the transfer. Copy the entire directory over a trusted channel. Keep it private. Use a Mac filesystem or a copy method that preserves permissions, extended attributes and symbolic links. Nix outputs and bundled applications can contain private data.

For a smaller CLI-only transfer use `mug export "$HOME/Mug Lock" --lock-only`. It includes the package requests and exact outputs without the actual packages or recovery media. It can fail if an output is unavailable on the destination and cannot be fetched or rebuilt exactly.

## On the destination Mac

1. [Install NixMug](../README.md#quick-start), run `mug setup` and put `~/.local/bin` first on `PATH`. Leave `mug config init` for later. The transfer creates the configuration.
2. Replace `SOURCE_DIGEST` below with the 64 hexadecimal characters saved on the source Mac. Use the actual path to your copy.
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

## What moves automatically?

| Source | Result |
| --- | --- |
| Current CLI packages and aliases | Exact outputs and command names, with new per-user links. Channel and version requests are preserved. |
| Local flakes | Pinned to their current output. Your local checkout and absolute source path are omitted. Reconnect the source separately before following updates. |
| App Store | Tracked bundle IDs and names in the full transfer. Sign in with Apple and review `mug store sync --all`. |
| DMGs, ZIPs and signed PKGs | Verified files under `~/NixMug Recovery`. Run `mug add` with an archive to review an app or `mug pkg install` to review an installer. |
| Local and Nix-backed app copies, fonts, completions and links | Independent files in the recovery folder. Review `NEXT-STEPS.txt`, restore the items you need and use `mug add` with the final app path. |
| External providers and user services | A checklist for manual review. No service starts, provider updates or login changes. |

The generated `config.toml` describes the portable requests. It omits comments, provider permissions, local app registrations and raw machine paths. Rollback history, previous media, npm migration backups, credentials, app data, system settings and your Nix configuration are outside the transfer. Keep your original Mac and [private backups](cli.md#private-backups) until you have verified the result.

## Verification and trust

A digest from the source Mac identifies the manifest, which covers the portable lock, generated configuration, Nix cache and recorded recovery items. A digest obtained only from the transferred files cannot establish their origin.

For unsigned local builds, NixMug signs the exported [file cache](https://nix.dev/manual/nix/latest/store/types/local-binary-cache-store) with a [temporary Nix key](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-key-generate-secret). The private key stays outside the export and is removed before publication. Only a matching `--verify` enables that public key for the [Nix copy](https://nix.dev/manual/nix/latest/command-ref/new-cli/nix3-copy) subprocess. NixMug never disables signature checking or edits system trust settings. A managed or multi-user Nix daemon can restrict additional keys. If it rejects a path, keep the source and consult the destination administrator about trusted signing keys.

### If a multi-user Nix daemon refuses a signing key

The preview reports a restricted Nix store when the daemon exposes that information. Existing or already trusted builds still work. If import fails, rerun with the digest from the source Mac. After verification, NixMug can print a cache-only `nix copy` command for a trusted administrator.

The administrator should verify the digest independently, confirm the cache path and use a trusted Nix executable in their own shell. The printed command authorizes the temporary public key for that copy. It does not install commands into a user's home. Once the cache is available, repeat `mug sync --from` with the same digest as your regular user. Keep signature verification enabled and never run NixMug as root.

Licensing and compatibility with a different macOS version still depend on the publisher. Confirm critical tools and applications before retiring your old setup.
