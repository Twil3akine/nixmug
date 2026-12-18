package macapp

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ExtensionCheck compares the signed embedded extension with the registration
// selected by macOS. Registration alone does not establish process health.
type ExtensionCheck struct {
	ID              string `json:"id,omitempty"`
	Bundled         string `json:"bundled,omitempty"`
	Build           string `json:"bundled_build,omitempty"`
	Registered      string `json:"registered,omitempty"`
	RegisteredBuild string `json:"registered_build,omitempty"`
	ProcessVersion  string `json:"process_version,omitempty"`
	ProcessBuild    string `json:"process_build,omitempty"`
	Pending         bool   `json:"pending,omitempty"`
	State           string `json:"state"`
}

func extensionRegistration(list, team, id, version, build string) ExtensionCheck {
	check := ExtensionCheck{ID: id, Bundled: version, Build: build, State: "unknown"}
	header := strings.TrimSpace(list) == "0 extension(s)"
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 6 {
			continue
		}
		if fields[0] == "enabled" && fields[1] == "active" {
			header = true
			continue
		}
		key, pair, ok := strings.Cut(fields[3], " (")
		if !header || fields[2] != team || key != id {
			continue
		}
		state := strings.TrimSpace(fields[5])
		if strings.HasPrefix(state, "[terminated") || state == "[activated disabled]" {
			continue
		}
		if strings.HasPrefix(state, "[activated waiting") {
			check.Pending = true
			continue
		}
		v, b, split := strings.Cut(strings.TrimSuffix(pair, ")"), "/")
		if fields[0] != "*" || fields[1] != "*" || state != "[activated enabled]" || !ok || !split || !strings.HasSuffix(pair, ")") || !receiptVersion.MatchString(v) || !receiptVersion.MatchString(b) || check.Registered != "" {
			return ExtensionCheck{ID: id, Bundled: version, Build: build, State: "unknown"}
		}
		check.Registered, check.RegisteredBuild, check.State = v, b, "enabled"
		if v != version || b != build {
			check.State = "different"
		}
	}
	if header && check.Registered == "" {
		check.State = "not enabled"
		if check.Pending {
			check.State = "pending"
		}
	}
	return check
}

func signedBundle(path, team string) (string, string) {
	out, err := installerTool("/usr/bin/codesign", "-dv", "--verbose=4", path)
	if err != nil {
		return "", ""
	}
	fields, err := parseCodeSignatureFields(out)
	if err != nil || !ValidBundleID(fields["Identifier"]) || !developerIDTeamPattern.MatchString(fields["TeamIdentifier"]) ||
		team != "" && fields["TeamIdentifier"] != team || verifyInstallerApp(path, fields["TeamIdentifier"]) != nil {
		return "", ""
	}
	return fields["Identifier"], fields["TeamIdentifier"]
}

// Read the signed bundle at a process path, without assuming that the
// registration already describes a running process during an update.
func extensionIdentity(path, team string) diskIdentity {
	id, _ := signedBundle(path, team)
	if id == "" {
		return diskIdentity{}
	}
	var p struct{ CFBundleIdentifier, CFBundleShortVersionString, CFBundleVersion string }
	data, err := installerTool("/usr/bin/plutil", "-convert", "json", "-o", "-", signedPlist(path))
	if err != nil || json.Unmarshal([]byte(data), &p) != nil || p.CFBundleIdentifier != id ||
		!receiptVersion.MatchString(p.CFBundleShortVersionString) || !receiptVersion.MatchString(p.CFBundleVersion) {
		return diskIdentity{}
	}
	return diskIdentity{ID: id, Version: p.CFBundleShortVersionString, Build: p.CFBundleVersion}
}

func processBundles(processes, name string) []string {
	var matches []string
	for _, line := range strings.Split(processes, "\n") {
		rel, ok := strings.CutPrefix(line, "/Library/SystemExtensions/")
		if !ok || filepath.Clean(line) != line {
			continue
		}
		parts := strings.Split(rel, "/")
		if len(parts) < 3 || parts[1] != name {
			continue
		}
		path := filepath.Join("/Library/SystemExtensions", parts[0], name)
		if !slices.Contains(matches, path) {
			matches = append(matches, path)
		}
	}
	return matches
}

// Old and new processes can overlap. Keep evidence of a mismatch even when
// the correct build also appears in the same snapshot.
func (c *ExtensionCheck) observeProcess(running diskIdentity) {
	if running.ID != c.ID {
		return
	}
	if running.Version != c.Bundled || running.Build != c.Build {
		c.State = "different"
	} else if c.ProcessVersion != "" {
		return
	}
	c.ProcessVersion, c.ProcessBuild = running.Version, running.Build
}

// InspectExtensions is local and read-only. An unregistered optional extension
// is not itself a fault. Never run executables from an inspected bundle.
func InspectExtensions(ctx context.Context, path, id, team string) []ExtensionCheck {
	if appOS != "darwin" || path == "" || !ValidBundleID(id) {
		return nil
	}
	dir := filepath.Join(path, "Contents", "Library", "SystemExtensions")
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return nil
	}
	unknown := ExtensionCheck{State: "unknown"}
	if resolved, err := filepath.EvalSymlinks(dir); err != nil || resolved != dir {
		return []ExtensionCheck{unknown}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []ExtensionCheck{unknown}
	}
	var checks []ExtensionCheck
	var listing, processes string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".systemextension") && !strings.HasSuffix(entry.Name(), ".dext") {
			continue
		}
		if len(checks) == 0 {
			parentID, signer := signedBundle(path, team)
			if parentID != id {
				return []ExtensionCheck{unknown}
			}
			team = signer
			ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			cmd := exec.CommandContext(ctx, "/usr/bin/systemextensionsctl", "list")
			cmd.Env = []string{"LC_ALL=C", "PATH=/usr/bin:/bin"}
			if out, err := cmd.Output(); err == nil {
				listing = string(out)
			}
			ps := exec.CommandContext(ctx, "/bin/ps", "-axo", "comm=")
			ps.Env = cmd.Env
			if out, err := ps.Output(); err == nil {
				processes = string(out)
			}
			cancel()
		}
		if !entry.IsDir() {
			checks = append(checks, unknown)
			continue
		}
		ext := filepath.Join(dir, entry.Name())
		info := extensionIdentity(ext, team)
		if info.ID == "" {
			checks = append(checks, unknown)
			continue
		}
		check := extensionRegistration(listing, team, info.ID, info.Version, info.Build)
		for _, path := range processBundles(processes, entry.Name()) {
			check.observeProcess(extensionIdentity(path, team))
		}
		checks = append(checks, check)
	}
	return checks
}
