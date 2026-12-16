package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const maxDirectDMGBytes = int64(2 << 30)

var appDirectInspector = inspectCaskDMG
var appDirectHTTPClientFactory = newAppSourceHTTPClient
var appDirectConfirmer = confirmDirectAppInstall
var appDirectPinner = pinVerifiedAppDMG
var appDirectStateWriter = writeAppState
var appDirectMaterializer = materializeApp
var appDirectInstalledVerifier = verifiedInstalledCDHash

func isDirectAppSource(value string) bool {
	return strings.HasPrefix(value, "https://") || strings.HasSuffix(strings.ToLower(value), ".dmg")
}

func directAppManagedName(bundleID string) string {
	name := "direct-" + strings.ReplaceAll(strings.ToLower(bundleID), ".", "-")
	if !validAppName(name) {
		return "direct-app"
	}
	return name
}

func localDMGQuarantineOrigin(path string) (string, error) {
	if path == "" {
		return "", errors.New("ローカルDMG pathが空です")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", errors.New("ローカルDMG pathを解決できません")
	}
	info, err := os.Lstat(abs)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("通常ファイルのDMGだけを指定できます")
	}
	return (&url.URL{Scheme: "file", Path: abs}).String(), nil
}

func validateLocalDMGOrigin(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Scheme != "file" || u.Host != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !filepath.IsAbs(u.Path) || filepath.Clean(u.Path) != u.Path {
		return errors.New("ローカルDMG originが不正です")
	}
	return nil
}

// prepareDirectAppSource snapshots the requested bytes and verifies their DMG
// and signed app identity. It does not alter app records, GC roots, or install
// destinations, so callers such as a future review flow can reuse it safely.
func prepareDirectAppSource(source string) (appRecord, string, func(), error) {
	var rec appRecord
	tempDir, err := os.MkdirTemp("", "nixmug-direct-dmg-")
	if err != nil {
		return rec, "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(tempDir) }
	if err := os.Chmod(tempDir, 0700); err != nil {
		cleanup()
		return rec, "", nil, err
	}
	stage := filepath.Join(tempDir, "source.dmg")
	var origin, kind string
	if strings.HasPrefix(source, "https://") {
		if err := appSourceURLValidator(source); err != nil {
			cleanup()
			return rec, "", nil, errors.New("直接HTTPS URLが許可されていません")
		}
		origin, kind = source, "direct-https"
		if err := fetchDirectDMG(stage, source); err != nil {
			cleanup()
			return rec, "", nil, err
		}
	} else {
		origin, err = localDMGQuarantineOrigin(source)
		if err != nil {
			cleanup()
			return rec, "", nil, err
		}
		kind = "direct-local"
		if err := snapshotLocalDMG(stage, source); err != nil {
			cleanup()
			return rec, "", nil, err
		}
	}
	info, err := os.Lstat(stage)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() <= 0 || info.Size() > maxDirectDMGBytes {
		cleanup()
		return rec, "", nil, errors.New("DMGの通常ファイルまたはサイズを確認できません")
	}
	h := sha256.New()
	f, err := os.Open(stage)
	if err != nil {
		cleanup()
		return rec, "", nil, err
	}
	_, hashErr := io.Copy(h, f)
	closeErr := f.Close()
	if hashErr != nil || closeErr != nil {
		cleanup()
		return rec, "", nil, errors.New("DMGのSHA-256を計算できません")
	}
	sha := hex.EncodeToString(h.Sum(nil))
	candidate := caskCandidate{URL: origin}
	inspected, err := appDirectInspector(stage, candidate, sha, info.Size())
	if err != nil {
		cleanup()
		return rec, "", nil, err
	}
	if !validAppName(inspected.Name) || !reverseDNS.MatchString(inspected.BundleID) || inspected.TeamID == "" || inspected.SignatureSubject == "" || inspected.AdHoc || inspected.BundleCDHash == "" || inspected.BundleDigest == "" {
		cleanup()
		return rec, "", nil, errors.New("Developer ID署名済みのApple Siliconアプリとして検証できません")
	}
	inspected.SourceURL, inspected.SourceKind = origin, kind
	return inspected, stage, cleanup, nil
}

func snapshotLocalDMG(destination, source string) error {
	abs, err := filepath.Abs(source)
	if err != nil {
		return errors.New("ローカルDMG pathを解決できません")
	}
	before, err := os.Lstat(abs)
	if err != nil || !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 || before.Size() <= 0 || before.Size() > maxDirectDMGBytes {
		return errors.New("通常ファイルのDMGだけを指定できます")
	}
	fd, err := syscall.Open(abs, syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return errors.New("ローカルDMGを安全に開けません")
	}
	sourceFile := os.NewFile(uintptr(fd), abs)
	defer sourceFile.Close()
	opened, err := sourceFile.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return errors.New("ローカルDMGが確認中に差し替わりました")
	}
	target, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(target, io.LimitReader(sourceFile, maxDirectDMGBytes+1))
	closeErr := target.Close()
	afterOpen, statErr := sourceFile.Stat()
	afterPath, pathErr := os.Lstat(abs)
	if copyErr != nil || closeErr != nil || statErr != nil || pathErr != nil || n != opened.Size() || n > maxDirectDMGBytes || afterOpen.Size() != opened.Size() || !afterOpen.ModTime().Equal(opened.ModTime()) || !os.SameFile(opened, afterOpen) || !os.SameFile(opened, afterPath) || afterPath.Size() != opened.Size() || !afterPath.ModTime().Equal(opened.ModTime()) {
		return errors.New("DMGがsnapshot中に変更されました")
	}
	return nil
}

func fetchDirectDMG(destination, source string) error {
	req, err := http.NewRequest(http.MethodGet, source, nil)
	if err != nil {
		return errors.New("HTTPS DMG要求を作成できません")
	}
	resp, err := appDirectHTTPClientFactory().Do(req)
	if err != nil {
		return errors.New("HTTPS DMGを取得できません")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTPS DMG配布元がHTTP %sを返しました", resp.Status)
	}
	f, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxDirectDMGBytes+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil || n <= 0 || n > maxDirectDMGBytes {
		return errors.New("HTTPS DMGの受信サイズが許容範囲外です")
	}
	return nil
}

func confirmDirectAppInstall(rec appRecord) bool {
	originType := "HTTPS直接指定（公式カタログ照合なし）"
	if rec.SourceKind == "direct-local" {
		originType = "ローカルDMG（公式カタログ照合なし）"
	}
	fmt.Printf("管理名: %s\n.app名: %s\nbundle ID: %s\n版/build: %s / %s\n署名主体: %s (Team %s)\n取得元: %s — %s\nDMG SHA-256: %s (%d bytes)\nNix保存: SHA-256固定DMGとGC rootを作成\n配置先: %s\n", rec.Name, rec.BundleName, rec.BundleID, rec.BundleVersion, rec.BundleBuild, rec.SignatureSubject, rec.TeamID, originType, rec.SourceURL, rec.DMGSHA256, rec.DMGSize, rec.InstalledPath)
	fmt.Print("検証済みアプリをNixに固定して新規配置する場合は yes と入力してください: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && strings.TrimSpace(line) == "yes"
}

func installDirectApp(source string) int {
	if appOS != "darwin" || appArch != "arm64" {
		fmt.Fprintln(os.Stderr, "app管理はApple Silicon macOSでのみ利用できます")
		return 1
	}
	dir, roots, dest, err := appStatePaths()
	if err != nil {
		printError("アプリ領域を確認できません", err)
		return 1
	}
	unlock, err := lockApps(dir)
	if err != nil {
		printError("アプリ操作を開始できません", err)
		return 1
	}
	defer unlock()
	if err := refusePendingAppRestore(dir); err != nil {
		printError("未完了のアプリ復元があるため操作を止めました", err)
		return 1
	}
	statePath := filepath.Join(dir, "apps.json")
	state, err := readAppState(statePath)
	if err != nil {
		printError("アプリ管理記録を確認できません", err)
		return 1
	}
	rec, stage, cleanup, err := prepareDirectAppSource(source)
	if err != nil {
		printError("直接指定DMGを検証できません", err)
		return 1
	}
	defer cleanup()
	rec.InstalledPath = filepath.Join(dest, rec.BundleName)
	for existingName, existing := range state.Apps {
		if existingName == rec.Name || existing.BundleID == rec.BundleID || existing.BundleName == rec.BundleName || filepath.Clean(existing.InstalledPath) == filepath.Clean(rec.InstalledPath) {
			fmt.Fprintf(os.Stderr, "%s: 管理中の%sと名前・bundle IDまたは配置先が重複します。既存記録を維持しました\n", rec.Name, existingName)
			return 1
		}
	}
	if _, err := os.Lstat(filepath.Join(dest, rec.BundleName)); err == nil {
		fmt.Fprintln(os.Stderr, "配置先に既存項目があるため上書きしません")
		return 1
	} else if !errors.Is(err, os.ErrNotExist) {
		printError("配置先を確認できません", err)
		return 1
	}
	running, err := appRunningCode(rec.BundleID)
	if err != nil || running.Found {
		if err != nil {
			printError("同じbundle IDの起動状態を確認できないため中止しました", err)
		} else {
			fmt.Fprintf(os.Stderr, "同じbundle IDのアプリが起動中です (PID %d)。終了後に再試行してください\n", running.PID)
		}
		return 1
	}
	rec.InstalledPath = filepath.Join(dest, rec.BundleName)
	if !appDirectConfirmer(rec) {
		fmt.Fprintln(os.Stderr, "確認されなかったため、管理記録・Nix root・配置先は変更していません")
		return 1
	}
	cachePath := filepath.Join(dir, "downloads", rec.DMGSHA256+".dmg")
	_, cacheStatErr := os.Lstat(cachePath)
	cacheExisted := cacheStatErr == nil
	if err := cacheVerifiedCandidate(dir, stage, rec.DMGSHA256); err != nil {
		printError("検証済みDMG cacheを作成できません", err)
		return 1
	}
	cleanupCache := func() {
		if cacheExisted {
			return
		}
		if info, err := os.Lstat(cachePath); err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			if hash, _, err := hashFileSHA256SHA512(cachePath); err == nil && hash == rec.DMGSHA256 {
				_ = os.Remove(cachePath)
			}
		}
	}
	d := appDistribution{Name: rec.Name, BundleName: rec.BundleName, Version: rec.Version, DMGURL: rec.SourceURL, DMGSize: rec.DMGSize, DMGSHA256: rec.DMGSHA256, BundleID: rec.BundleID, BundleVersion: rec.BundleVersion, BundleBuild: rec.BundleBuild, Architectures: rec.Architectures, MinimumOS: rec.MinimumOS, SignatureTeamID: rec.TeamID, SourceKind: rec.SourceKind}
	pinned, err := appDirectPinner(dir, roots, d, cachePath)
	if err != nil {
		cleanupCache()
		printError("直接指定DMGをNix固定できません", err)
		return 1
	}
	pinned.InstalledPath = rec.InstalledPath
	pinned.SourceKind = rec.SourceKind
	pinned.SignatureSubject = rec.SignatureSubject
	pinned.BundleCDHash, pinned.BundleDigest = rec.BundleCDHash, rec.BundleDigest
	state.Apps[pinned.Name] = pinned
	if err := appDirectStateWriter(statePath, state); err != nil {
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		printError("管理記録を保存できません", err)
		return 1
	}
	if err := appDirectMaterializer(pinned, roots, dest); err != nil {
		delete(state.Apps, pinned.Name)
		if rollbackErr := appDirectStateWriter(statePath, state); rollbackErr != nil {
			fmt.Fprintf(os.Stderr, "%s: 配置失敗後の記録巻き戻しも失敗しました。Nix rootと記録を確認してください: %v\n", pinned.Name, rollbackErr)
			return 1
		}
		removeOwnedAppRoot(roots, pinned)
		cleanupCache()
		printError("アプリを配置できませんでした。記録・Nix rootを巻き戻しました", err)
		return 1
	}
	if _, err := appDirectInstalledVerifier(pinned); err != nil {
		rollbackErr := rollbackUnverifiedAppInstall(statePath, roots, pinned, appDirectStateWriter)
		if rollbackErr == nil {
			printError("配置後のbundle再検証に失敗しました。未確認の管理記録と専用Nix rootを巻き戻しました", err)
		} else {
			printError("配置後のbundle再検証に失敗し、管理記録またはNix rootの巻き戻しを確認できません", rollbackErr)
		}
		reportUnverifiedPublishedApp(pinned)
		fmt.Fprintf(os.Stderr, "検証用DMG cacheは変更せず保全しました: %s\n", cachePath)
		return 1
	}
	fmt.Printf("%s %s (build %s) を検証し、%s に配置しました\n", pinned.Name, pinned.BundleVersion, pinned.BundleBuild, pinned.InstalledPath)
	return 0
}
