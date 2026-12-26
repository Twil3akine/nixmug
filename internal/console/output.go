// Package console defines the shared command help and diagnostic format.
package console

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Verbose applies to one invocation of the CLI. Keep extra diagnostics off
// stdout so JSON, shell code, and commands run by the user stay pipeable.
var Verbose bool

func Debugf(format string, args ...any) {
	if Verbose {
		fmt.Fprintf(os.Stderr, format, args...)
	}
}

// Interactive reports whether both output streams can show progress notices.
func Interactive() bool {
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		if info, err := f.Stat(); err != nil || info.Mode()&os.ModeCharDevice == 0 {
			return false
		}
	}
	return true
}

// WaitNotice prints one message for a slow interactive operation. Call
// the returned function before printing the result.
func WaitNotice(message string) func() {
	if Verbose || !Interactive() {
		return func() {}
	}
	stderr := os.Stderr
	done := make(chan struct{})
	timer := time.AfterFunc(2*time.Second, func() {
		fmt.Fprintln(stderr, message)
		close(done)
	})
	return func() {
		if timer.Stop() {
			close(done)
		} else {
			<-done
		}
	}
}

// DetailHint avoids suggesting an option the caller already used.
func DetailHint() string {
	if Verbose {
		return ""
	}
	return " Use -v for details."
}

// Overview keeps the common commands together. Help retains the full reference.
const Overview = `NixMug · CLI tools and Mac apps

  mug add NAME...        Install CLI tools or preview recovery for an app path
  mug remove NAME...     Remove CLI tools or move Mac apps to Trash
  mug list               Show managed packages, versions and commands
  mug update             Check for updates without changing anything
  mug upgrade [NAME...]  Update selected or all managed CLI tools except pins
  mug rollback NAME      Restore a previous CLI version and its request
  mug sync --dry-run     Preview changes from config.toml
  mug doctor             Check this terminal, installed apps and recovery records

Try mug add ripgrep fd or mug doctor rg.
Use -v for details or mug help for all commands.
`

// Usage is the full reference shown for both executable names.
const Usage = `NixMug manages CLI tools with Nix and checks for updates across your Mac.
Add -v or --verbose for details, for example mug remove fd --dry-run -v.
After mug run NAME, all options go to NAME.

Inspect software
  mug search QUERY                      Find packages in your Nix channel
  mug list [NAME...]                    Show managed tools, Mac apps and versions
  mug list --verbose [NAME...]          Show revisions and every PATH candidate (-v)
  mug list --all [--json] [NAME...]     Include other sources on this Mac
  mug doctor [--json] [-v | --verbose]  Check local packages, apps and recovery records
  mug doctor NAME [-v | --verbose]      Check commands, apps and recovery versions
  mug version                           Show the NixMug version and build
  mug completion fish                   Print fish completions for mug
  mug update [--all | NAME...]          Check for updates without applying them
             [--offline | --registries] [--json]

Manage CLI tools
  mug add NAME... [--as COMMAND]        Install tools. Use mug add --help for Mac apps
  mug config [path | init | check]      Locate, create, or validate config.toml
  mug backup help                       Save, verify, restore or prune private backups
  mug setup                             Check Nix or ask before installing it
  mug install NAME... [--as COMMAND]    Install packages or alias a version
  mug import NAME... [--apply]          Match CLI tools to your flake.lock
  mug import NAME --flake REF#ATTR      Match a custom flake output, add --apply to pin
  mug import NAME --store PATH          Pin an existing store output with --apply
  mug upgrade [NAME... | --all]         Update managed CLI tools, except pins
  mug rollback NAME [--generation N]    Restore a saved CLI version (1 or 2)
  mug sync [--dry-run]                  Preview or apply config.toml and repair commands
  mug sync --recover [NAME...]          Verify surviving links, add --apply to recover
  mug export --dry-run | DIRECTORY      Plan or save a private transfer for another Mac
             [--include-services]       Include eligible user login settings
  mug sync --from DIRECTORY [--dry-run] Restore exact CLI tools into a fresh setup
             [--verify SHA256]          Check the source digest for recovery steps
             [--allow-shadow]           Accept PATH precedence over existing commands
  mug sync --restore-apps [--dry-run]   Restore missing apps after a verified transfer
                          [NAME...]     Optionally select entries by name
  mug run NAME [ARGS...]                Run a package or one of its recorded commands
  mug remove NAME... [--dry-run]        Remove CLI tools or move apps to Trash
  mug remove [--app | --cli] NAME...    Choose when both share a name
  mug migrate COMMAND                   Preview a switch from global npm to NixMug
  mug migrate --brew [NAME...]          Preview Homebrew transfers, add --apply to confirm
  mug migrate --home-manager [OPTIONS]  Retire matching CLI entries after import
  mug migrate --help                    See how to switch providers safely

Manage a project
  mug --project DIR help                Show project commands and options
  mug --project . add NAME...           Keep project commands separate from global tools
  mug --project . sync [--dry-run]      Reproduce shared requests and locked outputs
  mug --project . run COMMAND [ARGS...] Run with project tools and environment
  mug hook fish | zsh | bash            Print an optional hook for approved directories

Use configured providers
  mug upgrade --external [NAME...]      Confirm updates through the current provider
              [--dry-run]               Preview without running providers
  mug sync --external [NAME...]         Review missing Casks and transferred tools
           [--dry-run]                  Preview without running providers

Manage macOS apps
  mug add PATH [--apply]                Preview recovery for an installed .app or PKG
  mug sync --refresh-apps [--dry-run]   Record verified in-app updates and matching PKGs
  mug app recovery NAME                 Choose what happens to a missing app's copy
  mug app help                          Install, import, adopt, sync, or restore
  mug pkg help                          Review signed installers and save recovery PKGs
  mug store help                        Track, update or reinstall App Store purchases
  mug service help                      Inspect or manage user LaunchAgents

Examples
  mug doctor rg
  mug update fd rg
  mug add nodejs@22 --as node22
  mug upgrade ripgrep fd

Run mug help to show this page.
`

// Error prints a diagnostic and an optional underlying error to stderr.
func Error(message string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", message, err)
	} else {
		fmt.Fprintln(os.Stderr, message)
	}
}

// UsageError keeps the command-specific hint visible on a small terminal.
func UsageError(message string) int {
	fmt.Fprintf(os.Stderr, "%s\nRun mug help for all commands.\n", message)
	return 2
}

// ShellQuote quotes one argument for display in a shell command.
func ShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

// RestoreGeneration returns 0 for the current copy, 1 or 2 for saved
// versions and -1 for unsupported arguments. Validate before any mutation.
func RestoreGeneration(args []string) int {
	switch {
	case len(args) == 0:
		return 0
	case len(args) == 1 && args[0] == "--previous":
		return 1
	case len(args) == 2 && args[0] == "--generation":
		switch args[1] {
		case "1":
			return 1
		case "2":
			return 2
		}
	}
	return -1
}
