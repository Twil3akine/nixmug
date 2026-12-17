package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"text/tabwriter"

	"nixmug/internal/console"
	"nixmug/internal/nix"
)

// Filter names before evaluating any derivations. A short query can match
// thousands of attributes, including broken aliases and non-package sets.
const searchExpression = `pkgs:
let
  lib = pkgs.lib;
  q = %q;
  matches = lib.filter (n: lib.hasInfix q (lib.toLower n)) (builtins.attrNames pkgs);
  groups = lib.partition (n: lib.hasPrefix q (lib.toLower n)) matches;
  shortest = lib.sort (a: b: builtins.stringLength a < builtins.stringLength b);
  describe = name:
    let
      p = builtins.getAttr name pkgs;
      info = { inherit name; version = lib.getVersion p; };
      result = builtins.tryEval (if lib.isDerivation p && lib.meta.availableOn pkgs.stdenv.hostPlatform p
        then builtins.deepSeq info info else null);
    in if result.success then result.value else null;
in lib.filter (x: x != null) (map describe (lib.take 100 (shortest groups.right ++ shortest groups.wrong)))`

func searchPackages(args []string) int {
	if len(args) != 1 || !validCommand(args[0]) {
		return console.UsageError("usage: mug search QUERY (for example, mug search node)")
	}
	paths, err := pathsForUser()
	if err != nil {
		console.Error("Cannot locate user settings", err)
		return 1
	}
	cfg, err := readConfig(paths)
	if err != nil {
		console.Error("Cannot read user settings", err)
		return 1
	}
	channel := defaultChannel
	if cfg != nil && cfg.channel != "" {
		channel = cfg.channel
	}
	if err := nix.Require(); err != nil {
		console.Error("Searching CLI packages requires Nix", err)
		return 1
	}
	query := strings.ToLower(args[0])
	eval := func(revision string) ([]byte, error) {
		ref := "github:NixOS/nixpkgs/" + revision + "#" + legacyAarch64DarwinPackageSet
		console.Debugf("Searching %s\n", ref)
		return nix.Command("eval", "--json", ref, "--apply", fmt.Sprintf(searchExpression, query)).Output()
	}
	stop := console.WaitNotice("Searching packages…")
	out, err := eval(channel)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		rev, fallbackErr := nix.RetryWithGit(channel, string(exit.Stderr))
		if fallbackErr != nil {
			stop()
			console.Error("Cannot search packages", fallbackErr)
			return 1
		}
		if rev != "" {
			out, err = eval(rev)
		}
	}
	stop()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			console.Error("Nix was not found. Run mug setup first.", nil)
			return 1
		}
		console.Error("Cannot load search results. Check your connection and try again."+console.DetailHint(), nil)
		console.Debugf("%v\n", err)
		if errors.As(err, &exit) {
			console.Debugf("%s\n", exit.Stderr)
		}
		return 1
	}
	var results []struct{ Name, Version string }
	if err := json.Unmarshal(out, &results); err != nil {
		console.Error("Cannot read search results", err)
		return 1
	}
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	count := 0
	for _, p := range results {
		if !validPackageName(p.Name) || !safeInventoryText(p.Version) {
			continue
		}
		if count == 0 {
			fmt.Fprintln(table, "PACKAGE\tVERSION")
		}
		fmt.Fprintf(table, "%s\t%s\n", p.Name, p.Version)
		count++
		if count == 20 {
			break
		}
	}
	table.Flush()
	if count == 0 {
		fmt.Printf("No matching packages for %q on %s. Try a shorter name.\n", args[0], channel)
	} else {
		fmt.Println("\nInstall with mug add NAME.")
	}
	return 0
}

var errMissingPackage = errors.New("package not found")

func missingPackage(name, suggestion string) error {
	if suggestion != "" && safeInventoryText(suggestion) {
		return fmt.Errorf("%w: %q. %s", errMissingPackage, name, suggestion)
	}
	part := name[strings.LastIndex(name, ".")+1:]
	return fmt.Errorf("%w: %q. Try mug search %s", errMissingPackage, name, part[:min(4, len(part))])
}
