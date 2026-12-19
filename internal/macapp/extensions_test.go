package macapp

import "testing"

func TestExtensionRegistration(t *testing.T) {
	const header = "enabled\tactive\tteamID\tbundleID (version)\tname\t[state]\n"
	const enabled = "*\t*\tABCDEFGHIJ\torg.example.service (2.0/20)\tService\t[activated enabled]\n"
	const old = "\t\tABCDEFGHIJ\torg.example.service (1.0/10)\tService\t[terminated waiting to uninstall on reboot]\n"
	for _, tc := range []struct{ list, team, version, build, want string }{
		{header + old + enabled, "ABCDEFGHIJ", "2.0", "20", "enabled"},
		{header + enabled, "ABCDEFGHIJ", "2.0", "21", "different"},
		{header + enabled, "ABCDEFGHIJ", "3.0", "30", "different"},
		{header + enabled, "DIFFERENT0", "2.0", "20", "not enabled"},
		{header + old, "ABCDEFGHIJ", "2.0", "20", "not enabled"},
		{header + enabled + enabled, "ABCDEFGHIJ", "2.0", "20", "unknown"},
		{"0 extension(s)\n", "ABCDEFGHIJ", "2.0", "20", "not enabled"},
		{header + "\t\tABCDEFGHIJ\torg.example.service (2.0/20)\tService\t[activated waiting for user]", "ABCDEFGHIJ", "2.0", "20", "pending"},
		{"invalid format", "ABCDEFGHIJ", "2.0", "20", "unknown"},
	} {
		got := extensionRegistration(tc.list, tc.team, "org.example.service", tc.version, tc.build)
		if got.State != tc.want {
			t.Errorf("registration for %+v = %+v", tc, got)
		}
	}
}

func TestExtensionProcessChecksOverlappingSystemLocations(t *testing.T) {
	const name = "Example Service.systemextension"
	const path = "/Library/SystemExtensions/one/" + name
	const exe = path + "/Contents/MacOS/Example\n"
	ps := "/Applications/" + name + "/Contents/MacOS/Example\n" + exe + "/Library/SystemExtensions/two/" + name + "/Contents/MacOS/Example\n"
	if got := processBundles(ps, name); len(got) != 2 || got[0] != path {
		t.Fatalf("got %q", got)
	}
	if len(processBundles("/Library/SystemExtensions/../"+name+"/bin/example", name)) != 0 {
		t.Fatal("accepted ambiguous path")
	}
	c := ExtensionCheck{ID: "org.example.service", Bundled: "2", Build: "20", State: "enabled"}
	c.observeProcess(diskIdentity{ID: "org.other.service", Version: "1", Build: "9"})
	if c.ProcessVersion != "" {
		t.Fatal("unrelated process was attributed to this extension")
	}
	c.observeProcess(diskIdentity{ID: c.ID, Version: "1", Build: "10"})
	c.observeProcess(diskIdentity{ID: c.ID, Version: "2", Build: "20"})
	if c.ProcessVersion != "1" || c.State != "different" {
		t.Fatal("concurrent older process was hidden")
	}
	c.State = "unknown"
	c.observeProcess(diskIdentity{ID: c.ID, Version: "1", Build: "11"})
	if c.State != "unknown" || c.ProcessBuild != "11" {
		t.Fatal("process evidence must not imply a known registration")
	}
}
