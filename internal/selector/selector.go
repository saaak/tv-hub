// Package selector decides which release asset (APK) fits an Android device.
// The rule engine uses ABI keywords in asset filenames; AI selection can be
// layered on top by the monitor package.
package selector

import (
	"errors"
	"regexp"
	"sort"
	"strings"
)

type Asset struct {
	Name string
	URL  string
}

type Profile struct {
	Model   string
	Android string
	SDK     string
	ABIs    []string
}

type RankedAsset struct {
	Asset  Asset
	Rank   int
	ABI    string
	Reason string
}

type Result struct {
	Asset      Asset
	Reason     string
	Ambiguous  bool
	Candidates []RankedAsset
}

var (
	arm64Re     = regexp.MustCompile(`(?i)(arm64|aarch64|armv8|arm-v8|v8a)`)
	armv7Re     = regexp.MustCompile(`(?i)(armeabi-v7a|armeabi|armv7|arm-v7|v7a|arm32)`)
	x8664Re     = regexp.MustCompile(`(?i)(x86_64|x86-64|amd64|x64)`)
	x86Re       = regexp.MustCompile(`(?i)(^|[^a-z0-9])(x86|i386|i686)([^a-z0-9]|$)`)
	universalRe = regexp.MustCompile(`(?i)(^|[^a-z0-9])(universal|noarch|all|fat)([^a-z0-9]|$)`)
)

// AbiCategory maps a device ABI string to the four asset categories.
func AbiCategory(abi string) string {
	a := strings.ToLower(strings.TrimSpace(abi))
	switch {
	case a == "":
		return ""
	case strings.Contains(a, "arm64") || strings.Contains(a, "aarch64") || strings.Contains(a, "armv8"):
		return "arm64"
	case strings.Contains(a, "armeabi-v7a") || strings.Contains(a, "armeabi") ||
		strings.Contains(a, "armv7") || a == "armv7a":
		return "armv7"
	case a == "x86_64" || a == "x86-64":
		return "x86_64"
	case strings.Contains(a, "x86"):
		return "x86"
	default:
		return ""
	}
}

func deviceCategories(abis []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, abi := range abis {
		cat := AbiCategory(abi)
		if cat == "" || seen[cat] {
			continue
		}
		seen[cat] = true
		out = append(out, cat)
	}
	return out
}

// AssetABI extracts the ABI category named by an asset filename. explicit is
// false when the filename carries no ABI hint (common for universal APKs).
func AssetABI(name string) (category string, explicit bool) {
	base := strings.ToLower(name)
	var cats []string
	x8664 := x8664Re.MatchString(base)
	if x8664 {
		cats = append(cats, "x86_64")
	}
	if arm64Re.MatchString(base) {
		cats = append(cats, "arm64")
	}
	if armv7Re.MatchString(base) {
		cats = append(cats, "armv7")
	}
	if !x8664 && x86Re.MatchString(base) {
		cats = append(cats, "x86")
	}
	if len(cats) == 0 {
		if universalRe.MatchString(base) {
			return "universal", true
		}
		return "", false
	}
	if len(cats) > 1 {
		// A filename mentioning several ABIs is effectively a multi-ABI APK.
		return "universal", true
	}
	return cats[0], true
}

// IsAPK reports whether the asset filename is a directly installable APK.
func IsAPK(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(n, ".apk")
}

// Rank returns installable APKs ordered by fit for the device's ABI list.
func Rank(assets []Asset, deviceABIs []string) []RankedAsset {
	cats := deviceCategories(deviceABIs)
	idx := map[string]int{}
	for i, c := range cats {
		idx[c] = i
	}
	var ranked []RankedAsset
	for _, a := range assets {
		if !IsAPK(a.Name) {
			continue
		}
		cat, explicit := AssetABI(a.Name)
		switch {
		case explicit && cat != "universal":
			rank, ok := idx[cat]
			if !ok {
				continue // ABI not supported by this device
			}
			ranked = append(ranked, RankedAsset{
				Asset: a, Rank: rank, ABI: cat,
				Reason: "文件名匹配设备 ABI " + cat,
			})
		case explicit && cat == "universal":
			ranked = append(ranked, RankedAsset{
				Asset: a, Rank: 100, ABI: cat,
				Reason: "通用 APK（文件名标注 universal）",
			})
		default:
			ranked = append(ranked, RankedAsset{
				Asset: a, Rank: 110, ABI: "",
				Reason: "APK 未标注 ABI，按通用包处理",
			})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Rank != ranked[j].Rank {
			return ranked[i].Rank < ranked[j].Rank
		}
		return ranked[i].Asset.Name < ranked[j].Asset.Name
	})
	return ranked
}

// Pick chooses the best APK for the device ABI list. When several assets tie
// for first place, Ambiguous is true and the first (alphabetically) is used.
func Pick(assets []Asset, deviceABIs []string) (Result, error) {
	ranked := Rank(assets, deviceABIs)
	if len(ranked) == 0 {
		return Result{Candidates: ranked}, errors.New("发布资产里没有适用于该设备 ABI 的 APK")
	}
	bestRank := ranked[0].Rank
	candidates := ranked
	for i, c := range ranked {
		if c.Rank != bestRank {
			candidates = ranked[:i]
			break
		}
	}
	res := Result{
		Asset:      ranked[0].Asset,
		Reason:     ranked[0].Reason,
		Candidates: candidates,
	}
	if len(candidates) > 1 {
		res.Ambiguous = true
		res.Reason = ranked[0].Reason + "；多个同优先级候选，默认取 " + ranked[0].Asset.Name
	}
	return res, nil
}

// FilterByKeyword keeps assets whose filename contains keyword (case-insensitive).
// An empty keyword keeps everything.
func FilterByKeyword(assets []Asset, keyword string) []Asset {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	if keyword == "" {
		return assets
	}
	var out []Asset
	for _, a := range assets {
		if strings.Contains(strings.ToLower(a.Name), keyword) {
			out = append(out, a)
		}
	}
	return out
}

// FilterNames is a small helper for logging/tests.
func FilterNames(assets []Asset) []string {
	out := make([]string, 0, len(assets))
	for _, a := range assets {
		out = append(out, a.Name)
	}
	return out
}
