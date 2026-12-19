# Security policy

## Report a vulnerability

Use **Security → Report a vulnerability** on [GitHub](https://github.com/Twil3akine/nixmug/security/advisories/new) if available. If the form is unavailable, open an [issue](https://github.com/Twil3akine/nixmug/issues/new) asking only for a private contact channel. Keep reproduction details out of public issues and pull requests.

In private, include the affected `mug version`, macOS version, impact and the smallest example you can reproduce with fictional data. Remove tokens, personal paths, hostnames and signed URL parameters. Never attach configuration backups, complete inventories or transfer directories.

## Supported versions

Security fixes target the latest stable release. Install the [current version](https://github.com/Twil3akine/nixmug/releases/latest) before using removal previews. In v0.3.0 and earlier, `remove` can delete a named tool even when called with `--dry-run` or `--help`.

## Trust boundaries

- Review the [release installer](https://github.com/Twil3akine/nixmug/releases/latest/download/install.sh) before running it. It checks a pinned SHA-256. Anyone who can replace both assets can also replace that digest. The Mac binary uses an ad hoc signature and has no Apple notarization.
- Treat project files, Nix expressions, external package scripts and login items as executable code. Review them before approving a change.
- Keep exports and backups private. For a [transfer](docs/transfer.md), compare the digest with the one you saved separately on the original Mac. Only restore from a source you trust.
