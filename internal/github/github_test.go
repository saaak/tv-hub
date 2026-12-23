package github

import "testing"

func TestNormalizeRepo(t *testing.T) {
	cases := map[string]string{
		"2dust/v2rayNG":                         "2dust/v2rayNG",
		"https://github.com/2dust/v2rayNG":      "2dust/v2rayNG",
		"https://github.com/2dust/v2rayNG/":     "2dust/v2rayNG",
		"https://github.com/2dust/v2rayNG.git":  "2dust/v2rayNG",
		"github.com/2dust/v2rayNG":              "2dust/v2rayNG",
		"git@github.com:2dust/v2rayNG.git":      "2dust/v2rayNG",
		"  https://www.github.com/owner/repo  ": "owner/repo",
	}
	for in, want := range cases {
		got, err := NormalizeRepo(in)
		if err != nil {
			t.Errorf("NormalizeRepo(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeRepo(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", "foo", "https://gitlab.com/a/b", "a/b/c"} {
		if _, err := NormalizeRepo(bad); err == nil {
			t.Errorf("NormalizeRepo(%q) expected error", bad)
		}
	}
}

func TestParseAtom(t *testing.T) {
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <id>tag:github.com,2008:Repository/1/2.4.7</id>
    <updated>2026-12-18T09:29:16Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/2dust/v2rayNG/releases/tag/2.4.7"/>
    <title>2.4.7</title>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/1/v1.10.31</id>
    <updated>2025-12-09T02:42:01Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/2dust/v2rayNG/releases/tag/v1.10.31"/>
    <title>v1.10.31</title>
  </entry>
  <entry>
    <id>tag:github.com,2008:Repository/1/commit</id>
    <updated>2025-01-01T00:00:00Z</updated>
    <link rel="alternate" type="text/html" href="https://github.com/2dust/v2rayNG/commit/abc"/>
    <title>not a release</title>
  </entry>
</feed>`
	releases, err := ParseAtom([]byte(feed))
	if err != nil {
		t.Fatal(err)
	}
	if len(releases) != 2 {
		t.Fatalf("got %d releases: %+v", len(releases), releases)
	}
	if releases[0].Tag != "2.4.7" || releases[1].Tag != "v1.10.31" {
		t.Fatalf("tags: %+v", releases)
	}
	if releases[0].PublishedAt.IsZero() {
		t.Fatal("published time missing")
	}
}

func TestParseAssetsHTML(t *testing.T) {
	html := `<ul>
<li><a href="/2dust/v2rayNG/releases/download/1.10.31/v2rayNG_1.10.31_arm64-v8a.apk">x</a></li>
<li><a href="https://github.com/2dust/v2rayNG/releases/download/1.10.31/v2rayNG_1.10.31_armeabi-v7a.apk">y</a></li>
<li><a href="/2dust/v2rayNG/releases/download/1.10.31/app%20name.apk">z</a></li>
<li><a href="/2dust/v2rayNG/releases/download/1.10.31/notes.txt">n</a></li>
</ul>`
	assets := ParseAssetsHTML([]byte(html))
	if len(assets) != 4 {
		t.Fatalf("got %d assets: %+v", len(assets), assets)
	}
	if assets[0].Name != "v2rayNG_1.10.31_arm64-v8a.apk" {
		t.Fatalf("unexpected asset name %q", assets[0].Name)
	}
	if assets[2].Name != "app name.apk" {
		t.Fatalf("expected unescaped filename, got %q", assets[2].Name)
	}
	if assets[1].URL != "https://github.com/2dust/v2rayNG/releases/download/1.10.31/v2rayNG_1.10.31_armeabi-v7a.apk" {
		t.Fatalf("unexpected url %q", assets[1].URL)
	}
}

func TestParseReleaseLink(t *testing.T) {
	cases := []struct {
		in   string
		want ReleaseLink
	}{
		{"2dust/v2rayNG", ReleaseLink{Repo: "2dust/v2rayNG"}},
		{"https://github.com/2dust/v2rayNG", ReleaseLink{Repo: "2dust/v2rayNG"}},
		{"https://github.com/2dust/v2rayNG/releases", ReleaseLink{Repo: "2dust/v2rayNG"}},
		{"https://github.com/2dust/v2rayNG/releases/latest", ReleaseLink{Repo: "2dust/v2rayNG"}},
		{"https://github.com/2dust/v2rayNG/releases/tag/v1.10.31", ReleaseLink{Repo: "2dust/v2rayNG", Tag: "v1.10.31"}},
		{
			"https://github.com/2dust/v2rayNG/releases/download/1.10.31/v2rayNG_1.10.31_arm64-v8a.apk",
			ReleaseLink{
				Repo: "2dust/v2rayNG", Tag: "1.10.31", AssetName: "v2rayNG_1.10.31_arm64-v8a.apk",
				AssetURL: "https://github.com/2dust/v2rayNG/releases/download/1.10.31/v2rayNG_1.10.31_arm64-v8a.apk",
			},
		},
		{
			"https://github.com/2dust/v2rayNG/releases/latest/download/v2rayNG_1.10.31_arm64-v8a.apk",
			ReleaseLink{
				Repo: "2dust/v2rayNG", AssetName: "v2rayNG_1.10.31_arm64-v8a.apk",
				AssetURL: "https://github.com/2dust/v2rayNG/releases/latest/download/v2rayNG_1.10.31_arm64-v8a.apk",
			},
		},
	}
	for _, c := range cases {
		got, err := ParseReleaseLink(c.in)
		if err != nil {
			t.Errorf("ParseReleaseLink(%q) error: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseReleaseLink(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
	for _, bad := range []string{
		"", "https://gitlab.com/a/b", "https://github.com/a/b/issues",
		"https://github.com/a/b/releases/download/1.0/app.zip",
	} {
		if _, err := ParseReleaseLink(bad); err == nil {
			t.Errorf("ParseReleaseLink(%q) expected error", bad)
		}
	}
}
