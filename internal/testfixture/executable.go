package testfixture

import (
	"os"
	"testing"
)

// WriteExecutable writes a private executable for a command-line test.
func WriteExecutable(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o700); err != nil {
		t.Fatal(err)
	}
}
