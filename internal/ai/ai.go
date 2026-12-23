// Package ai asks an OpenAI-compatible chat model which release asset fits a
// device. It is optional: callers fall back to the keyword rules on failure.
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"apphub/internal/netproxy"
	"apphub/internal/selector"
)

type Config struct {
	Enabled    bool   `json:"enabled" yaml:"enabled"`
	BaseURL    string `json:"base_url" yaml:"base_url"`
	APIKey     string `json:"api_key" yaml:"api_key"`
	Model      string `json:"model" yaml:"model"`
	TimeoutSec int    `json:"timeout_sec" yaml:"timeout_sec"`
}

type Client struct {
	proxy  func() string
	logger *slog.Logger
}

func New(proxy func() string, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.Default()
	}
	return &Client{proxy: proxy, logger: logger}
}

type ChooseRequest struct {
	Package     string
	VersionName string
	Repo        string
	Tag         string
	Profile     selector.Profile
	Assets      []selector.Asset
}

type Selection struct {
	Asset  string `json:"asset"`
	Reason string `json:"reason"`
}

func endpoint(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	return base + "/chat/completions"
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) chat(ctx context.Context, cfg Config, messages []chatMessage) (string, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return "", errors.New("未配置 AI 接口地址")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return "", errors.New("未配置 AI 模型名称")
	}
	timeout := time.Duration(cfg.TimeoutSec) * time.Second
	if timeout < 5*time.Second {
		timeout = 30 * time.Second
	}
	proxyURL := ""
	if c.proxy != nil {
		proxyURL = c.proxy()
	}
	httpClient, err := netproxy.HTTPClient(proxyURL, timeout)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(chatRequest{Model: cfg.Model, Messages: messages, Temperature: 0})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint(cfg.BaseURL), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cfg.APIKey))
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("调用 AI 接口失败: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("AI 接口返回 %s: %s", resp.Status, truncate(string(data), 300))
	}
	var out chatResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("AI 接口响应无法解析: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return "", fmt.Errorf("AI 接口报错: %s", out.Error.Message)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("AI 接口没有返回内容")
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

// ChooseAsset asks the model to pick one asset from the list. The returned
// asset name is always validated against the provided assets.
func (c *Client) ChooseAsset(ctx context.Context, cfg Config, req ChooseRequest) (Selection, error) {
	if !cfg.Enabled {
		return Selection{}, errors.New("AI 判断未启用")
	}
	if len(req.Assets) == 0 {
		return Selection{}, errors.New("没有可选的发布资产")
	}
	var names []string
	for _, a := range req.Assets {
		names = append(names, a.Name)
	}
	deviceInfo, _ := json.Marshal(map[string]any{
		"model":           req.Profile.Model,
		"android_version": req.Profile.Android,
		"sdk":             req.Profile.SDK,
		"abi_list":        req.Profile.ABIs,
	})
	userPayload, _ := json.Marshal(map[string]any{
		"package":           req.Package,
		"installed_version": req.VersionName,
		"github_repo":       req.Repo,
		"release_tag":       req.Tag,
		"device":            json.RawMessage(deviceInfo),
		"assets":            names,
	})
	messages := []chatMessage{
		{
			Role: "system",
			Content: "你是 Android 应用发布资产选择器。根据目标设备的 ABI 列表与 Android 版本，从候选资产中选出最适合安装的 APK。" +
				"规则：优先选择与设备首选 ABI 完全匹配的 APK；若没有，则选择设备 abilist 中靠前且兼容的 ABI；" +
				"名称含 universal/noarch 或未标注 ABI 的单个 APK 可作兜底；不要选择非 APK、校验文件、其他架构的包。" +
				"只能从 assets 列表里选，不能编造文件名。只输出一个 JSON 对象，格式为 " +
				"{\"asset\":\"完整文件名\",\"reason\":\"不超过30字的中文理由\"}，不要输出 markdown 或多余文字。",
		},
		{Role: "user", Content: string(userPayload)},
	}
	content, err := c.chat(ctx, cfg, messages)
	if err != nil {
		return Selection{}, err
	}
	var sel Selection
	jsonText := extractJSON(content)
	if jsonText != "" {
		_ = json.Unmarshal([]byte(jsonText), &sel)
	}
	if sel.Asset == "" {
		// Some models reply with just the filename.
		for _, n := range names {
			if strings.Contains(content, n) {
				sel.Asset = n
				break
			}
		}
	}
	if sel.Asset == "" {
		return Selection{}, fmt.Errorf("AI 没有选择资产（原始回复：%s）", truncate(content, 120))
	}
	found := false
	for _, n := range names {
		if n == sel.Asset {
			found = true
			break
		}
	}
	if !found {
		return Selection{}, fmt.Errorf("AI 选择了不存在的资产 %q", sel.Asset)
	}
	sel.Reason = strings.TrimSpace(sel.Reason)
	if sel.Reason == "" {
		sel.Reason = "AI 判断"
	}
	return sel, nil
}

// Test checks that the configured endpoint responds.
func (c *Client) Test(ctx context.Context, cfg Config) error {
	_, err := c.chat(ctx, cfg, []chatMessage{
		{Role: "system", Content: "You are a health check. Reply with OK only."},
		{Role: "user", Content: "ping"},
	})
	return err
}

func extractJSON(content string) string {
	s := strings.TrimSpace(content)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return ""
	}
	return s[start : end+1]
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
