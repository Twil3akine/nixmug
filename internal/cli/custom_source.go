package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"nixmug/internal/nix"
	"nixmug/internal/versions"
)

var githubFlake = regexp.MustCompile(`^github:[A-Za-z0-9-]+/[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)?$`)

func validFlake(source string) bool {
	ref, attr, ok := strings.Cut(source, "#")
	if !ok || !validNixAttribute(attr) || !safeInventoryText(source) {
		return false
	}
	if local, ok := strings.CutPrefix(ref, "path:"); ok {
		return filepath.IsAbs(local) && local != "/" && filepath.Clean(local) == local && !strings.ContainsAny(local, "?%\\")
	}
	return githubFlake.MatchString(ref)
}

func validPackageSource(kind, source string) bool {
	return kind == "store" && storePathPattern.MatchString(source) || kind == "flake" && validFlake(source)
}

func storeID(output string) string {
	id, _, _ := strings.Cut(filepath.Base(output), "-")
	return id
}

// A custom output uses its actual store hash as the root identifier. It
// must never be interpreted as a Git revision or as an entry in nixpkgs.
func validSourceRevision(source, output, rev, ref string) bool {
	if source == "" {
		return nix.ValidRevision(rev)
	}
	return ref == "" && storePathPattern.MatchString(output) && rev == storeID(output) && (source == output || validFlake(source))
}

func customRecord(ctx context.Context, source string) (packageRecord, error) {
	return resolveCustomRecord(ctx, source, false)
}

func resolveCustomRecord(ctx context.Context, source string, offline bool) (packageRecord, error) {
	var r packageRecord
	r.Source = source
	if storePathPattern.MatchString(source) {
		r.Output = source
	} else {
		if !validFlake(source) {
			return r, errors.New("use path:/absolute/directory#attribute or github:OWNER/REPO[/REF]#attribute")
		}
		binary, err := nix.Locate()
		if err != nil {
			return r, err
		}
		cmd := exec.CommandContext(ctx, binary, "eval", "--no-write-lock-file", "--option", "allow-import-from-derivation", "false", "--option", "accept-flake-config", "false", "--json", "--apply", `p: { output = p.outPath; version = p.version or ""; main = p.meta.mainProgram or ""; }`, source)
		if offline {
			cmd.Args = append(cmd.Args, "--offline")
		}
		cmd.Env = nix.ProcessEnvironment(os.Environ())
		var result struct{ Output, Version, Main string }
		b, err := cmd.Output()
		if err != nil || json.Unmarshal(b, &result) != nil || !storePathPattern.MatchString(result.Output) || !safeInventoryText(result.Version) || result.Main != "" && !validCommand(result.Main) {
			return r, errors.New("cannot resolve the specified flake package without writing its lock file")
		}
		r.Output, r.ResolvedVersion, r.MainProgram = result.Output, result.Version, result.Main
	}
	r.Revision = storeID(r.Output)
	return r, nil
}

func buildCustom(paths userPaths, name string, record packageRecord) (out packageRecord, err error) {
	if record.Source == "" || !validSourceRevision(record.Source, record.Output, record.Revision, record.NixpkgsRef) {
		return out, errors.New("invalid custom Nix source")
	}
	root, err := uniqueRootName(paths, name, record.Revision)
	if err != nil {
		return out, err
	}
	record.Root = root
	link := packageRootForRecord(paths, record)
	target := record.Output
	if _, err := os.Stat(record.Output); errors.Is(err, os.ErrNotExist) && validFlake(record.Source) {
		resolved, err := customRecord(context.Background(), record.Source)
		if err != nil || resolved.Output != record.Output {
			return out, errors.New("the flake no longer resolves to this exact output")
		}
		target = record.Source
	}
	if err := nix.Command("build", "--no-write-lock-file", "--option", "accept-flake-config", "false", "--option", "allow-import-from-derivation", "false", "--out-link", link, target).Run(); err != nil {
		return out, fmt.Errorf("could not realize custom output: %w", err)
	}
	actual, err := os.Readlink(link)
	if err != nil {
		return out, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, forgetRoot(paths, root, actual))
		}
	}()
	if actual != record.Output {
		return out, errors.New("custom output changed while building")
	}
	commands, err := packageCommands(actual)
	if err != nil {
		return out, err
	}
	if len(record.Commands) > 0 && !slices.Equal(commands, record.Commands) {
		return out, errors.New("custom package commands changed")
	}
	record.Commands = commands
	return record, nil
}

func runCustom(paths userPaths, name string, r packageRecord, args []string) error {
	root, err := os.Readlink(packageRootForRecord(paths, r))
	if err != nil || root != r.Output {
		return errors.New("missing or changed output, run mug sync")
	}
	main := r.MainProgram
	if main == "" && slices.Contains(r.Commands, name) {
		main = name
	}
	if main == "" && len(r.Commands) == 1 {
		main = r.Commands[0]
	}
	if !slices.Contains(r.Commands, main) {
		return errors.New("no unique main command, run one of the commands shown in mug list")
	}
	cmd := exec.Command(filepath.Join(root, "bin", main), args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

func customUpgrade(old, next packageRecord) error {
	if old.Output == next.Output {
		return nil
	}
	cmp, ok := versions.Compare(next.displayVersion(), old.displayVersion())
	if !ok || cmp < 0 {
		return errors.New("cannot confirm a non-downgrading flake update")
	}
	return nil
}
