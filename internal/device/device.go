// Package device reads device information and the installed app list over ADB.
package device

import (
	"context"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"time"

	"apphub/internal/adb"
	"apphub/internal/store"
)

type Info struct {
	Model          string   `json:"model"`
	Manufacturer   string   `json:"manufacturer"`
	Brand          string   `json:"brand"`
	Device         string   `json:"device"`
	AndroidVersion string   `json:"android_version"`
	SDKVersion     string   `json:"sdk_version"`
	Serial         string   `json:"serial"`
	PrimaryABI     string   `json:"primary_abi"`
	ABIList        []string `json:"abi_list"`
}

type InstalledApp struct {
	Package     string
	VersionName string
	VersionCode string
	IsSystem    bool
}

// Snapshots converts the device app list into the store's snapshot format.
func Snapshots(apps []InstalledApp) []store.AppSnapshot {
	out := make([]store.AppSnapshot, 0, len(apps))
	for _, a := range apps {
		out = append(out, store.AppSnapshot{
			Package: a.Package, VersionName: a.VersionName, VersionCode: a.VersionCode, IsSystem: a.IsSystem,
		})
	}
	return out
}

// FetchInfo reads the props needed for model/version/ABI detection.
func FetchInfo(ctx context.Context, client *adb.Client, serial string) (Info, error) {
	props := []string{
		"ro.product.model", "ro.product.manufacturer", "ro.product.brand", "ro.product.device",
		"ro.build.version.release", "ro.build.version.sdk", "ro.serialno",
		"ro.product.cpu.abi", "ro.product.cpu.abilist", "ro.product.cpu.abilist64", "ro.product.cpu.abilist32",
	}
	var b strings.Builder
	for _, p := range props {
		b.WriteString("echo '")
		b.WriteString(p)
		b.WriteString("='$(getprop ")
		b.WriteString(p)
		b.WriteString(");")
	}
	out, err := client.Shell(ctx, serial, b.String(), 30*time.Second)
	if err != nil {
		return Info{}, err
	}
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		idx := strings.Index(line, "=")
		if idx <= 0 {
			continue
		}
		m[strings.TrimSpace(line[:idx])] = strings.TrimSpace(line[idx+1:])
	}
	info := Info{
		Model:          m["ro.product.model"],
		Manufacturer:   m["ro.product.manufacturer"],
		Brand:          m["ro.product.brand"],
		Device:         m["ro.product.device"],
		AndroidVersion: m["ro.build.version.release"],
		SDKVersion:     m["ro.build.version.sdk"],
		Serial:         m["ro.serialno"],
		PrimaryABI:     m["ro.product.cpu.abi"],
	}
	if info.Model == "" && info.Manufacturer == "" && info.SDKVersion == "" {
		return Info{}, contextError(ctx, "读取设备信息为空，请确认 ADB 已授权")
	}
	seen := map[string]bool{}
	add := func(v string) {
		for _, part := range strings.Split(v, ",") {
			part = strings.TrimSpace(part)
			if part == "" || seen[part] {
				continue
			}
			seen[part] = true
			info.ABIList = append(info.ABIList, part)
		}
	}
	// The device's abilist is ordered: primary ABI first, then compatible ABIs.
	add(m["ro.product.cpu.abilist"])
	add(m["ro.product.cpu.abi"])
	add(m["ro.product.cpu.abilist64"])
	add(m["ro.product.cpu.abilist32"])
	if info.PrimaryABI == "" && len(info.ABIList) > 0 {
		info.PrimaryABI = info.ABIList[0]
	}
	if info.PrimaryABI != "" && !seen[info.PrimaryABI] {
		info.ABIList = append([]string{info.PrimaryABI}, info.ABIList...)
	}
	return info, nil
}

func contextError(ctx context.Context, fallback string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return errString(fallback)
}

type errString string

func (e errString) Error() string { return string(e) }

// FetchApps dumps package metadata in one shell call and parses it locally.
func FetchApps(ctx context.Context, client *adb.Client, serial string) ([]InstalledApp, error) {
	out, err := client.Shell(ctx, serial, "dumpsys package packages", 120*time.Second)
	if err != nil {
		return nil, err
	}
	apps := ParsePackagesDump(out)
	if len(apps) == 0 {
		// Fallback for old Android versions without dumpsys package packages output.
		list, err := client.Shell(ctx, serial, "pm list packages", 30*time.Second)
		if err != nil {
			return nil, err
		}
		apps = parsePackageList(list)
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Package < apps[j].Package })
	return apps, nil
}

// FetchApp reads one package's current version after an install.
func FetchApp(ctx context.Context, client *adb.Client, serial, pkg string) (InstalledApp, bool, error) {
	out, err := client.Shell(ctx, serial, "dumpsys package "+pkg, 30*time.Second)
	if err != nil {
		return InstalledApp{}, false, err
	}
	for _, a := range ParsePackagesDump(out) {
		if a.Package == pkg {
			return a, true, nil
		}
	}
	return InstalledApp{}, false, nil
}

// ConnectAndRead connects to the device, then reads its info and app list.
func ConnectAndRead(ctx context.Context, client *adb.Client, address string) (Info, []InstalledApp, error) {
	if err := client.Connect(ctx, address); err != nil {
		return Info{}, nil, err
	}
	info, err := FetchInfo(ctx, client, address)
	if err != nil {
		return Info{}, nil, err
	}
	apps, err := FetchApps(ctx, client, address)
	if err != nil {
		return info, nil, err
	}
	return info, apps, nil
}

// ABIsFromInfoJSON parses the cached info JSON; it returns nil when unknown.
func ABIsFromInfoJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var info Info
	if err := json.Unmarshal([]byte(raw), &info); err != nil {
		return nil
	}
	if len(info.ABIList) > 0 {
		return info.ABIList
	}
	if info.PrimaryABI != "" {
		return []string{info.PrimaryABI}
	}
	return nil
}

// ParsePackagesDump extracts packages from `dumpsys package packages` output.
func ParsePackagesDump(out string) []InstalledApp {
	pkgRe := regexp.MustCompile(`^Package \[([^\]]+)\]`)
	var apps []InstalledApp
	var cur *InstalledApp
	flush := func() {
		if cur != nil && cur.Package != "" {
			apps = append(apps, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		trimmed := strings.TrimSpace(line)
		if m := pkgRe.FindStringSubmatch(trimmed); m != nil {
			flush()
			cur = &InstalledApp{Package: strings.TrimSpace(m[1])}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "versionCode="):
			rest := strings.TrimPrefix(trimmed, "versionCode=")
			if fields := strings.Fields(rest); len(fields) > 0 {
				cur.VersionCode = fields[0]
			}
		case strings.HasPrefix(trimmed, "versionName="):
			cur.VersionName = strings.TrimSpace(strings.TrimPrefix(trimmed, "versionName="))
		case strings.HasPrefix(trimmed, "flags=["):
			if hasFlag(strings.TrimPrefix(trimmed, "flags=["), "SYSTEM") {
				cur.IsSystem = true
			}
		case strings.HasPrefix(trimmed, "pkgFlags=["):
			if hasFlag(strings.TrimPrefix(trimmed, "pkgFlags=["), "SYSTEM") {
				cur.IsSystem = true
			}
		case strings.HasPrefix(trimmed, "codePath="):
			path := strings.TrimPrefix(trimmed, "codePath=")
			if strings.HasPrefix(path, "/system") || strings.HasPrefix(path, "/product") ||
				strings.HasPrefix(path, "/vendor") || strings.HasPrefix(path, "/oem") ||
				strings.HasPrefix(path, "/apex") {
				cur.IsSystem = true
			}
		}
	}
	flush()
	return apps
}

func hasFlag(list, want string) bool {
	list = strings.TrimSuffix(list, "]")
	for _, f := range strings.Fields(list) {
		if f == want {
			return true
		}
	}
	return false
}

func parsePackageList(out string) []InstalledApp {
	var apps []InstalledApp
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "package:") {
			continue
		}
		pkg := strings.TrimSpace(strings.TrimPrefix(line, "package:"))
		if pkg != "" {
			apps = append(apps, InstalledApp{Package: pkg})
		}
	}
	return apps
}
