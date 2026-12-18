package macapp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// InstallerURL limits substitution to an approved public HTTPS path.
// A URL selects a candidate only. Verification still uses the signed PKG.
func InstallerURL(template, version string) (string, error) {
	const field = "{version}"
	u, err := url.Parse(template)
	if err != nil || len(template) > 2048 || !strings.Contains(u.Path, field) || strings.Contains(u.Host, field) || strings.ContainsAny(strings.ReplaceAll(template, field, ""), "{}%\\") || !receiptVersion.MatchString(version) {
		return "", errors.New("use {version} in the path of a public HTTPS URL")
	}
	source := strings.ReplaceAll(template, field, version)
	if err := validateAppSourceURL(source); err != nil {
		return "", err
	}
	parsed, err := url.Parse(source)
	if err != nil || parsed.String() != source || parsed.Host != u.Host || strings.Contains(source, "#") || filepath.Clean(parsed.Path) != parsed.Path {
		return "", errors.New("noncanonical installer URL")
	}
	return source, nil
}

// A signed app may have advanced beyond the package receipt.
func (rec Installer) InstalledVersion(name string) (string, error) {
	if !rec.Valid(name) {
		return "", errors.New("invalid installer declaration")
	}
	if rec.App == "" {
		fields, err := installedReceipt(context.Background(), name)
		if err != nil {
			return "", err
		}
		return fields["version"], nil
	}
	path := filepath.Join("/Applications", rec.App)
	if err := verifyInstallerApp(context.Background(), path, rec.Team); err != nil {
		return "", err
	}
	v, err := installerTool("/usr/bin/plutil", "-extract", "CFBundleShortVersionString", "raw", "-o", "-", filepath.Join(path, "Contents/Info.plist"))
	return strings.TrimSpace(v), err
}

// FetchInstaller accepts a flat package or one regular top-level package in
// a read-only DMG. No downloaded artifact is opened in Installer or executed.
func FetchInstaller(dir, template, version string) (string, error) {
	source, err := InstallerURL(template, version)
	if err != nil {
		return "", err
	}
	pkg := filepath.Join(dir, "release.pkg")
	media := pkg
	if strings.EqualFold(filepath.Ext(source), ".dmg") {
		media = filepath.Join(dir, "release.dmg")
	}
	if err := fetchDirectMedia(media, source); err != nil {
		return "", fmt.Errorf("cannot retrieve installer: %w", err)
	}
	if media == pkg {
		return pkg, nil
	}
	if isZipMedia(media) {
		return "", errors.New("expected a disk image, got ZIP")
	}
	mount, err := os.MkdirTemp("", "nixmug-pkg-mount-")
	if err != nil {
		return "", err
	}
	defer os.Remove(mount)
	detach, err := openAppMedia(media, mount)
	if err != nil {
		return "", err
	}
	defer detach()
	entries, err := os.ReadDir(mount)
	if err != nil {
		return "", err
	}
	var selected string
	for _, entry := range entries {
		if !strings.EqualFold(filepath.Ext(entry.Name()), ".pkg") {
			continue
		}
		if selected != "" || !entry.Type().IsRegular() {
			return "", errors.New("expected one regular PKG at the root of the DMG")
		}
		selected = filepath.Join(mount, entry.Name())
	}
	if selected == "" {
		return "", errors.New("no top-level package in the DMG")
	}
	if err := snapshotLocalMedia(pkg, selected); err != nil {
		return "", err
	}
	if err := detach(); err != nil {
		return "", err
	}
	return pkg, nil
}

func (rec Installer) VerifySource(state, name, dir string) error {
	if err := rec.CheckInstalled(); err != nil {
		return err
	}
	if _, err := rec.Restore(state); err != nil {
		return err
	}
	version, err := rec.InstalledVersion(name)
	if err != nil {
		return err
	}
	path, err := FetchInstaller(dir, rec.Source, version)
	if err != nil {
		return err
	}
	digest, _, err := hashFileSHA256SHA512(path)
	if err != nil || digest != rec.SHA256 {
		return errors.New("publisher download differs from the verified recovery PKG")
	}
	return rec.CheckInstalled()
}
