package monitor

import "testing"

func TestReleaseMatchesInstalled(t *testing.T) {
	cases := []struct {
		tag, installed, installedTag string
		want                         bool
	}{
		{"v1.2.3", "1.2.3", "", true},
		{"v2.4.7", "2.4.7", "", true},
		{"v2.4.8", "2.4.7", "", false},
		{"v2.4.6", "2.4.7", "", true},
		{"v1.10.31", "1.9.0", "", false},
		{"v1.2.3", "2.0.0", "", true},
		{"release-1.2.3", "1.2.3", "", true},
		{"v1.2.3", "", "1.2.3", true},
		{"v1.2.4", "", "1.2.3", false},
		{"v1.3.0", "1.3.0", "v1.2.2", true},
		{"v1.2.2", "1.0.1", "v1.2.2", true},
		{"2024.12.01", "2.1.0", "", false},
		{"2024.12.01", "", "", false},
		{"v1.2", "", "", false},
	}
	for _, c := range cases {
		if got := ReleaseMatchesInstalled(c.tag, c.installed, c.installedTag); got != c.want {
			t.Errorf("ReleaseMatchesInstalled(%q,%q,%q) = %v, want %v", c.tag, c.installed, c.installedTag, got, c.want)
		}
	}
}
