# Release history

Complete notes, checksums and limitations are in [GitHub Releases](https://github.com/Twil3akine/nixmug/releases).

## [v1.0.0](https://github.com/Twil3akine/nixmug/releases/tag/v1.0.0)

The first stable release documents the [1.x compatibility policy](docs/cli.md#compatibility-in-1x), installation, updates and removal of the CLI. It adds macOS checks for contributions and tags, issue and pull request templates, and a [security policy](SECURITY.md).

If you use v0.8.1, rerun the installer and check `mug version`. Your packages, recovery choices and configuration keep their existing formats. No reimport or service activation is needed.

## Earlier releases

- [v0.8.1](https://github.com/Twil3akine/nixmug/releases/tag/v0.8.1) added prerequisite checks for project login items and explained permission changes during configuration recovery.
- [v0.8.0](https://github.com/Twil3akine/nixmug/releases/tag/v0.8.0) added opt-in transfer of supported scheduled Python scripts.
- [v0.7.4](https://github.com/Twil3akine/nixmug/releases/tag/v0.7.4) separated transfer candidates, files to copy and manual follow-up.
- [v0.7.3](https://github.com/Twil3akine/nixmug/releases/tag/v0.7.3) fixed the order of repeated configuration saves. If upgrading from an earlier release, review and save your current settings before pruning.

**Older installers** — In v0.3.0 and earlier, `mug remove` can delete tools even when given `--help` or `--dry-run`. Upgrade before previewing a removal.
