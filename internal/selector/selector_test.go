package selector

import "testing"

func assets(names ...string) []Asset {
	out := make([]Asset, 0, len(names))
	for _, n := range names {
		out = append(out, Asset{Name: n, URL: "https://example.test/" + n})
	}
	return out
}

func TestAssetABI(t *testing.T) {
	cases := map[string]string{
		"v2rayNG_1.10.31_arm64-v8a.apk": "arm64",
		"app-armv7.apk":                 "armv7",
		"app-armeabi-v7a-release.apk":   "armv7",
		"app-aarch64.apk":               "arm64",
		"app-x86_64.apk":                "x86_64",
		"app-x86.apk":                   "x86",
		"app-universal.apk":             "universal",
		"app-release.apk":               "",
		"app-noarch.apk":                "universal",
		"app-arm64-v8a-armeabi-v7a.apk": "universal",
	}
	for name, want := range cases {
		got, _ := AssetABI(name)
		if got != want {
			t.Errorf("AssetABI(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestPickArm64PrefersArm64(t *testing.T) {
	res, err := Pick(assets(
		"app-arm64-v8a.apk",
		"app-armeabi-v7a.apk",
		"app-universal.apk",
		"notes.txt",
	), []string{"arm64-v8a", "armeabi-v7a", "armeabi"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Asset.Name != "app-arm64-v8a.apk" || res.Ambiguous {
		t.Fatalf("got %+v", res)
	}
}

func TestPickArmv7FallsBack(t *testing.T) {
	res, err := Pick(assets(
		"app-arm64-v8a.apk",
		"app-armeabi-v7a.apk",
	), []string{"armeabi-v7a", "armeabi"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Asset.Name != "app-armeabi-v7a.apk" {
		t.Fatalf("got %s", res.Asset.Name)
	}
}

func TestPickUniversalWhenNoSpecific(t *testing.T) {
	res, err := Pick(assets("app-universal.apk", "app-x86.apk"), []string{"arm64-v8a"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Asset.Name != "app-universal.apk" {
		t.Fatalf("got %s", res.Asset.Name)
	}
}

func TestPickNoABIHintBeatsNothing(t *testing.T) {
	res, err := Pick(assets("app-release.apk"), []string{"arm64-v8a"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Asset.Name != "app-release.apk" {
		t.Fatalf("got %s", res.Asset.Name)
	}
}

func TestPickRejectsIncompatible(t *testing.T) {
	_, err := Pick(assets("app-x86.apk", "app-x86_64.apk"), []string{"arm64-v8a"})
	if err == nil {
		t.Fatal("expected error for incompatible ABI assets")
	}
}

func TestPickAmbiguous(t *testing.T) {
	res, err := Pick(assets("app-b-arm64.apk", "app-a-arm64.apk"), []string{"arm64-v8a"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Ambiguous || len(res.Candidates) != 2 || res.Asset.Name != "app-a-arm64.apk" {
		t.Fatalf("got %+v", res)
	}
}

func TestPickIgnoresNonAPK(t *testing.T) {
	res, err := Pick(assets("app-arm64-v8a.apk", "app-arm64-v8a.apk.sha256", "app.zip"), []string{"arm64-v8a"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Asset.Name != "app-arm64-v8a.apk" {
		t.Fatalf("got %s", res.Asset.Name)
	}
}
