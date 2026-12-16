package versions

import "testing"

func TestCompareSemverDetectsDowngrades(t *testing.T) {
	for _, test := range []struct {
		left, right string
		want        int
	}{
		{"22.25.0", "22.24.0", 1},
		{"22.24.0", "22.24.0", 0},
		{"22.23.9", "22.24.0", -1},
		{"22.24.0", "22.24.0-rc.1", 1},
		{"22.24.0-rc.2", "22.24.0-rc.10", -1},
		{"22.24.0+one", "22.24.0+two", 0},
	} {
		got, err := CompareSemver(test.left, test.right)
		if err != nil || got != test.want {
			t.Errorf("compareSemver(%s, %s) = %d, %v; want %d", test.left, test.right, got, err, test.want)
		}
	}
}
