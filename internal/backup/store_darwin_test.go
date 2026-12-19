//go:build darwin && cgo

package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNixBundleRequiresExactOutputAndMatchingTree(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Example.app")
	if err := os.Mkdir(app, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(app, "example")
	if err := os.WriteFile(file, []byte("original"), 0755); err != nil {
		t.Fatal(err)
	}
	const rel = "Home/Applications/Example.app"
	output := "/nix/store/" + strings.Repeat("a", 32) + "-example"
	for _, invalid := range []string{"/Applications", output + "/Applications", output + "/../other"} {
		if _, err := InspectNixBundle(app, rel, invalid); err == nil {
			t.Fatalf("accepted invalid store output %s", invalid)
		}
	}
	in, err := InspectNixBundle(app, rel, output)
	if err != nil || in.Match(app) != nil {
		t.Fatalf("failed to match original tree: %v", err)
	}
	if err := os.WriteFile(file, []byte("changed"), 0755); err != nil {
		t.Fatal(err)
	}
	if in.Match(app) == nil {
		t.Fatal("matched changed contents")
	}
	if err := os.Symlink("../outside", filepath.Join(app, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectNixBundle(app, rel, output); err == nil {
		t.Fatal("accepted external symlink")
	}
}

func TestGenerationRestoreRetentionAndDedup(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Store{home, filepath.Join(home, "backups")}
	src := filepath.Join(home, "data")
	save := func(value string) string {
		t.Helper()
		if err := os.WriteFile(src, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		in, err := Inspect(src, "one/config", "file")
		if err != nil {
			t.Fatal(err)
		}
		second := in
		second.Path = "two/other"
		id, err := s.Save("example", []Input{in, second})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := save("one")
	if save("one") != first {
		t.Fatal("duplicate generation")
	}
	g, err := s.Load("example", first)
	if err != nil {
		t.Fatal(err)
	}
	if s.object(g.Items[0]) != s.object(g.Items[1]) {
		t.Fatal("duplicate contents")
	}
	dir := filepath.Join(home, "export")
	if err := s.Restore(g, dir); err != nil {
		t.Fatal(err)
	}
	if err := s.Restore(g, dir); err == nil {
		t.Fatal("replaced restore directory")
	}
	if out, err := os.ReadFile(filepath.Join(dir, "two/other")); err != nil || string(out) != "one" {
		t.Fatal("restore failed")
	}
	middle := save("two")
	last := save("three")
	for _, apply := range []bool{false, true} {
		rows, err := s.Prune(1, map[string]string{"example": first}, apply)
		if err != nil || len(rows) != 1 || rows[0].ID != middle {
			t.Fatalf("prune: %v %v", rows, err)
		}
	}
	for _, id := range []string{first, last} {
		g, err := s.Load("example", id)
		if err != nil || s.Verify(g) != nil {
			t.Fatal("deleted retained generation")
		}
	}
	if _, err := s.Load("example", middle); err == nil {
		t.Fatal("kept obsolete generation")
	}
	if err := os.WriteFile(s.object(g.Items[0]), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if s.Verify(g) == nil {
		t.Fatal("trusted corrupt bytes")
	}
	save("four")
	for _, apply := range []bool{false, true} {
		if _, err := s.Prune(1, nil, apply); err == nil {
			t.Fatal("pruned a corrupt generation")
		}
		if versions, err := s.History(); err != nil || len(versions) != 3 {
			t.Fatalf("failed prune changed history: %v %v", versions, err)
		}
		if intact, err := s.Load("example", last); err != nil || s.Verify(intact) != nil {
			t.Fatal("failed prune removed healthy content")
		}
	}
}
