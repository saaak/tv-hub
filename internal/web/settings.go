package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"apphub/internal/ai"
	"apphub/internal/netproxy"
	"apphub/internal/store"
	"apphub/internal/version"
)

type settingsResponse struct {
	ProxyURL        string    `json:"proxy_url"`
	AI              ai.Config `json:"ai"`
	PollIntervalSec int       `json:"poll_interval_sec"`
	Version         string    `json:"version"`
}

type settingsInput struct {
	ProxyURL        *string    `json:"proxy_url"`
	AI              *ai.Config `json:"ai"`
	PollIntervalSec *int       `json:"poll_interval_sec"`
}

func (s *Server) currentProxy() string {
	if v, ok, err := s.st.Setting(store.ProxySettingKey); err == nil && ok {
		return v
	}
	return s.cfg.Proxy.URL
}

func normalizeAI(cfg *ai.Config) {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.TimeoutSec < 5 {
		cfg.TimeoutSec = 30
	}
	if cfg.TimeoutSec > 300 {
		cfg.TimeoutSec = 300
	}
}

func validateAI(cfg ai.Config) error {
	if cfg.Enabled {
		if cfg.BaseURL == "" {
			return errors.New("启用 AI 判断需要填写接口地址")
		}
		if cfg.Model == "" {
			return errors.New("启用 AI 判断需要填写模型名称")
		}
	}
	if cfg.BaseURL != "" {
		u, err := url.Parse(cfg.BaseURL)
		if err != nil {
			return fmt.Errorf("AI 接口地址无效: %w", err)
		}
		if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("AI 接口地址必须以 http:// 或 https:// 开头并包含主机")
		}
	}
	if strings.ContainsAny(cfg.APIKey, "\r\n") {
		return errors.New("API Key 不能包含换行")
	}
	return nil
}

func (s *Server) settingsResponse() settingsResponse {
	return settingsResponse{
		ProxyURL:        s.currentProxy(),
		AI:              s.engine.AIConfig(),
		PollIntervalSec: s.engine.PollInterval(),
		Version:         version.Version,
	}
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settingsResponse())
}

func (s *Server) putSettings(w http.ResponseWriter, r *http.Request) {
	var in settingsInput
	if err := decodeBody(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误: "+err.Error())
		return
	}
	if in.ProxyURL != nil {
		proxyURL := strings.TrimSpace(*in.ProxyURL)
		if _, err := netproxy.Parse(proxyURL); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.st.SetSetting(store.ProxySettingKey, proxyURL); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if in.PollIntervalSec != nil {
		n := *in.PollIntervalSec
		if n < 30 || n > 86400 {
			writeErr(w, http.StatusBadRequest, "检查间隔需在 30 到 86400 秒之间")
			return
		}
		if err := s.st.SetSetting(store.PollIntervalSettingKey, fmt.Sprintf("%d", n)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if in.AI != nil {
		cfg := *in.AI
		normalizeAI(&cfg)
		if err := validateAI(cfg); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		data, err := json.Marshal(cfg)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if err := s.st.SetSetting(store.AISettingKey, string(data)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, s.settingsResponse())
}

type testAIInput struct {
	AI *ai.Config `json:"ai"`
}

func (s *Server) testAI(w http.ResponseWriter, r *http.Request) {
	var in testAIInput
	_ = decodeBody(r, &in)
	cfg := s.engine.AIConfig()
	if in.AI != nil {
		cfg = *in.AI
		normalizeAI(&cfg)
		if err := validateAI(cfg); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	cfg.Enabled = true
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(cfg.TimeoutSec)*time.Second+5*time.Second)
	defer cancel()
	if err := s.engine.TestAI(ctx, cfg); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
