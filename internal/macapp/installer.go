package macapp

import (
	"bufio"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"nixmug/internal/cask"
	"nixmug/internal/versions"
)

type Installer struct {
	Team, SHA256 string
	Source       string
	Receipts     map[string]string
	App, CDHash  string
	Previous     *Installer
}

type installerComponent struct {
	dir      string
	XMLName  xml.Name `xml:"pkg-info"`
	ID       string   `xml:"identifier,attr"`
	Version  string   `xml:"version,attr"`
	Location string   `xml:"install-location,attr"`
	Bundles  []struct {
		Path    string `xml:"path,attr"`
		ID      string `xml:"id,attr"`
		Version string `xml:"CFBundleShortVersionString,attr"`
		Build   string `xml:"CFBundleVersion,attr"`
	} `xml:"bundle"`
}

var installerTeam = regexp.MustCompile(`(?m)^origin=Developer ID Installer: [^\r\n]+ \(([A-Z0-9]{10})\)$`)
var receiptVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,127}$`)
var installerCDHash = regexp.MustCompile(`^[a-f0-9]{40}$`)

func (rec Installer) Valid(name string) bool {
	if rec.Source != "" {
		if _, err := InstallerURL(rec.Source, rec.Receipts[name]); err != nil {
			return false
		}
	}
	if old := rec.Previous; old != nil {
		if old.Previous != nil && (old.Previous.Previous != nil || old.Previous.SHA256 == rec.SHA256) ||
			!old.Valid(name) || !rec.newerThan(name, *old) {
			return false
		}
	}
	if rec.App != "" || rec.CDHash != "" {
		if len(rec.Receipts) != 1 || !cask.ValidBundleName(rec.App) || strings.HasPrefix(rec.App, ".") || !installerCDHash.MatchString(rec.CDHash) {
			return false
		}
	}
	if rec.Receipts[name] == "" || !sha256Hex.MatchString(rec.SHA256) || !developerIDTeamPattern.MatchString(rec.Team) || len(rec.Receipts) > 64 {
		return false
	}
	for id, v := range rec.Receipts {
		if !reverseDNS.MatchString(id) || strings.HasPrefix(id, "-") || !receiptVersion.MatchString(v) {
			return false
		}
	}
	return true
}

// A PKG update must preserve the publisher and component identities. The
// primary version must advance and no supporting component may go backwards.
func (rec Installer) newerThan(name string, old Installer) bool {
	if old.Team != rec.Team || old.SHA256 == rec.SHA256 || len(old.Receipts) != len(rec.Receipts) || old.App != "" && old.App != rec.App {
		return false
	}
	for id, v := range old.Receipts {
		order, ok := versions.Compare(rec.Receipts[id], v)
		if !ok || order < 0 || id == name && order == 0 {
			return false
		}
	}
	return rec.Receipts[name] != "" && old.Receipts[name] != ""
}

func installerTool(path string, args ...string) (string, error) {
	return installerToolContext(context.Background(), path, args...)
}

func installerToolContext(ctx context.Context, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (rec Installer) matchesReceipt(id, version, location string) bool {
	if rec.App == "" {
		return version != "" && version == rec.Receipts[id]
	}
	order, ok := versions.Compare(version, rec.Receipts[id])
	return rec.Valid(id) && ok && order <= 0 && location == "Applications/"+rec.App
}

func installedReceipt(ctx context.Context, id string) (map[string]string, error) {
	out, err := installerToolContext(ctx, "/usr/sbin/pkgutil", "--pkg-info", id)
	fields := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, ": ")
		fields[k] = v
	}
	if err != nil || fields["volume"] != "/" || fields["package-id"] != id {
		return nil, fmt.Errorf("missing installed receipt %s on the system volume", id)
	}
	return fields, nil
}

func (rec Installer) CheckInstalled() error {
	_, err := rec.InspectInstalled(context.Background())
	return err
}

// InspectInstalled returns true only after confirming every receipt and
// any declared app identity. An error with true indicates verified drift.
func (rec Installer) InspectInstalled(ctx context.Context) (bool, error) {
	if len(rec.Receipts) == 0 {
		return false, fmt.Errorf("missing installer receipt identity")
	}
	path := filepath.Join("/Applications", rec.App)
	if rec.App != "" {
		if err := verifyInstallerApp(ctx, path, rec.Team); err != nil {
			return false, err
		}
	}
	var drift error
	for id, version := range rec.Receipts {
		fields, err := installedReceipt(ctx, id)
		if err != nil {
			return false, err
		}
		location := fields["location"]
		if rec.App != "" && location == "Applications" {
			// A receipt rooted at /Applications must own this app's plist.
			files, err := installerToolContext(ctx, "/usr/sbin/pkgutil", "--files", id)
			if err == nil && strings.Contains("\n"+files+"\n", "\n"+rec.App+"/Contents/Info.plist\n") {
				location += "/" + rec.App
			}
		}
		if !receiptVersion.MatchString(fields["version"]) || rec.App != "" && location != "Applications/"+rec.App {
			return false, fmt.Errorf("cannot verify installed receipt %s for this package", id)
		}
		if !rec.matchesReceipt(id, fields["version"], location) {
			drift = fmt.Errorf("installed receipt %s does not match the recovery package %s", id, version)
		}
	}
	if rec.App != "" {
		out, err := installerToolContext(ctx, "/usr/bin/codesign", "-dv", "--verbose=4", path)
		hash, parseErr := parseBundleCDHash(out)
		if err != nil || parseErr != nil {
			return false, fmt.Errorf("cannot verify the code hash for %s", rec.App)
		}
		if hash != rec.CDHash {
			drift = fmt.Errorf("%s has changed since the recovery PKG was saved", rec.App)
		}
	}
	return true, drift
}

// Read the component metadata from a flat installer without running scripts
// or unpacking payloads. Some products install multiple component packages.
func readComponents(dir string) ([]installerComponent, error) {
	var parts []installerComponent
	seen := map[string]bool{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if strings.HasSuffix(entry.Name(), ".pkg") {
			if !entry.IsDir() {
				return nil, errors.New("expected a regular component directory")
			}
			path = filepath.Join(path, "PackageInfo")
		} else if entry.Name() != "PackageInfo" {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 || len(parts) >= 64 {
			return nil, errors.New("unsupported installer metadata")
		}
		raw, err := os.ReadFile(path)
		var part installerComponent
		if err != nil || xml.Unmarshal(raw, &part) != nil || seen[part.ID] {
			return nil, errors.New("invalid or duplicate installer component")
		}
		seen[part.ID] = true
		part.dir = filepath.Dir(path)
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		err = errors.New("no supported PKG receipts")
	}
	return parts, err
}

func signedPlist(path string) string {
	if filepath.Ext(path) == ".dext" {
		return filepath.Join(path, "Info.plist")
	}
	return filepath.Join(path, "Contents", "Info.plist")
}

func verifyInstallerApp(ctx context.Context, path, team string) error {
	plist := signedPlist(path)
	if resolved, err := filepath.EvalSymlinks(plist); err != nil || resolved != plist {
		return fmt.Errorf("cannot resolve a regular app identity for %s", filepath.Base(path))
	}
	if _, err := installerToolContext(ctx, "/usr/bin/codesign", "--verify", "--strict", "--deep", "-R=anchor apple generic and certificate leaf[subject.OU] = \""+team+"\"", path); err != nil {
		return fmt.Errorf("cannot match the app signature to the installer team for %s", filepath.Base(path))
	}
	return nil
}

// A receipt is evidence of installation, not proof of today's app identity.
func checkInstallerApps(parts []installerComponent, team string) (string, error) {
	var primary string
	for _, part := range parts {
		for _, bundle := range part.Bundles {
			path := filepath.Join("/", part.Location, bundle.Path)
			if filepath.Dir(path) != "/Applications" || filepath.Base(path) == ".app" || !strings.HasSuffix(path, ".app") {
				continue
			}
			if err := verifyInstallerApp(context.Background(), path, team); err != nil {
				return "", err
			}
			identity, err := readBundleIdentity(path)
			if err != nil || identity.ID != bundle.ID || identity.Version != bundle.Version || identity.Build != bundle.Build {
				return "", fmt.Errorf("installed app differs from the signed metadata for %s", part.ID)
			}
			if primary == "" || !strings.HasPrefix(filepath.Base(path), ".") && part.ID == bundle.ID {
				primary = part.ID
			}
		}
	}
	if primary == "" {
		return "", errors.New("no verifiable top-level app in /Applications")
	}
	return primary, nil
}

func inspectInstaller(path, metadata string, installed bool) (string, Installer, error) {
	var rec Installer
	if appOS != "darwin" || appArch != "arm64" {
		return "", rec, errors.New("PKG support requires Apple Silicon macOS")
	}
	if _, err := installerTool("/usr/sbin/pkgutil", "--check-signature", path); err != nil {
		return "", rec, errors.New("cannot verify the installer signature")
	}
	out, err := installerTool("/usr/sbin/spctl", "--assess", "--type", "install", "-vv", path)
	m := installerTeam.FindStringSubmatch(out)
	if err != nil || m == nil || !strings.Contains(out, "\nsource=Notarized Developer ID\n") {
		return "", rec, errors.New("Gatekeeper did not confirm a notarized Developer ID Installer")
	}
	rec.Team = m[1]
	rec.SHA256, _, err = hashFileSHA256SHA512(path)
	if err != nil {
		return "", rec, err
	}
	if _, err := installerTool("/usr/sbin/pkgutil", "--expand", path, metadata); err != nil {
		return "", rec, errors.New("cannot inspect the flat installer package")
	}
	parts, err := readComponents(metadata)
	if err != nil {
		return "", rec, err
	}
	rec.Receipts = make(map[string]string)
	for _, part := range parts {
		rec.Receipts[part.ID] = part.Version
	}
	name := parts[0].ID
	if !rec.Valid(name) {
		return "", rec, errors.New("unsupported package identifiers or versions")
	}
	if installed {
		if err := rec.CheckInstalled(); err != nil {
			return "", rec, err
		}
		name, err = checkInstallerApps(parts, rec.Team)
		if err != nil {
			return "", rec, err
		}
	}
	return name, rec, nil
}

// InspectInstaller takes a private snapshot for both inspection and pinning.
func InspectInstaller(source, dir string, installed bool) (string, Installer, error) {
	if !strings.EqualFold(filepath.Ext(source), ".pkg") {
		return "", Installer{}, errors.New("expected a local .pkg file")
	}
	path := filepath.Join(dir, "installer.pkg")
	if err := snapshotLocalMedia(path, source); err != nil {
		return "", Installer{}, err
	}
	return inspectInstaller(path, filepath.Join(dir, "metadata"), installed)
}

// InspectUpdatedInstaller handles an app that updated itself after the last
// Installer run. The older receipt must still identify this exact app.
func InspectUpdatedInstaller(source, dir string) (string, Installer, error) {
	name, rec, err := InspectInstaller(source, dir, false)
	if err != nil {
		return "", Installer{}, err
	}
	if len(rec.Receipts) != 1 {
		return "", Installer{}, errors.New("--match-app requires one installer component")
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", Installer{}, err
	}
	full := filepath.Join(base, "expanded")
	if _, err := installerTool("/usr/sbin/pkgutil", "--expand-full", filepath.Join(base, "installer.pkg"), full); err != nil {
		return "", Installer{}, errors.New("cannot read the signed installer payload")
	}
	parts, err := readComponents(full)
	if err != nil || len(parts) != 1 || parts[0].ID != name || parts[0].Version != rec.Receipts[name] || parts[0].Location != "/Applications" {
		return "", Installer{}, errors.New("expected one component installed in /Applications")
	}
	payload := filepath.Join(parts[0].dir, "Payload")
	files, err := os.ReadDir(payload)
	if err != nil || len(files) != 1 || !files[0].IsDir() || !cask.ValidBundleName(files[0].Name()) {
		return "", Installer{}, errors.New("expected only one top-level app in the payload")
	}
	rec.App = files[0].Name()
	found := false
	for _, b := range parts[0].Bundles {
		if b.Path == "./"+rec.App || b.Path == rec.App {
			if order, ok := versions.Compare(b.Version, rec.Receipts[name]); found || !ok || order != 0 {
				return "", Installer{}, errors.New("ambiguous app identity or package version")
			}
			found = true
		}
	}
	if !found {
		return "", Installer{}, errors.New("payload app is missing from the package metadata")
	}
	path := filepath.Join(payload, rec.App)
	if err := verifyInstallerApp(context.Background(), path, rec.Team); err != nil {
		return "", Installer{}, err
	}
	if rec.CDHash, err = bundleCDHash(path); err != nil {
		return "", Installer{}, err
	}
	if _, err := checkInstallerApps(parts, rec.Team); err != nil {
		return "", Installer{}, err
	}
	if err := rec.CheckInstalled(); err != nil {
		return "", Installer{}, err
	}
	return name, rec, nil
}

func (rec Installer) Root(state string) string {
	return filepath.Join(state, "installers", rec.SHA256+".pkg")
}

func (rec Installer) StorePath(state string) (string, error) {
	target, err := os.Readlink(rec.Root(state))
	if err != nil || filepath.Dir(target) != "/nix/store" || filepath.Clean(target) != target || !strings.HasSuffix(target, "-installer.pkg") {
		return "", errors.New("missing or invalid Nix root for the recovery package")
	}
	if info, err := os.Lstat(target); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("missing PKG in the Nix store")
	}
	return target, nil
}

func (rec Installer) Restore(state string) (string, error) {
	return rec.verifyStored(state, false)
}

// SamePackage compares the media independently of local history and app checks.
func (rec Installer) SamePackage(other Installer) bool {
	return rec.SHA256 == other.SHA256 && rec.Team == other.Team && maps.Equal(rec.Receipts, other.Receipts)
}

// VerifyInstallation also matches the installed app and component receipts
// immediately before removing another manager's recovery source.
func (rec Installer) VerifyInstallation(state string) error {
	_, err := rec.verifyStored(state, true)
	return err
}

func (rec Installer) verifyStored(state string, installed bool) (string, error) {
	dir, err := os.MkdirTemp("", "nixmug-restore-pkg-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	return rec.inspectStored(state, filepath.Join(dir, "metadata"), installed)
}

func (rec Installer) inspectStored(state, metadata string, installed bool) (string, error) {
	path, err := rec.StorePath(state)
	if err != nil {
		return "", err
	}
	_, actual, err := inspectInstaller(path, metadata, installed)
	if err != nil {
		return "", err
	}
	if !rec.SamePackage(actual) {
		return "", errors.New("installer digest, signing identity or receipts changed")
	}
	return path, nil
}

// VerifyReplacement compares both notarized packages, even when the original
// receipt has been superseded by a newer installation.
func (old Installer) VerifyReplacement(state, dir string, next Installer) error {
	before := filepath.Join(dir, "previous-metadata")
	if _, err := old.inspectStored(state, before, false); err != nil {
		return err
	}
	identities := func(meta string) (map[string]string, error) {
		parts, err := readComponents(meta)
		if err != nil {
			return nil, err
		}
		apps := map[string]string{}
		for _, part := range parts {
			for _, b := range part.Bundles {
				path := filepath.Join("/", part.Location, b.Path)
				if filepath.Dir(path) != "/Applications" || !strings.HasSuffix(path, ".app") {
					continue
				}
				if apps[path] != "" || !ValidBundleID(b.ID) {
					return nil, errors.New("ambiguous application identity in PKG")
				}
				apps[path] = b.ID
			}
		}
		return apps, nil
	}
	a, err := identities(before)
	if err != nil {
		return err
	}
	b, err := identities(filepath.Join(dir, "metadata"))
	if err != nil || len(a) == 0 || old.Team != next.Team || !maps.Equal(a, b) {
		return errors.New("installer signing team, app paths or bundle IDs differ")
	}
	return nil
}

// Release only a verified root after its replacement has been committed.
func (rec Installer) Release(state string) error {
	path, err := rec.Restore(state)
	if err != nil {
		return err
	}
	if current, err := os.Readlink(rec.Root(state)); err != nil || current != path {
		return errors.New("installer root changed, leaving it in place")
	}
	return os.Remove(rec.Root(state))
}

func (rec Installer) Pin(state, dir string) (func() error, error) {
	target, err := runAppTool("nix-store", "--add-fixed", "sha256", filepath.Join(dir, "installer.pkg"))
	target = strings.TrimSpace(target)
	if err != nil || filepath.Dir(target) != "/nix/store" || !strings.HasSuffix(target, "-installer.pkg") {
		return nil, errors.New("could not save the PKG in Nix")
	}
	root := rec.Root(state)
	if err := addExistingAppRoot(filepath.Dir(root), root, target); err != nil {
		return nil, err
	}
	undo := func() error {
		if actual, err := os.Readlink(root); err != nil || actual != target {
			return errors.New("cannot remove a changed installer root")
		}
		return os.Remove(root)
	}
	stored, err := rec.StorePath(state)
	if err != nil {
		return nil, errors.Join(err, undo())
	}
	if digest, _, err := hashFileSHA256SHA512(stored); err != nil || digest != rec.SHA256 {
		return nil, errors.Join(errors.New("the stored PKG differs from the verified input"), undo())
	}
	parts, err := readComponents(filepath.Join(dir, "metadata"))
	if err == nil {
		_, err = checkInstallerApps(parts, rec.Team)
	}
	if err != nil {
		return nil, errors.Join(err, undo())
	}
	return undo, nil
}

// Open leaves installation and authentication to macOS. Keep the reviewed
// snapshot available until that Installer instance exits.
func (rec Installer) Open(source, dir string) error {
	origin, err := localDMGQuarantineOrigin(source)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "installer.pkg")
	if err := appQuarantine(path, origin); err != nil {
		return err
	}
	fmt.Println("A PKG can run scripts and change system services. Opening Installer does not save a recovery record.")
	fmt.Print("Type yes to open this package in macOS Installer: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "yes" {
		fmt.Println("Installer was not opened.")
		return nil
	}
	if hash, _, err := hashFileSHA256SHA512(path); err != nil || hash != rec.SHA256 {
		return errors.New("the reviewed installer changed")
	}
	if _, err := installerTool("/usr/bin/open", "-n", "-W", "-a", "/System/Library/CoreServices/Installer.app", path); err != nil {
		return errors.New("macOS could not open Installer")
	}
	fmt.Println("Installer closed. Use mug pkg import with the original PKG to verify an installation.")
	return nil
}
