package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeReportsWhenOnlyTheNixpkgsRevisionChanges(t *testing.T) {
	h := newMugHarness(t)
	dir := t.TempDir()
	if code, _, stderr := h.invoke(t, dir, "install", "nodejs"); code != 0 {
		t.Fatalf("install failed: %s", stderr)
	}
	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	// Both revisions provide the same Node.js version and the same store output.
	script := strings.Replace(fakeNixScript, "    root=", "    rev="+revOne+"\n    root=", 1)
	writeExecutable(t, filepath.Join(h.fakeBin, "nix"), script)
	code, stdout, stderr := h.invoke(t, dir, "upgrade", "nodejs")
	if code != 0 || h.lock(t)["nodejs"] != revTwo {
		t.Fatalf("upgrade did not record the new revision: %s", stderr)
	}
	if !strings.Contains(stdout, "nodejs の実行ファイルに変更はありません") ||
		!strings.Contains(stdout, shortRevision(revTwo)) || strings.Contains(stdout, "nodejs を更新しました") {
		t.Fatalf("upgrade misreported an unchanged executable:\n%s", stdout)
	}
}

func TestListAndUpgradeReportSelectedVersionAndRecordedDifference(t *testing.T) {
	h := newMugHarness(t)
	workDir := t.TempDir()
	installRipgrep(t, h, workDir)

	npmPrefix := filepath.Join(t.TempDir(), "npm-prefix")
	npmBin := filepath.Join(npmPrefix, "bin")
	npmPackage := filepath.Join(npmPrefix, "lib", "node_modules", "ripgrep")
	npmExecutable := filepath.Join(npmPackage, "cli.js")
	if err := os.MkdirAll(filepath.Dir(npmExecutable), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(npmExecutable, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(npmPackage, "package.json"), []byte(`{"name":"ripgrep","version":"15.2.3","bin":{"rg":"./cli.js"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(npmBin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(npmExecutable, filepath.Join(npmBin, "rg")); err != nil {
		t.Fatal(err)
	}
	h.setenv(t, "PATH", strings.Join([]string{h.publicBin, h.fakeBin}, string(os.PathListSeparator)))
	code, stdout, stderr := h.invoke(t, workDir, "list")
	if code != 0 {
		t.Fatalf("list with NixMug first failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "PATH候補 #1 (選択, 実行可能): "+filepath.Join(h.publicBin, "rg")) ||
		!strings.Contains(stdout, "導入元: NixMug / パッケージ: ripgrep / 実バージョン: 不明") ||
		strings.Contains(stdout, "食い違い:") {
		t.Fatalf("list did not recognize the recorded NixMug candidate:\n%s", stdout)
	}

	path := strings.Join([]string{npmBin, h.publicBin, h.fakeBin}, string(os.PathListSeparator))
	h.setenv(t, "PATH", path)

	code, stdout, stderr = h.invoke(t, workDir, "list")
	if code != 0 {
		t.Fatalf("list failed (%d): %s", code, stderr)
	}
	for _, want := range []string{
		"ripgrep\t管理記録 revision: " + revOne,
		"PATH候補 #1 (選択, 実行可能): " + filepath.Join(npmBin, "rg"),
		"導入元: npm / パッケージ: ripgrep / 実バージョン: 15.2.3",
		"食い違い: 管理記録 ripgrep",
		"次の確認: mug doctor rg",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("list output omitted %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = h.invoke(t, workDir, "upgrade", "ripgrep")
	if code != 0 {
		t.Fatalf("no-op upgrade failed (%d): %s", code, stderr)
	}
	for _, want := range []string{
		"ripgrep は最新です (" + shortRevision(revOne) + ")",
		"PATH候補 #1 (選択, 実行可能): " + filepath.Join(npmBin, "rg"),
		"実バージョン: 15.2.3",
		"食い違い: 管理記録 ripgrep",
		"次の確認: mug doctor rg",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("no-op upgrade output omitted %q:\n%s", want, stdout)
		}
	}
	if got := h.lock(t)["ripgrep"]; got != revOne {
		t.Fatalf("no-op upgrade changed revision to %q", got)
	}

	h.setenv(t, "NIXMUG_TEST_REV", revTwo)
	code, stdout, stderr = h.invoke(t, workDir, "upgrade", "ripgrep")
	if code != 0 {
		t.Fatalf("upgrade failed (%d): %s", code, stderr)
	}
	if got := h.lock(t)["ripgrep"]; got != revTwo {
		t.Fatalf("upgraded revision = %q, want %q", got, revTwo)
	}
	if !strings.Contains(stdout, "ripgrep を更新しました") {
		t.Fatalf("upgrade did not report a changed output:\n%s", stdout)
	}
	if !strings.Contains(stdout, "PATH候補 #1 (選択, 実行可能): "+filepath.Join(npmBin, "rg")) ||
		!strings.Contains(stdout, "実バージョン: 15.2.3") ||
		!strings.Contains(stdout, "食い違い: 管理記録 ripgrep") {
		t.Fatalf("successful upgrade did not report PATH mismatch and selected version:\n%s", stdout)
	}
}
