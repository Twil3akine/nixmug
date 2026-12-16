package macapp

import (
	"bufio"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

type Installer struct {
	Team, SHA256 string
	Receipts     map[string]string
}

type installerComponent struct {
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

func (rec Installer) Valid(name string) bool {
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

func installerTool(path string, args ...string) (string, error) {
	cmd := exec.Command(path, args...)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (rec Installer) CheckReceipts() error {
	for id, version := range rec.Receipts {
		out, err := installerTool("/usr/sbin/pkgutil", "--pkg-info", id)
		fields := map[string]string{}
		for _, line := range strings.Split(out, "\n") {
			k, v, _ := strings.Cut(line, ": ")
			fields[k] = v
		}
		if err != nil || fields["volume"] != "/" || fields["package-id"] != id || fields["version"] != version {
			return fmt.Errorf("installed receipt %s does not match version %s", id, version)
		}
	}
	return nil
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
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		err = errors.New("no supported PKG receipts")
	}
	return parts, err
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
			// No app files are copied for PKGs. Validate the exact plist path
			// and let codesign verify the sealed bundle, including nested code.
			plist := filepath.Join(path, "Contents", "Info.plist")
			if resolved, err := filepath.EvalSymlinks(plist); err != nil || resolved != plist {
				return "", fmt.Errorf("cannot resolve a regular app identity for %s", part.ID)
			}
			identity, err := readBundleIdentity(path)
			if err != nil || identity.ID != bundle.ID || identity.Version != bundle.Version || identity.Build != bundle.Build {
				return "", fmt.Errorf("installed app differs from the signed metadata for %s", part.ID)
			}
			if _, err := installerTool("/usr/bin/codesign", "--verify", "--strict", "--deep", "-R=anchor apple generic and certificate leaf[subject.OU] = \""+team+"\"", path); err != nil {
				return "", fmt.Errorf("cannot match the app signature to the installer team for %s", part.ID)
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
		if err := rec.CheckReceipts(); err != nil {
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

// VerifyInstallation also matches the installed app and component receipts
// immediately before removing another manager's recovery source.
func (rec Installer) VerifyInstallation(state string) error {
	_, err := rec.verifyStored(state, true)
	return err
}

func (rec Installer) verifyStored(state string, installed bool) (string, error) {
	path, err := rec.StorePath(state)
	if err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp("", "nixmug-restore-pkg-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	_, actual, err := inspectInstaller(path, filepath.Join(dir, "metadata"), installed)
	if err != nil {
		return "", err
	}
	if actual.SHA256 != rec.SHA256 || actual.Team != rec.Team || !maps.Equal(rec.Receipts, actual.Receipts) {
		return "", errors.New("installer digest, signing identity or receipts changed")
	}
	return path, nil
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
