package cli

import (
	"strings"
	"testing"
)

func TestCustomSourceDeclarations(t *testing.T) {
	const output = "/nix/store/12345678901234567890123456789012-demo-1.0"
	for _, source := range []string{"path:/tmp/flake#app", "github:example/repo/main#demo", output} {
		r := packageRecord{Source: source, Output: output, Revision: storeID(output)}
		cfg, err := parseConfig([]byte("[packages]\n" + fromRecord("demo", r).line(defaultChannel) + "\n"))
		if err != nil || cfg.checkRecord("demo", r) != nil || cfg.packages["demo"].source != source {
			t.Fatal(source, err)
		}
		if !validSourceRevision(source, output, r.Revision, "") || validSourceRevision(source, output, strings.Repeat("a", 40), "") || validSourceRevision("", output, r.Revision, "") {
			t.Fatal("mixed store and git identifiers")
		}
	}
	for _, s := range []string{"path:relative#test", "path:/tmp/../test#tool", "github:user/repo#demo?arg", "github:owner/repo", "--option", "https://example.com/#demo"} {
		if validFlake(s) {
			t.Fatal(s)
		}
	}
}
func TestCustomUpgradeRejectsUncomparableOrOlderReleases(t *testing.T) {
	old := packageRecord{ResolvedVersion: "2.1", Output: "old"}
	for _, v := range []string{"", "2.0", "unknown"} {
		if customUpgrade(old, packageRecord{ResolvedVersion: v, Output: "new"}) == nil {
			t.Fatal(v)
		}
	}
}
