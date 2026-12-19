package macapp

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"nixmug/internal/console"
	"nixmug/internal/macos"
)

type diskAppIdentity struct{ ID, Version, Build, MinimumOS, Executable string }

func runningMatchesRecord(run macos.RunningCode, rec Record) bool {
	return run.Found && filepath.Clean(run.BundlePath) == filepath.Clean(rec.InstalledPath) && run.Identifier == rec.BundleID && rec.BundleCDHash != "" && strings.EqualFold(run.CDHash, rec.BundleCDHash) && pathWithin(filepath.Join(rec.InstalledPath, "Contents", "MacOS"), run.ExecutablePath)
}

func inspectDiskApp(path string, rec Record) (diskAppIdentity, string) {
	var out diskAppIdentity
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return out, "unknown (managed install path is not a regular .app directory)"
	}
	if err := rejectEscapingSymlinks(path); err != nil {
		return out, "unknown (cannot safely inspect links inside bundle)"
	}
	infoPath := filepath.Join(path, "Contents", "Info.plist")
	text, err := runAppTool("plutil", "-convert", "json", "-o", "-", infoPath)
	if err != nil {
		return out, "unknown (cannot read Info.plist)"
	}
	var p map[string]any
	if json.Unmarshal([]byte(text), &p) != nil {
		return out, "unknown (invalid Info.plist)"
	}
	str := func(k string) string { s, _ := p[k].(string); return s }
	out = diskAppIdentity{ID: str("CFBundleIdentifier"), Version: str("CFBundleShortVersionString"), Build: str("CFBundleVersion"), MinimumOS: str("LSMinimumSystemVersion"), Executable: str("CFBundleExecutable")}
	if out.ID != rec.BundleID || out.Version == "" || out.Build == "" || out.Executable == "" {
		return out, fmt.Sprintf("unknown (cannot verify bundle ID or version/build, on disk ID=%s, version=%s build %s)", out.ID, out.Version, out.Build)
	}
	probe := rec
	probe.BundleVersion, probe.BundleBuild, probe.MinimumOS = out.Version, out.Build, out.MinimumOS
	// Verify the on-disk release first, then compare both identities below.
	probe.BundleCDHash, probe.BundleDigest = "", ""
	if err := verifyAppBundle(path, probe); err != nil {
		return out, fmt.Sprintf("unverified (on disk=%s build %s, signature or content verification failed: %v)", out.Version, out.Build, err)
	}
	hash, err := bundleCDHash(path)
	if err != nil {
		return out, "unverified (cannot read on-disk CDHash)"
	}
	if rec.BundleCDHash == "" {
		return out, fmt.Sprintf("unverified (Nix record has no CDHash, on disk=%s build %s)", out.Version, out.Build)
	}
	if !strings.EqualFold(hash, rec.BundleCDHash) {
		return out, fmt.Sprintf("unverified changes (on disk=%s build %s, Nix record=%s build %s)", out.Version, out.Build, rec.BundleVersion, rec.BundleBuild)
	}
	if rec.BundleDigest != "" && !rec.MatchesBundleContents(path) {
		return out, fmt.Sprintf("unverified bundle content changes (on disk=%s build %s)", out.Version, out.Build)
	}
	return out, fmt.Sprintf("matches Nix record (%s build %s)", out.Version, out.Build)
}

// MatchesBundleContents checks for drift only. It never authorizes a new
// download or supplies trusted updater settings.
func (rec Record) MatchesBundleContents(path string) bool {
	if rec.BundleDigest == "" {
		return false
	}
	digest, err := appBundleDigest(path)
	return err == nil && digest == rec.diskDigest()
}

func bundleCDHash(path string) (string, error) {
	out, err := runAppTool("codesign", "-dv", "--verbose=4", path)
	if err != nil {
		return "", err
	}
	return parseBundleCDHash(out)
}

func parseBundleCDHash(out string) (string, error) {
	var value string
	for _, line := range strings.Split(out, "\n") {
		key, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && key == "CDHash" {
			if value != "" {
				return "", errors.New("duplicate CDHash")
			}
			value = strings.ToLower(v)
		}
	}
	if len(value) != 40 {
		return "", errors.New("missing or invalid CDHash")
	}
	if _, err := hex.DecodeString(value); err != nil {
		return "", errors.New("invalid CDHash")
	}
	return value, nil
}

// Audit checks recorded apps without replacing them or listing the catalog.
func Audit() {
	auditManagedApps(false, nil)
}

// AuditSummary performs the same checks as Audit and keeps the default list
// to one row per app. Full diagnostics stay available through mug app list.
func AuditSummary() {
	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	auditManagedApps(false, table)
	table.Flush()
}

func diskChanges(status string) bool {
	return strings.HasPrefix(status, "unverified changes") || strings.HasPrefix(status, "unverified bundle content changes")
}

func auditManagedApps(showCount bool, table *tabwriter.Writer) int {
	if appOS != "darwin" || appArch != "arm64" {
		if showCount {
			fmt.Println("Managed app checks require an Apple Silicon Mac.")
		}
		return 0
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Managed app state: unknown (%v)\n", err)
		return 1
	}
	code := 0
	if err := refusePendingAppRestore(dir); err != nil {
		fmt.Printf("App restore is incomplete. Manual recovery is required (%v)\n", err)
		code = 1
	}
	state, err := readAppState(filepath.Join(dir, "apps.json"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Managed app state: unknown (%v)\n", err)
		return 1
	}
	if showCount && len(state.Apps) != 0 {
		fmt.Printf("\nArchive checks (%d)\n", len(state.Apps))
	}
	if table != nil && len(state.Apps) != 0 {
		fmt.Fprintln(table, "\nAPP\tRESTORE VERSION\tLOCATION\tSTATUS")
		defer fmt.Fprintln(table, "\nDetails: mug app list -v")
	}
	for _, name := range sortedAppNames(state.Apps) {
		rec := state.Apps[name]
		if err := validateAppRecord(rec, roots, dest); err != nil {
			fmt.Printf("%s: state unknown (cannot verify Nix record)\n", name)
			code = 1
			continue
		}
		disk := "absent"
		if _, err := os.Lstat(rec.InstalledPath); err == nil {
			_, disk = inspectDiskApp(rec.InstalledPath, rec)
		} else if !os.IsNotExist(err) {
			disk = "unknown (cannot inspect install path)"
		}
		run, runErr := appRunningCode(rec.BundleID)
		live := "stopped"
		switch {
		case runErr != nil:
			live = "unknown (cannot verify running code)"
		case run.Found && filepath.Clean(run.BundlePath) != filepath.Clean(rec.InstalledPath):
			live = fmt.Sprintf("different app (PID %d, path differs from managed install)", run.PID)
		case run.Found && !pathWithin(filepath.Join(rec.InstalledPath, "Contents", "MacOS"), run.ExecutablePath):
			live = fmt.Sprintf("unknown (PID %d, executable is outside managed .app/Contents/MacOS)", run.PID)
		case run.Found && run.Identifier != rec.BundleID:
			live = "unknown (running code has a different bundle ID)"
		case run.Found && rec.BundleCDHash == "":
			live = fmt.Sprintf("unknown (PID %d, legacy Nix record has no CDHash)", run.PID)
		case run.Found && !strings.EqualFold(run.CDHash, rec.BundleCDHash):
			live = fmt.Sprintf("unverified running version (PID %d, Nix record=%s build %s)", run.PID, rec.BundleVersion, rec.BundleBuild)
		case run.Found:
			live = fmt.Sprintf("matches Nix record (PID %d, %s build %s)", run.PID, rec.BundleVersion, rec.BundleBuild)
		}
		if table != nil {
			location := "NixMug"
			if rec.Placement == "external" {
				location = "In place"
			}
			status := "Matches"
			switch {
			case disk == "absent":
				status = "Missing"
			case !strings.HasPrefix(disk, "matches Nix record"):
				status = "Check on-disk app"
			case runErr != nil || run.Found && !runningMatchesRecord(run, rec):
				status = "Check running app"
			case run.Found:
				status = "Matches, running"
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", rec.displayName(), rec.BundleVersion, location, status)
			continue
		}
		placement := "NixMug install"
		if rec.Placement == "external" {
			placement = "external .app (read-only): " + rec.InstalledPath
		}
		fmt.Printf("%s: location=%s | running=%s | on disk=%s | Nix record=%s build %s\n", name, placement, live, disk, rec.BundleVersion, rec.BundleBuild)
		if source := appSourceSummary(rec); source != "" {
			fmt.Printf("\tDistribution source: %s\n", source)
		}
		diskDrift := diskChanges(disk)
		liveConflict := strings.Contains(live, "unverified") || strings.Contains(live, "unknown") || strings.Contains(live, "different app")
		if liveConflict {
			fmt.Println("\tAction: Running code does not match the expected location or identity. Check its state, quit the app with the same bundle ID, then run `mug sync` again. You cannot adopt a process running from another path.")
		} else if diskDrift && !rec.AdHoc {
			fmt.Printf("\tAction: The existing app and Nix record are unchanged. You can verify and adopt the on-disk version with `mug app adopt %s` if it matches an official release.\n", name)
		} else if diskDrift {
			fmt.Println("\tAction: The existing app and Nix record are unchanged. Investigate the on-disk version before taking action.")
		}
	}
	return code
}

func (rec Record) displayName() string {
	if console.Verbose || rec.BundleName == "" {
		return rec.Name
	}
	return strings.TrimSuffix(rec.BundleName, ".app")
}

func sortedAppNames(apps map[string]Record) []string {
	names := make([]string, 0, len(apps))
	for name := range apps {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func pathWithin(root, path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
