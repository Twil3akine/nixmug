//go:build darwin && cgo

package backup

import (
	"os"
	"path/filepath"
	"testing"
)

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
}
