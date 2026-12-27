# Release history

Complete notes, checksums and limitations are in [GitHub Releases](https://github.com/Twil3akine/nixmug/releases).

## [v1.0.2](https://github.com/Twil3akine/nixmug/releases/tag/v1.0.2)

- `mug update` shows when it starts scanning your Mac and how many items it will check online. JSON output stays unchanged.
- Recovery checks recognize launchers such as OrbStack’s `orb` when a link in your home directory still points to the recorded command. This fixes a false warning without changing the link.
- When you refresh a local recovery copy of Zen Browser, NixMug can now compare beta versions such as `1.26b` and `1.28b`.

To upgrade from v1.0.1, rerun the installer and check `mug version`. Your existing records still work.

## [v1.0.1](https://github.com/Twil3akine/nixmug/releases/tag/v1.0.1)

- Start with the same [installer](README.md#quick-start) in the README, CLI guide and Wiki. Project examples now sync edited settings before running commands. Help and fish completions show the options each command accepts.
- Preview services, App Store apps and supported installers before creating a configuration. Homebrew recovery asks for confirmation before applying changes.
- Verify stored backups even when the current configuration cannot be parsed. Pruning checks obsolete objects before removing their records.
- Repair missing commands without declaring them again. Keep distinct app archives in transfers and handle a verified CLI-only transfer without a separate app folder.
- Keep Nix-backed app recovery choices during batch refreshes, check recorded launchers before removal and handle publisher URLs whose release and build numbers match.

To upgrade from v1.0.0, rerun the installer and check `mug version`. Your existing records still work.

## [v1.0.0](https://github.com/Twil3akine/nixmug/releases/tag/v1.0.0)

The first stable release documents the [1.x compatibility policy](docs/cli.md#compatibility-in-1x), installation, updates and removal of the CLI. It adds macOS checks for contributions and tags, issue and pull request templates, and a [security policy](SECURITY.md).

If you use v0.8.1, rerun the installer and check `mug version`. Your packages, recovery choices and configuration keep their existing formats. No reimport or service activation is needed.

## Earlier releases

- [v0.8.1](https://github.com/Twil3akine/nixmug/releases/tag/v0.8.1) added prerequisite checks for project login items and explained permission changes during configuration recovery.
- [v0.8.0](https://github.com/Twil3akine/nixmug/releases/tag/v0.8.0) added opt-in transfer of supported scheduled Python scripts.
- [v0.7.4](https://github.com/Twil3akine/nixmug/releases/tag/v0.7.4) separated transfer candidates, files to copy and manual follow-up.
- [v0.7.3](https://github.com/Twil3akine/nixmug/releases/tag/v0.7.3) fixed the order of repeated configuration saves. If upgrading from an earlier release, review and save your current settings before pruning.

**Older installers** — In v0.3.0 and earlier, `mug remove` can delete tools even when given `--help` or `--dry-run`. Upgrade before previewing a removal.
