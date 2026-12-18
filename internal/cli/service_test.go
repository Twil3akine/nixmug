package cli

import (
	"reflect"
	"strings"
	"testing"
)

func TestServiceRetryExitFormats(t *testing.T) {
	for _, tc := range []struct{ exit, signal, want string }{
		{"1", "", "Exit 1."}, {"78: EX_CONFIG", "", "Exit 78."},
		{"(never exited)", "Abort trap: 6", "Abort trap: 6"},
		{"(never exited)", "SIGKILL", "SIGKILL"},
		{"0", "", ""}, {"(never exited)", "(none)", ""}, {"invalid", "bad\x1b[0m", ""},
	} {
		job := userService{state: "spawn scheduled"}
		job.readExit("\tlast exit code = " + tc.exit)
		job.readExit("\tlast terminating signal = " + tc.signal)
		if got := job.retryHint(""); (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%+v: %q", tc, got)
		}
		job.state = "running"
		if job.retryHint("") != "" {
			t.Fatal("reported a previous failure for a running job")
		}
	}
}

func TestServiceActionsStayInUserSession(t *testing.T) {
	s := userService{label: "test.example", path: "/example.plist", loaded: true, state: "running", onLoad: true}
	if len(serviceSteps(s, "start")) != 0 {
		t.Fatal("restarted a running job")
	}
	domain := serviceDomain()
	steps := serviceSteps(s, "restart")
	want := [][]string{{"bootout", domain + "/test.example"}, {"bootstrap", domain, s.path}}
	if !reflect.DeepEqual(steps, want) {
		t.Fatal(steps)
	}
	s.loaded = false
	if len(serviceSteps(s, "stop")) != 0 {
		t.Fatal("stopped an unloaded job")
	}
	for _, name := range []string{"../other", "com.apple.finder", "system/other", "--all"} {
		if validServiceLabel(name) {
			t.Fatal(name)
		}
	}
}
