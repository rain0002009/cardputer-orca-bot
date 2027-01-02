package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	AppDirName            = "cardputer-orca-bot"
	ConfigFile            = "config.json"
	DefaultReleaseBaseURL = "https://github.com/stablyai/orca/releases/latest/download"
)

// Config stores user preferences in $HOME/.config/cardputer-orca-bot/config.json.
type Config struct {
	OrcaBin            string `json:"orca_bin"`
	OrcaReleaseBaseURL string `json:"orca_release_base_url"`
	DefaultEnvironment string `json:"default_environment"`
	FontPath           string `json:"font_path,omitempty"`
	FontSize           int    `json:"font_size"`
	WaitTimeoutSec     int    `json:"wait_timeout_sec"`
	MessageLimit       int    `json:"message_limit"`
	PreviewScale       int    `json:"preview_scale"`
	FBDevice           string `json:"fb_device,omitempty"`
	InputMode          string `json:"input_mode"`
	InputDevice        string `json:"input_device,omitempty"`
}

// Default returns the default configuration tailored for CardputerZero (320x170).
func Default() Config {
	return Config{
		OrcaBin:            "",
		OrcaReleaseBaseURL: DefaultReleaseBaseURL,
		DefaultEnvironment: "local",
		FontPath:           "",
		FontSize:           12,
		WaitTimeoutSec:     90,
		MessageLimit:       30,
		PreviewScale:       3,
		FBDevice:           "",
		InputMode:          "auto",
		InputDevice:        "",
	}
}

// NormalizeReleaseBaseURL trims surrounding whitespace and trailing slashes from raw
// and validates that it uses an http or https scheme with a non-empty host.
// Empty or invalid values fall back to DefaultReleaseBaseURL.
func NormalizeReleaseBaseURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return DefaultReleaseBaseURL
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return DefaultReleaseBaseURL
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") || parsed.Host == "" {
		return DefaultReleaseBaseURL
	}
	return trimmed
}

// DefaultPath returns $HOME/.config/cardputer-orca-bot/config.json per CP0_dev.md.
func DefaultPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", AppDirName, ConfigFile), nil
}

// Normalize clamps out-of-range values and fills blank defaults.
func (c *Config) Normalize() {
	def := Default()
	c.OrcaBin = strings.TrimSpace(c.OrcaBin)
	c.OrcaReleaseBaseURL = NormalizeReleaseBaseURL(c.OrcaReleaseBaseURL)
	if strings.TrimSpace(c.DefaultEnvironment) == "" {
		c.DefaultEnvironment = def.DefaultEnvironment
	}
	if c.FontSize < 12 {
		c.FontSize = 12
	}
	if c.FontSize > 16 {
		c.FontSize = 16
	}
	if c.WaitTimeoutSec < 10 {
		c.WaitTimeoutSec = 10
	}
	if c.WaitTimeoutSec > 600 {
		c.WaitTimeoutSec = 600
	}
	if c.MessageLimit < 5 {
		c.MessageLimit = 5
	}
	if c.MessageLimit > 100 {
		c.MessageLimit = 100
	}
	if c.PreviewScale < 1 {
		c.PreviewScale = 1
	}
	if c.PreviewScale > 6 {
		c.PreviewScale = 6
	}
	switch strings.ToLower(strings.TrimSpace(c.InputMode)) {
	case "auto", "evdev", "tty":
		c.InputMode = strings.ToLower(strings.TrimSpace(c.InputMode))
	default:
		c.InputMode = def.InputMode
	}
}

// Load reads configuration from path. If the file does not exist, Default() is returned without error.
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Default(), fmt.Errorf("parse config %s: %w", path, err)
	}
	cfg.Normalize()
	return cfg, nil
}

// Save writes configuration atomically to path, creating parent directories if needed.
func Save(path string, cfg Config) error {
	cfg.Normalize()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config directory %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace config %s: %w", path, err)
	}
	return nil
}
