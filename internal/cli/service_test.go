package cli

import (
	"reflect"
	"testing"
)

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
