# Project-scoped packages

**Proposal only.** The current CLI has no `--project` flag. See the [CLI guide](cli.md) for the per-user commands available today.

## Current behavior

The same user has the same CLI records in every working directory. `mug` and `nixmug` use `~/.local/share/nixmug/nixmug.lock` and keep their garbage collector roots in the same data area. Command links in `~/.local/bin` follow the normal shell search order.

App records live under `~/.local/share/nixmug/apps/`. Managed app copies live under `~/Applications/NixMug`. Installing Nix changes the Mac itself. Migrating an existing npm command changes a user's command path. Both require their own confirmation workflows.

## Proposed behavior

A future release could accept an explicit directory in commands such as `mug --project ./demo install ripgrep` and `mug --project ./demo list`. Until the syntax and storage model are finalized, these examples cannot be run.

| Situation | Expected behavior |
| --- | --- |
| No directory supplied | Use the user's normal records. Do not search the current directory, Git root, or ancestors. |
| An explicitly selected directory | Resolve a canonical path, so a symlink to the same directory selects the same records. |
| A new directory | A read reports that it has no project state. An explicit install can create it. |
| Nested directories | Each selected directory has its own scope. A child never inherits the parent's packages. |
| A name exists in two projects | Each project can keep its own version. Conflicts are checked within the selected scope. |
| A directory moves | Leave the old state in place. A new path starts unregistered until an explicit move operation is designed. |

Project scope would own its package records, roots, and any rollback history. Install, upgrade, list, remove, sync, and run would act only within the chosen scope. Project commands would run against the selected records without publishing links onto the user's global `PATH`. No operation would trigger system-wide garbage collection.

App management, Nix setup, migration from other managers, and shell or system configuration remain outside project scope. The design still needs a storage location and an explicit move procedure.

## Legacy projects

An early prototype stored `nixbrew.lock` and `.nixbrew/` in the working directory. NixMug ignores these files and leaves them untouched. Future project support must not silently adopt, merge, move, or delete legacy records, or transfer packages between user and project scopes.

[Current CLI guide](cli.md) · [Requirements](../REQUIREMENTS.md)
