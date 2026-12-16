package cli

import (
	"strings"
	"testing"
)

func TestHomeManagerPreservesOtherEntries(t *testing.T) {
	input := []byte(`{
  home.packages = (with pkgs; [
    # keep this comment
    one
    two # selected
    (callPackage ./packages/custom.nix { })
  ]) ++ [ pkgs.other pkgs.extra ];
  programs.example = "two";
}`)
	terms, err := homeTerms(input)
	if err != nil {
		t.Fatal(err)
	}
	out, err := trimHomeTerms(input, terms, map[string]string{"two": "out", "custom": "out2", "extra": "out3"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, keep := range []string{"# keep this comment", "one", "# selected", "pkgs.other", `programs.example = "two";`} {
		if !strings.Contains(s, keep) {
			t.Fatal(s)
		}
	}
	if strings.Contains(s, "callPackage") || strings.Contains(s, "pkgs.extra") || strings.Contains(s, "two #") {
		t.Fatal(s)
	}
	if _, err := trimHomeTerms(input, terms, map[string]string{"missing": "out"}); err == nil {
		t.Fatal("missing entry accepted")
	}
}

func TestHomeDeltaRequiresExactOutputs(t *testing.T) {
	want := map[string]string{"tool": "out"}
	if err := checkHomeDelta([]string{"a", "out", "b"}, []string{"a", "b"}, want); err != nil {
		t.Fatal(err)
	}
	for _, before := range [][]string{{"a", "b"}, {"a", "out", "different"}, {"a", "out", "out", "b"}} {
		if err := checkHomeDelta(before, []string{"a", "b"}, want); err == nil {
			t.Fatal(before)
		}
	}
}
