package monitor

import (
	"regexp"
	"strconv"
	"strings"
)

var versionRe = regexp.MustCompile(`\d+(?:\.\d+){0,3}`)

func normalizeTag(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "v")
	s = strings.ReplaceAll(s, "_", ".")
	s = strings.ReplaceAll(s, "-", ".")
	s = strings.Trim(s, ".")
	return s
}

func parseVersion(s string) ([]int, bool) {
	m := versionRe.FindString(strings.TrimSpace(s))
	if m == "" {
		return nil, false
	}
	parts := strings.Split(m, ".")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func compareInts(a, b []int) int {
	n := len(a)
	if len(b) > n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		av, bv := 0, 0
		if i < len(a) {
			av = a[i]
		}
		if i < len(b) {
			bv = b[i]
		}
		if av < bv {
			return -1
		}
		if av > bv {
			return 1
		}
	}
	return 0
}

func versionLike(a, b string) bool {
	x, y := normalizeTag(a), normalizeTag(b)
	if x == "" || y == "" {
		return false
	}
	if x == y {
		return true
	}
	if len(x) >= 4 && len(y) >= 4 {
		return strings.Contains(x, y) || strings.Contains(y, x)
	}
	return false
}

// ReleaseMatchesInstalled reports whether the latest release tag corresponds
// to the installed app version. installedTag is the release tag that app-hub
// itself installed (empty when the app was installed some other way).
func ReleaseMatchesInstalled(tag, versionName, installedTag string) bool {
	if installedTag != "" && versionLike(installedTag, tag) {
		return true
	}
	if versionName == "" {
		return false
	}
	if versionLike(tag, versionName) {
		return true
	}
	tv, okT := parseVersion(tag)
	vv, okV := parseVersion(versionName)
	if okT && okV {
		// Date-style tags (2024.12.01) are not comparable with app version names.
		if tv[0] >= 2000 || vv[0] >= 2000 {
			return false
		}
		return compareInts(tv, vv) <= 0
	}
	return false
}
