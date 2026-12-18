package macapp

import (
	"bytes"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"nixmug/internal/console"
	"nixmug/internal/userdir"
)

func fetchAndPinApp(dir, roots string, d Distribution) (Record, error) {
	downloads := filepath.Join(dir, "downloads")
	if err := userdir.EnsureChain(os.Getenv("HOME"), downloads, 0700); err != nil {
		return Record{}, err
	}
	if err := userdir.VerifyDirectory(downloads, true); err != nil {
		return Record{}, err
	}
	download := filepath.Join(dir, "downloads", d.DMGSHA256+mediaExtension(d.DMGURL))
	if _, err := os.Lstat(download); errors.Is(err, os.ErrNotExist) {
		if err := downloadAppDMG(download, d); err != nil {
			return Record{}, err
		}
	} else if err != nil {
		return Record{}, err
	}
	return pinVerifiedAppDMG(dir, roots, d, download)
}

// pinVerifiedAppDMG turns an already verified local DMG into a GC-rooted Nix
// input. The caller owns the download and chooses when it is persisted.
func pinVerifiedAppDMG(dir, roots string, d Distribution, download string) (Record, error) {
	if err := verifyDMGIdentity(download, d); err != nil {
		return Record{}, err
	}
	storePath, err := runAppTool("nix-store", "--add-fixed", "sha256", download)
	if err != nil {
		return Record{}, err
	}
	storePath = strings.TrimSpace(storePath)
	if !filepath.IsAbs(storePath) || strings.ContainsAny(storePath, "\r\n\t ") || !strings.HasPrefix(filepath.Clean(storePath), "/nix/store/") {
		return Record{}, errors.New("nix-store returned an invalid store path")
	}
	rootPath := filepath.Join(roots, d.Name+"-"+d.DMGSHA256)
	rec := pinnedAppRecord(d, storePath)
	if target, err := os.Readlink(rootPath); err == nil && target == storePath {
		if kept, err := historyKeepsRoot(roots, rec); err != nil {
			return Record{}, err
		} else if kept {
			if err := userdir.VerifyDirectory(roots, true); err != nil {
				return Record{}, err
			}
			return rec, nil
		}
	}
	if err := addExistingAppRoot(roots, rootPath, storePath); err != nil {
		return Record{}, err
	}
	return rec, nil
}

func pinnedAppRecord(d Distribution, storePath string) Record {
	return Record{Name: d.Name, BundleName: d.BundleName, SourceURL: d.DMGURL, Version: d.Version, BundleVersion: d.BundleVersion, BundleID: d.BundleID, BundleBuild: d.BundleBuild, TeamID: d.SignatureTeamID, AdHoc: d.AdHocSignature, MinimumOS: d.MinimumOS, Architectures: append([]string(nil), d.Architectures...), DMGSHA256: d.DMGSHA256, DMGSHA512: d.DMGSHA512, SparklePublicKey: d.SparklePublicKey, SparkleEd25519: d.SparkleEd25519, DMGSize: d.DMGSize, StorePath: storePath, SourceKind: d.SourceKind}
}
func checkAppDMGRedirect(source string, req *http.Request, via []*http.Request) error {
	if len(via) != 1 || via[0].URL == nil || via[0].URL.String() != source {
		return errors.New("redirect is not allowed for this DMG")
	}
	target := req.URL
	if target == nil || target.Scheme != "https" || target.Hostname() != githubReleaseAssetsHost || target.User != nil || target.Fragment != "" || target.Opaque != "" || (target.Port() != "" && target.Port() != "443") {
		return errors.New("redirects are allowed only to GitHub release assets")
	}
	if target.Host != githubReleaseAssetsHost && target.Host != githubReleaseAssetsHost+":443" {
		return errors.New("redirects are allowed only to GitHub release assets")
	}
	return nil
}

func downloadAppDMG(path string, d Distribution) error {
	if err := appSourceURLValidator(d.DMGURL); err != nil {
		return errors.New("official DMG URL is not an allowed HTTPS source")
	}
	req, err := http.NewRequest(http.MethodGet, d.DMGURL, nil)
	if err != nil {
		return err
	}
	client := *appSourceClientFactory()
	if d.AdHocSignature && req.URL.Host == "github.com" {
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if err := checkAppSourceRedirect(next, via); err != nil {
				return err
			}
			return checkAppDMGRedirect(d.DMGURL, next, via)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		// Client errors can include a signed redirect URL. Never print it.
		return errors.New("request to official DMG source failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("official source returned HTTP %s", resp.Status)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dmg-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0600); err != nil {
		f.Close()
		return err
	}
	h, h512 := sha256.New(), sha512.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h, h512), io.LimitReader(resp.Body, d.DMGSize+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != d.DMGSize || hex.EncodeToString(h.Sum(nil)) != d.DMGSHA256 {
		return errors.New("downloaded DMG size or SHA-256 does not match")
	}
	if d.DMGSHA512 != "" && hex.EncodeToString(h512.Sum(nil)) != d.DMGSHA512 {
		return errors.New("downloaded DMG does not match the published SHA-512")
	}
	return os.Rename(tmp, path)
}

func ensureAppPinned(dir, roots string, rec Record) (Record, error) {
	root := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	link, err := os.Readlink(root)
	if err == nil && link == rec.StorePath {
		if _, statErr := appStorePathStat(rec.StorePath); statErr == nil {
			return rec, nil
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return Record{}, statErr
		}
		if rec.SourceKind == "direct-local" {
			return Record{}, errors.New("local DMG input is missing from the Nix store. Preserved existing GC root")
		}
		if removeErr := os.Remove(root); removeErr != nil {
			return Record{}, removeErr
		}
	}
	if err == nil && link != rec.StorePath {
		return Record{}, errors.New("GC root does not match Nix record")
	}
	if !errors.Is(err, os.ErrNotExist) && err != nil {
		return Record{}, fmt.Errorf("cannot inspect GC root: %w", err)
	}
	d := appDistributionFromRecord(rec)
	if _, statErr := appStorePathStat(rec.StorePath); statErr == nil {
		if err := verifyDMGIdentity(rec.StorePath, d); err != nil {
			return Record{}, fmt.Errorf("cannot verify existing pinned Nix input: %w", err)
		}
		if err := addExistingAppRoot(roots, root, rec.StorePath); err != nil {
			return Record{}, err
		}
		return rec, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return Record{}, statErr
	}
	if rec.SourceKind == "direct-local" {
		return Record{}, errors.New("local DMG input is missing from the Nix store. Explicitly import the original DMG again")
	}
	pinned, err := fetchAndPinApp(dir, roots, d)
	if err != nil {
		return Record{}, err
	}
	// Only the store path can change when pinning the same DMG again.
	rec.StorePath = pinned.StorePath
	return rec, nil
}

func appDistributionFromRecord(rec Record) Distribution {
	return Distribution{Name: rec.Name, BundleName: rec.BundleName, Version: rec.Version, DMGURL: rec.SourceURL, DMGSize: rec.DMGSize, DMGSHA256: rec.DMGSHA256, DMGSHA512: rec.DMGSHA512, SparklePublicKey: rec.SparklePublicKey, SparkleEd25519: rec.SparkleEd25519, BundleID: rec.BundleID, BundleVersion: rec.BundleVersion, BundleBuild: rec.BundleBuild, Architectures: append([]string(nil), rec.Architectures...), MinimumOS: rec.MinimumOS, SignatureTeamID: rec.TeamID, AdHocSignature: rec.AdHoc, SourceKind: rec.SourceKind}
}

func addExistingAppRoot(roots, root, storePath string) error {
	if err := userdir.EnsureChain(os.Getenv("HOME"), roots, 0700); err != nil {
		return err
	}
	if err := userdir.VerifyDirectory(roots, true); err != nil {
		return err
	}
	if _, err := os.Lstat(root); err == nil {
		return errors.New("refusing to overwrite existing GC root")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := runAppTool("nix-store", "--add-root", root, "--indirect", "--realise", storePath); err != nil {
		if target, linkErr := os.Readlink(root); linkErr == nil && target == storePath {
			_ = os.Remove(root)
		}
		return err
	}
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return errors.New("cannot recreate GC root from existing Nix store path")
	}
	target, err := os.Readlink(root)
	if err != nil || target != storePath {
		return errors.New("recreated GC root does not match recorded store path")
	}
	return nil
}

func removeOwnedAppRoot(roots string, rec Record) {
	_ = removeOwnedAppRootChecked(roots, rec)
}

func rollbackUnverifiedAppInstall(statePath, roots string, rec Record, writeState func(string, appState) error) error {
	state, err := readAppState(statePath)
	if err != nil {
		return fmt.Errorf("cannot reread Nix record: %w", err)
	}
	current, exists := state.Apps[rec.Name]
	currentJSON, currentErr := json.Marshal(current)
	expectedJSON, expectedErr := json.Marshal(rec)
	if !exists || currentErr != nil || expectedErr != nil || !bytes.Equal(currentJSON, expectedJSON) {
		return errors.New("the Nix record changed or does not match the installed app. It was left in place")
	}
	delete(state.Apps, rec.Name)
	if err := writeState(statePath, state); err != nil {
		return fmt.Errorf("cannot roll back unverified new Nix record: %w", err)
	}
	if err := removeOwnedAppRootChecked(roots, rec); err != nil {
		return fmt.Errorf("rolled back Nix record, but cannot verify dedicated GC root: %w", err)
	}
	return nil
}

func checkOwnedAppRoot(roots string, rec Record) error {
	path := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return errors.New("Nix root is not a regular symlink")
	}
	target, err := os.Readlink(path)
	if err != nil {
		return err
	}
	if target != rec.StorePath {
		return errors.New("preserved Nix root because it does not match this pinned input")
	}
	return nil
}

func removeOwnedAppRootChecked(roots string, rec Record) error {
	if kept, err := historyKeepsRoot(roots, rec); err != nil || kept {
		return err
	}
	if err := checkOwnedAppRoot(roots, rec); err != nil {
		return err
	}
	path := filepath.Join(roots, rec.Name+"-"+rec.DMGSHA256)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("cannot confirm removal of dedicated GC root")
	}
	return nil
}

func reportUnverifiedPublishedApp(rec Record) {
	status := "on-disk bundle does not match the Nix record"
	if digest, err := appBundleDigest(rec.InstalledPath); err == nil && digest == rec.BundleDigest {
		status = "on-disk bundle contents match the verified DMG"
	}
	fmt.Fprintf(os.Stderr, "Post-install verification failed. The published app was preserved in place: %s (%s). Inspect it in Finder and, if needed, run codesign --verify --deep --strict %s manually.\n", rec.InstalledPath, status, console.ShellQuote(rec.InstalledPath))
}
