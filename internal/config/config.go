// Package config loads app-hub's YAML configuration.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server  ServerConfig  `yaml:"server"`
	Storage StorageConfig `yaml:"storage"`
	ADB     ADBConfig     `yaml:"adb"`
	Poll    PollConfig    `yaml:"poll"`
	Proxy   ProxyConfig   `yaml:"proxy"`
	AI      AIConfig      `yaml:"ai"`
}

type ServerConfig struct {
	Listen  string `yaml:"listen" json:"listen"`
	BaseURL string `yaml:"base_url" json:"base_url"`
	// GatewayPrefix is the public path when served through the fnOS unified
	// gateway, for example "/app/tv-hub". Empty means root on its own port.
	GatewayPrefix string `yaml:"gateway_prefix" json:"gateway_prefix"`
}

type StorageConfig struct {
	Path         string `yaml:"path" json:"path"`
	DownloadsDir string `yaml:"downloads_dir" json:"downloads_dir"`
}

type ADBConfig struct {
	Binary            string `yaml:"binary" json:"binary"`
	TimeoutSec        int    `yaml:"timeout_sec" json:"timeout_sec"`
	InstallTimeoutSec int    `yaml:"install_timeout_sec" json:"install_timeout_sec"`
}

type PollConfig struct {
	IntervalSec int `yaml:"interval_sec" json:"interval_sec"`
}

type ProxyConfig struct {
	URL string `yaml:"url" json:"url"`
}

type AIConfig struct {
	Enabled    bool   `yaml:"enabled" json:"enabled"`
	BaseURL    string `yaml:"base_url" json:"base_url"`
	APIKey     string `yaml:"api_key" json:"api_key"`
	Model      string `yaml:"model" json:"model"`
	TimeoutSec int    `yaml:"timeout_sec" json:"timeout_sec"`
}

func defaults() Config {
	return Config{
		Server:  ServerConfig{Listen: ":8026"},
		Storage: StorageConfig{Path: "/app/data/apphub.db", DownloadsDir: "/app/data/downloads"},
		ADB:     ADBConfig{Binary: "adb", TimeoutSec: 30, InstallTimeoutSec: 900},
		Poll:    PollConfig{IntervalSec: 300},
		AI:      AIConfig{TimeoutSec: 30},
	}
}

// Default returns the built-in defaults before loading a config file.
func Default() Config { return defaults() }

// Load reads the config file, expands ${VAR} references and fills defaults.
func Load(path string) (Config, error) {
	cfg := defaults()
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("读取配置失败: %w", err)
	}
	expanded := os.ExpandEnv(string(data))
	if err := yaml.Unmarshal([]byte(expanded), &cfg); err != nil {
		return cfg, fmt.Errorf("解析配置失败: %w", err)
	}
	applyDefaults(&cfg)
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func applyDefaults(c *Config) {
	d := defaults()
	if strings.TrimSpace(c.Server.Listen) == "" {
		c.Server.Listen = d.Server.Listen
	}
	c.Server.GatewayPrefix = strings.TrimRight(strings.TrimSpace(c.Server.GatewayPrefix), "/")
	c.Server.BaseURL = strings.TrimRight(strings.TrimSpace(c.Server.BaseURL), "/")
	if strings.TrimSpace(c.Storage.Path) == "" {
		c.Storage.Path = d.Storage.Path
	}
	if strings.TrimSpace(c.Storage.DownloadsDir) == "" {
		c.Storage.DownloadsDir = d.Storage.DownloadsDir
	}
	if strings.TrimSpace(c.ADB.Binary) == "" {
		c.ADB.Binary = d.ADB.Binary
	}
	if c.ADB.TimeoutSec <= 0 {
		c.ADB.TimeoutSec = d.ADB.TimeoutSec
	}
	if c.ADB.InstallTimeoutSec <= 0 {
		c.ADB.InstallTimeoutSec = d.ADB.InstallTimeoutSec
	}
	if c.Poll.IntervalSec <= 0 {
		c.Poll.IntervalSec = d.Poll.IntervalSec
	}
	if c.AI.TimeoutSec <= 0 {
		c.AI.TimeoutSec = d.AI.TimeoutSec
	}
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.Server.Listen) == "" {
		return errors.New("server.listen 不能为空")
	}
	if c.Server.GatewayPrefix != "" && !strings.HasPrefix(c.Server.GatewayPrefix, "/") {
		return errors.New("server.gateway_prefix 必须以 / 开头")
	}
	if strings.TrimSpace(c.Storage.Path) == "" {
		return errors.New("storage.path 不能为空")
	}
	if c.Poll.IntervalSec < 30 {
		return errors.New("poll.interval_sec 不能小于 30 秒")
	}
	if c.ADB.TimeoutSec < 1 {
		return errors.New("adb.timeout_sec 不能小于 1")
	}
	return nil
}
