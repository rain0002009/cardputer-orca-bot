package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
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
	HTTPProxyEnabled   bool   `json:"http_proxy_enabled"`
	HTTPProxy          string `json:"http_proxy"`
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
		HTTPProxyEnabled:   false,
		HTTPProxy:          "",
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

// MaskProxyURL returns raw with any password portion in userinfo replaced by "***".
// It preserves scheme, username (if any), and host/port, and safely handles
// malformed or unparseable strings without leaking credentials.
func MaskProxyURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}

	schemePrefix := ""
	rest := s
	if idx := strings.Index(s, "://"); idx >= 0 {
		schemePrefix = s[:idx+3]
		rest = s[idx+3:]
	}

	authEnd := strings.IndexAny(rest, "/?#")
	authority := rest
	suffix := ""
	if authEnd >= 0 {
		authority = rest[:authEnd]
		suffix = rest[authEnd:]
	}

	atIdx := strings.LastIndex(authority, "@")
	if atIdx < 0 {
		// Fallback for malformed URLs whose unescaped password contains '/', '?', or '#'.
		lastAt := strings.LastIndex(rest, "@")
		if lastAt < 0 {
			return s
		}
		userInfo := rest[:lastAt]
		colonIdx := strings.IndexByte(userInfo, ':')
		if colonIdx < 0 {
			return s
		}
		return schemePrefix + userInfo[:colonIdx] + ":***@" + rest[lastAt+1:]
	}

	userInfo := authority[:atIdx]
	hostPart := authority[atIdx+1:]
	colonIdx := strings.IndexByte(userInfo, ':')
	if colonIdx < 0 {
		return s
	}
	return schemePrefix + userInfo[:colonIdx] + ":***@" + hostPart + suffix
}

// NormalizeHTTPProxy trims, validates, and normalizes an HTTP/HTTPS proxy address.
// Empty input returns "", nil. Bare host:port or user:pass@host:port entries without
// a scheme ("://") are normalized with an "http://" prefix. Unsupported schemes
// (such as socks5:// or ftp://), whitespace/control characters, missing hosts,
// invalid ports, and non-root paths/queries/fragments are rejected with a
// credential-masked error.
func NormalizeHTTPProxy(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}

	masked := MaskProxyURL(trimmed)
	for _, r := range trimmed {
		if unicode.IsSpace(r) || r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("invalid HTTP proxy %q: must not contain whitespace or control characters", masked)
		}
	}

	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}

	parsed, err := url.Parse(candidate)
	if err != nil {
		return "", fmt.Errorf("invalid HTTP proxy %q: malformed URL", masked)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("invalid HTTP proxy %q: unsupported scheme %q (only http and https are supported)", masked, parsed.Scheme)
	}
	if parsed.Opaque != "" || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("invalid HTTP proxy %q: must not contain path, query, or fragment", masked)
	}

	hostname := parsed.Hostname()
	if hostname == "" {
		return "", fmt.Errorf("invalid HTTP proxy %q: missing host", masked)
	}
	if strings.ContainsAny(hostname, "/\\?#@,") {
		return "", fmt.Errorf("invalid HTTP proxy %q: invalid host", masked)
	}
	if strings.HasPrefix(parsed.Host, "[") || strings.Contains(parsed.Host, "]") {
		if net.ParseIP(hostname) == nil {
			return "", fmt.Errorf("invalid HTTP proxy %q: invalid IPv6 host", masked)
		}
	}

	hasPort := false
	portStr := ""
	if strings.HasPrefix(parsed.Host, "[") {
		idx := strings.LastIndex(parsed.Host, "]")
		if idx < 0 {
			return "", fmt.Errorf("invalid HTTP proxy %q: malformed IPv6 host", masked)
		}
		if idx+1 < len(parsed.Host) {
			if parsed.Host[idx+1] != ':' {
				return "", fmt.Errorf("invalid HTTP proxy %q: malformed host", masked)
			}
			hasPort = true
			portStr = parsed.Host[idx+2:]
		}
	} else if idx := strings.LastIndex(parsed.Host, ":"); idx >= 0 {
		hasPort = true
		portStr = parsed.Host[idx+1:]
	}

	if hasPort {
		if portStr == "" {
			return "", fmt.Errorf("invalid HTTP proxy %q: empty port", masked)
		}
		for i := 0; i < len(portStr); i++ {
			if portStr[i] < '0' || portStr[i] > '9' {
				return "", fmt.Errorf("invalid HTTP proxy %q: invalid port %q", masked, portStr)
			}
		}
		portNum, err := strconv.Atoi(portStr)
		if err != nil || portNum < 1 || portNum > 65535 {
			return "", fmt.Errorf("invalid HTTP proxy %q: port must be between 1 and 65535", masked)
		}
	}

	parsed.Scheme = scheme
	parsed.Path = ""
	parsed.RawPath = ""
	return parsed.String(), nil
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
	c.HTTPProxy = strings.TrimSpace(c.HTTPProxy)
	if c.HTTPProxy == "" {
		c.HTTPProxyEnabled = false
	} else if normalized, err := NormalizeHTTPProxy(c.HTTPProxy); err == nil {
		c.HTTPProxy = normalized
	}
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
