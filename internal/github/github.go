// Package github reads GitHub release information without requiring an API
// token: the public releases Atom feed plus the expanded-assets HTML fragment.
package github

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"apphub/internal/netproxy"
	"apphub/internal/selector"
)

type Release struct {
	Tag         string    `json:"tag"`
	Name        string    `json:"name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
}

type Client struct {
	proxy   func() string
	timeout time.Duration
	logger  *slog.Logger
}

func New(proxy func() string, timeout time.Duration, logger *slog.Logger) *Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{proxy: proxy, timeout: timeout, logger: logger}
}

func (c *Client) httpClient(timeout time.Duration) (*http.Client, error) {
	proxyURL := ""
	if c.proxy != nil {
		proxyURL = c.proxy()
	}
	return netproxy.HTTPClient(proxyURL, timeout)
}

func (c *Client) get(ctx context.Context, targetURL string, timeout time.Duration) ([]byte, error) {
	client, err := c.httpClient(timeout)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "app-hub/"+serviceUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/atom+xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求 %s 失败: %w", targetURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("GitHub 返回 404：仓库或 Release 不存在")
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("GitHub 返回 %s：请求被限流，可稍后再试或配置出站代理", resp.Status)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("GitHub 返回 %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	return data, nil
}

const serviceUserAgent = "0.1"

// Releases lists releases from newest to oldest via the Atom feed.
func (c *Client) Releases(ctx context.Context, repo string) ([]Release, error) {
	repo, err := NormalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	data, err := c.get(ctx, "https://github.com/"+repo+"/releases.atom", c.timeout)
	if err != nil {
		return nil, err
	}
	releases, err := ParseAtom(data)
	if err != nil {
		return nil, err
	}
	if len(releases) == 0 {
		return nil, errors.New("该仓库没有可用的 Release")
	}
	sort.SliceStable(releases, func(i, j int) bool { return releases[i].PublishedAt.After(releases[j].PublishedAt) })
	return releases, nil
}

// LatestRelease returns GitHub's "Latest release" (stable) when one exists.
// Repositories that only publish pre-releases fall back to the newest Atom
// entry. The stable tag comes from the /releases/latest redirect, which does
// not use the rate-limited API.
func (c *Client) LatestRelease(ctx context.Context, repo string) (Release, error) {
	repo, err := NormalizeRepo(repo)
	if err != nil {
		return Release{}, err
	}
	releases, err := c.Releases(ctx, repo)
	if err != nil {
		return Release{}, err
	}
	tag, ok, err := c.latestStableTag(ctx, repo)
	if err != nil {
		c.logger.Warn("resolve latest stable release failed, using newest atom entry", "repo", repo, "error", err)
		return releases[0], nil
	}
	if !ok {
		return releases[0], nil
	}
	for _, r := range releases {
		if r.Tag == tag {
			return r, nil
		}
	}
	return Release{
		Tag:     tag,
		Name:    tag,
		HTMLURL: "https://github.com/" + repo + "/releases/tag/" + url.PathEscape(tag),
	}, nil
}

func (c *Client) latestStableTag(ctx context.Context, repo string) (string, bool, error) {
	client, err := c.httpClient(c.timeout)
	if err != nil {
		return "", false, err
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	target := "https://github.com/" + repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("User-Agent", "app-hub/"+serviceUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("请求 %s 失败: %w", target, err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return "", false, nil
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		tag, ok := tagFromURL(resp.Header.Get("Location"))
		if !ok {
			return "", false, nil
		}
		return tag, true, nil
	default:
		return "", false, nil
	}
}

type atomFeed struct {
	Entries []atomEntry `xml:"entry"`
}

type atomEntry struct {
	Title   string `xml:"title"`
	Updated string `xml:"updated"`
	Links   []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
	} `xml:"link"`
}

// ParseAtom extracts release tags and publish times from a releases.atom feed.
func ParseAtom(data []byte) ([]Release, error) {
	var feed atomFeed
	if err := xml.Unmarshal(data, &feed); err != nil {
		return nil, fmt.Errorf("解析 Release 列表失败: %w", err)
	}
	var out []Release
	for _, e := range feed.Entries {
		var href string
		for _, l := range e.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				href = l.Href
				break
			}
		}
		if href == "" {
			continue
		}
		tag, ok := tagFromURL(href)
		if !ok {
			continue
		}
		t, _ := time.Parse(time.RFC3339, strings.TrimSpace(e.Updated))
		out = append(out, Release{
			Tag:         tag,
			Name:        strings.TrimSpace(e.Title),
			HTMLURL:     href,
			PublishedAt: t,
		})
	}
	return out, nil
}

func tagFromURL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	const marker = "/releases/tag/"
	idx := strings.Index(u.Path, marker)
	if idx < 0 {
		return "", false
	}
	tag := u.Path[idx+len(marker):]
	tag, err = url.PathUnescape(tag)
	if err != nil || tag == "" {
		return "", false
	}
	return tag, true
}

var assetHrefRe = regexp.MustCompile(`href="([^"]*?/releases/download/[^"]+)"`)

// Assets lists the downloadable assets of one release from the expanded
// assets HTML fragment.
func (c *Client) Assets(ctx context.Context, repo, tag string) ([]selector.Asset, error) {
	repo, err := NormalizeRepo(repo)
	if err != nil {
		return nil, err
	}
	target := "https://github.com/" + repo + "/releases/expanded_assets/" + url.PathEscape(tag)
	data, err := c.get(ctx, target, c.timeout)
	if err != nil {
		return nil, err
	}
	return ParseAssetsHTML(data), nil
}

// ParseAssetsHTML extracts release asset download links from GitHub's
// expanded_assets fragment.
func ParseAssetsHTML(data []byte) []selector.Asset {
	matches := assetHrefRe.FindAllSubmatch(data, -1)
	seen := map[string]bool{}
	var out []selector.Asset
	for _, m := range matches {
		href := html.UnescapeString(string(m[1]))
		full := href
		if strings.HasPrefix(href, "/") {
			full = "https://github.com" + href
		}
		u, err := url.Parse(full)
		if err != nil {
			continue
		}
		name := path.Base(u.Path)
		if decoded, err := url.PathUnescape(name); err == nil {
			name = decoded
		}
		if name == "" || name == "." || name == "/" || seen[full] {
			continue
		}
		seen[full] = true
		out = append(out, selector.Asset{Name: name, URL: full})
	}
	return out
}

// Download saves an asset to dest, reusing an existing non-empty file.
func (c *Client) Download(ctx context.Context, assetURL, dest string) (int64, error) {
	if st, err := os.Stat(dest); err == nil && st.Size() > 0 {
		return st.Size(), nil
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, err
	}
	client, err := c.httpClient(0) // no overall timeout; bound by ctx
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "app-hub/"+serviceUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("下载失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("下载失败: GitHub 返回 %s", resp.Status)
	}
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(tmp)
		return 0, fmt.Errorf("下载中断: %w", copyErr)
	}
	if closeErr != nil {
		os.Remove(tmp)
		return 0, closeErr
	}
	if n == 0 {
		os.Remove(tmp)
		return 0, errors.New("下载到的文件为空")
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	return n, nil
}

// NormalizeRepo accepts owner/repo, github.com URLs and git@ URLs and returns
// the canonical "owner/repo" form.
func NormalizeRepo(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, ".git")
	if s == "" {
		return "", errors.New("请填写 GitHub 仓库，格式 owner/repo")
	}
	s = strings.TrimPrefix(s, "git@github.com:")
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return "", fmt.Errorf("仓库地址无效: %w", err)
		}
		host := strings.ToLower(u.Hostname())
		if host != "github.com" && host != "www.github.com" {
			return "", errors.New("只支持 github.com 上的仓库")
		}
		s = strings.Trim(u.Path, "/")
	} else {
		for _, prefix := range []string{"github.com/", "www.github.com/"} {
			if strings.HasPrefix(strings.ToLower(s), prefix) {
				s = s[len(prefix):]
				break
			}
		}
	}
	parts := strings.Split(strings.Trim(s, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", errors.New("仓库格式应为 owner/repo，例如 2dust/v2rayNG")
	}
	for _, p := range parts {
		if !validRepoPart(p) {
			return "", fmt.Errorf("仓库名包含非法字符: %s", p)
		}
	}
	return parts[0] + "/" + parts[1], nil
}

// ReleaseLink describes what a user-supplied GitHub link points at.
// Tag and AssetName are empty when the link only names a repository (latest
// release) or a release tag (install that tag).
type ReleaseLink struct {
	Repo      string
	Tag       string
	AssetName string
	AssetURL  string
}

// ParseReleaseLink accepts owner/repo, repository URLs, release tag URLs and
// direct release asset download URLs.
func ParseReleaseLink(raw string) (ReleaseLink, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ReleaseLink{}, errors.New("请填写 GitHub 仓库或 Release 链接")
	}
	lower := strings.ToLower(s)
	if !strings.Contains(s, "://") {
		if strings.HasPrefix(lower, "github.com/") || strings.HasPrefix(lower, "www.github.com/") {
			s = "https://" + s
		} else {
			repo, err := NormalizeRepo(s)
			if err != nil {
				return ReleaseLink{}, err
			}
			return ReleaseLink{Repo: repo}, nil
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return ReleaseLink{}, fmt.Errorf("链接无效: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if host != "github.com" && host != "www.github.com" {
		return ReleaseLink{}, errors.New("只支持 github.com 链接")
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(parts) < 2 {
		return ReleaseLink{}, errors.New("链接里缺少 owner/repo")
	}
	unescape := func(v string) string {
		if decoded, err := url.PathUnescape(v); err == nil {
			return decoded
		}
		return v
	}
	repo, err := NormalizeRepo(unescape(parts[0]) + "/" + unescape(parts[1]))
	if err != nil {
		return ReleaseLink{}, err
	}
	link := ReleaseLink{Repo: repo}
	rest := parts[2:]
	if len(rest) == 0 {
		return link, nil
	}
	if rest[0] != "releases" {
		return ReleaseLink{}, fmt.Errorf("不支持的 GitHub 链接路径: /%s", strings.Join(rest, "/"))
	}
	if len(rest) == 1 {
		return link, nil
	}
	if rest[1] == "latest" {
		if len(rest) >= 4 && rest[2] == "download" {
			asset := path.Base(unescape(strings.Join(rest[3:], "/")))
			if asset == "" || asset == "." || asset == "/" {
				return ReleaseLink{}, errors.New("Release 下载链接不完整")
			}
			if !selector.IsAPK(asset) {
				return ReleaseLink{}, errors.New("该 GitHub 下载链接不是 APK 文件")
			}
			link.AssetName = asset
			link.AssetURL = "https://github.com/" + repo + "/releases/latest/download/" + url.PathEscape(asset)
			return link, nil
		}
		return link, nil
	}
	switch rest[1] {
	case "tag":
		if len(rest) < 3 {
			return ReleaseLink{}, errors.New("Release tag 链接不完整")
		}
		link.Tag = unescape(rest[2])
		if link.Tag == "" {
			return ReleaseLink{}, errors.New("Release tag 为空")
		}
		return link, nil
	case "download":
		if len(rest) < 4 {
			return ReleaseLink{}, errors.New("Release 下载链接不完整")
		}
		link.Tag = unescape(rest[2])
		asset := unescape(strings.Join(rest[3:], "/"))
		asset = path.Base(asset)
		if link.Tag == "" || asset == "" || asset == "." || asset == "/" {
			return ReleaseLink{}, errors.New("Release 下载链接不完整")
		}
		if !selector.IsAPK(asset) {
			return ReleaseLink{}, errors.New("该 GitHub 下载链接不是 APK 文件")
		}
		link.AssetName = asset
		link.AssetURL = "https://github.com/" + repo + "/releases/download/" +
			url.PathEscape(link.Tag) + "/" + url.PathEscape(asset)
		return link, nil
	default:
		return ReleaseLink{}, fmt.Errorf("不支持的 Release 链接: /%s", strings.Join(rest, "/"))
	}
}

func validRepoPart(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return s != "" && s != "." && s != ".."
}
