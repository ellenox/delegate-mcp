package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DashboardConfig struct {
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"`
}

type FileConfig struct {
	Endpoint        string          `json:"endpoint,omitempty"`
	Model           string          `json:"model,omitempty"`
	TimeoutSeconds  float64         `json:"timeout_seconds,omitempty"`
	MaxConcurrency  int             `json:"max_concurrency,omitempty"`
	CooldownSeconds float64         `json:"cooldown_seconds,omitempty"`
	AllowedRoots    []string        `json:"allowed_roots,omitempty"`
	LogDB           string          `json:"log_db,omitempty"`
	Dashboard       DashboardConfig `json:"dashboard,omitempty"`
}

type Config struct {
	HelperURL      string
	ModelAlias     string
	TimeoutSec     float64
	MaxConcurrency int
	CooldownSec    float64
	AllowedRoots   []string
	LogDB          string
	DashboardHost  string
	DashboardPort  int
}

func defaultBinaryDir() string {
	exe, err := os.Executable()
	if err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		return filepath.Dir(exe)
	}
	return "."
}

func resolveConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("DELEGATE_CONFIG")); p != "" {
		return p
	}
	return filepath.Join(defaultBinaryDir(), "config.json")
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func loadConfigFromPath(path string) (Config, error) {
	cfg := Config{
		HelperURL:      "http://127.0.0.1:8080/v1/chat/completions",
		ModelAlias:     "local-helper",
		TimeoutSec:     300,
		MaxConcurrency: 3,
		CooldownSec:    60,
		DashboardHost:  "127.0.0.1",
		DashboardPort:  8787,
	}

	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var fc FileConfig
			if err := json.Unmarshal(data, &fc); err != nil {
				return Config{}, fmt.Errorf("invalid config.json (%s): %w", path, err)
			}
			if fc.Endpoint != "" {
				cfg.HelperURL = fc.Endpoint
			}
			if fc.Model != "" {
				cfg.ModelAlias = fc.Model
			}
			if fc.TimeoutSeconds > 0 {
				cfg.TimeoutSec = fc.TimeoutSeconds
			}
			if fc.MaxConcurrency > 0 {
				cfg.MaxConcurrency = fc.MaxConcurrency
			}
			if fc.CooldownSeconds > 0 {
				cfg.CooldownSec = fc.CooldownSeconds
			}
			if len(fc.AllowedRoots) > 0 {
				cfg.AllowedRoots = fc.AllowedRoots
			}
			if fc.LogDB != "" {
				cfg.LogDB = fc.LogDB
			}
			if fc.Dashboard.Host != "" {
				cfg.DashboardHost = fc.Dashboard.Host
			}
			if fc.Dashboard.Port > 0 {
				cfg.DashboardPort = fc.Dashboard.Port
			}
		}
	}

	// Optional environment variable overrides (useful for tests/CI).
	if v := os.Getenv("DELEGATE_CHAT_URL"); v != "" {
		cfg.HelperURL = v
	}
	if v := os.Getenv("DELEGATE_MODEL"); v != "" {
		cfg.ModelAlias = v
	}
	if v := os.Getenv("DELEGATE_TIMEOUT"); v != "" {
		t, err := strconv.ParseFloat(v, 64)
		if err != nil || t <= 0 || math.IsNaN(t) || math.IsInf(t, 0) {
			return Config{}, fmt.Errorf("DELEGATE_TIMEOUT must be positive")
		}
		cfg.TimeoutSec = t
	}
	if v := os.Getenv("DELEGATE_MAX_CONCURRENCY"); v != "" {
		m, err := strconv.Atoi(v)
		if err != nil || m < 1 {
			return Config{}, fmt.Errorf("DELEGATE_MAX_CONCURRENCY must be positive")
		}
		cfg.MaxConcurrency = m
	}
	if v := os.Getenv("DELEGATE_COOLDOWN_SECONDS"); v != "" {
		c, err := strconv.ParseFloat(v, 64)
		if err != nil || c <= 0 || math.IsNaN(c) || math.IsInf(c, 0) {
			return Config{}, fmt.Errorf("DELEGATE_COOLDOWN_SECONDS must be positive and finite")
		}
		cfg.CooldownSec = c
	}
	if v := strings.TrimSpace(os.Getenv("DELEGATE_ALLOWED_ROOTS")); v != "" {
		var roots []string
		for _, r := range strings.Split(v, ",") {
			if s := strings.TrimSpace(r); s != "" {
				roots = append(roots, s)
			}
		}
		cfg.AllowedRoots = roots
	}
	if v, ok := os.LookupEnv("DELEGATE_LOG_DB"); ok {
		cfg.LogDB = v
	}
	if v := os.Getenv("DELEGATE_DASHBOARD_HOST"); v != "" {
		cfg.DashboardHost = v
	}
	if v := os.Getenv("DELEGATE_DASHBOARD_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			cfg.DashboardPort = p
		}
	}
	return cfg, nil
}

func LoadConfig() (Config, error) {
	return loadConfigFromPath(resolveConfigPath())
}

// ConfigLoader caches Config and hot-reloads it whenever config.json's mtime changes.
type ConfigLoader struct {
	path    string
	mu      sync.Mutex
	cfg     Config
	modTime time.Time
}

func NewConfigLoader(path string) (*ConfigLoader, error) {
	cfg, err := loadConfigFromPath(path)
	if err != nil {
		return nil, err
	}
	var mt time.Time
	if info, err := os.Stat(path); err == nil {
		mt = info.ModTime()
	}
	return &ConfigLoader{path: path, cfg: cfg, modTime: mt}, nil
}

func NewStaticConfigLoader(cfg Config) *ConfigLoader {
	return &ConfigLoader{cfg: cfg}
}

func (l *ConfigLoader) Current() Config {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.path != "" {
		if info, err := os.Stat(l.path); err == nil && !info.ModTime().Equal(l.modTime) {
			if updated, err := loadConfigFromPath(l.path); err == nil {
				l.cfg = updated
				l.modTime = info.ModTime()
			}
		}
	}
	return l.cfg
}
