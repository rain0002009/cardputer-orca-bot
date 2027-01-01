package orca

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/wuji/cardputer-orca-bot/internal/config"
)

var loopbackNoProxyHosts = []string{"localhost", "127.0.0.1", "::1"}

// validateEnabledProxy validates and normalizes an enabled HTTP proxy URL.
// It fails fast with a password-masked error if proxyURL is empty or invalid.
func validateEnabledProxy(proxyURL string) (string, *url.URL, error) {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		return "", nil, errors.New("HTTP proxy is enabled but proxy address is empty")
	}
	normalized, err := config.NormalizeHTTPProxy(trimmed)
	if err != nil {
		return "", nil, err
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return "", nil, fmt.Errorf("invalid HTTP proxy %q: malformed URL", config.MaskProxyURL(trimmed))
	}
	return normalized, parsed, nil
}

// mergeLoopbackNoProxy merges any existing NO_PROXY / no_proxy values with the
// required loopback addresses (localhost, 127.0.0.1, ::1) without duplicates.
func mergeLoopbackNoProxy(existingValues ...string) string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(loopbackNoProxyHosts)+4)

	addEntry := func(raw string) {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			return
		}
		key := strings.ToLower(entry)
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, entry)
	}

	for _, val := range existingValues {
		for _, part := range strings.Split(val, ",") {
			addEntry(part)
		}
	}
	for _, host := range loopbackNoProxyHosts {
		addEntry(host)
	}
	return strings.Join(out, ",")
}

func extractNoProxyFromEnv(env []string) []string {
	var values []string
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		key := kv[:idx]
		if strings.EqualFold(key, "NO_PROXY") {
			values = append(values, kv[idx+1:])
		}
	}
	return values
}

// buildProxyEnv constructs a child process environment slice applying the global
// HTTP proxy policy (ADR-0002). When enabled is false, it returns nil, nil so the
// caller inherits the host environment unchanged.
func buildProxyEnv(baseEnv []string, enabled bool, proxyURL string) ([]string, error) {
	if !enabled {
		return nil, nil
	}

	normalized, _, err := validateEnabledProxy(proxyURL)
	if err != nil {
		return nil, err
	}

	mergedNoProxy := mergeLoopbackNoProxy(extractNoProxyFromEnv(baseEnv)...)

	filtered := make([]string, 0, len(baseEnv)+6)
	for _, kv := range baseEnv {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			filtered = append(filtered, kv)
			continue
		}
		key := kv[:idx]
		if strings.EqualFold(key, "HTTP_PROXY") ||
			strings.EqualFold(key, "HTTPS_PROXY") ||
			strings.EqualFold(key, "ALL_PROXY") ||
			strings.EqualFold(key, "NO_PROXY") {
			continue
		}
		filtered = append(filtered, kv)
	}

	// Emit lowercase followed by uppercase so case-sensitive Unix child processes
	// receive both forms, while Windows (case-insensitive env deduplication in os/exec)
	// retains canonical uppercase keys that resolve for both cases.
	filtered = append(filtered,
		"http_proxy="+normalized,
		"https_proxy="+normalized,
		"no_proxy="+mergedNoProxy,
		"HTTP_PROXY="+normalized,
		"HTTPS_PROXY="+normalized,
		"NO_PROXY="+mergedNoProxy,
	)
	return filtered, nil
}

// makeProxyFunc returns a net/http Transport.Proxy function that routes http and
// https requests through proxyURL unless the target host is loopback or matches noProxy.
func makeProxyFunc(proxyURL *url.URL, noProxy string) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "http" && scheme != "https" {
			return nil, nil
		}
		if isLoopbackHost(req.URL.Hostname()) || shouldBypassNoProxy(req.URL, noProxy) {
			return nil, nil
		}
		return proxyURL, nil
	}
}

// proxyFromEnvironment resolves HTTP_PROXY / HTTPS_PROXY / NO_PROXY from the
// current process environment, matching Go's golang.org/x/net/http/httpproxy
// semantics (loopback bypass, leading-dot NO_PROXY subdomain matching, and
// scheme-specific proxy selection) without the process-wide sync.Once cache in
// http.ProxyFromEnvironment (which ignores runtime env changes and breaks
// t.Setenv tests).
func proxyFromEnvironment(req *http.Request) (*url.URL, error) {
	if req == nil || req.URL == nil {
		return nil, nil
	}

	scheme := strings.ToLower(req.URL.Scheme)
	var rawProxy string
	switch scheme {
	case "http":
		rawProxy = getEnvAny("HTTP_PROXY", "http_proxy")
	case "https":
		rawProxy = getEnvAny("HTTPS_PROXY", "https_proxy")
	default:
		return nil, nil
	}
	rawProxy = strings.TrimSpace(rawProxy)
	if rawProxy == "" {
		return nil, nil
	}

	noProxy := getEnvAny("NO_PROXY", "no_proxy")
	if isLoopbackHost(req.URL.Hostname()) || shouldBypassNoProxy(req.URL, noProxy) {
		return nil, nil
	}

	candidate := rawProxy
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy address %q: malformed URL", config.MaskProxyURL(rawProxy))
	}
	return parsed, nil
}

func getEnvAny(names ...string) string {
	for _, name := range names {
		if val := os.Getenv(name); val != "" {
			return val
		}
	}
	return ""
}

// isLoopbackHost reports whether hostname is localhost, a *.localhost subdomain,
// or a loopback IP literal (e.g. 127.0.0.1, 127.x.x.x, ::1), matching standard
// Go httpproxy.FromEnvironment loopback bypass behavior.
func isLoopbackHost(hostname string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

// shouldBypassNoProxy reports whether targetURL matches any comma-separated rule
// in noProxy (supporting "*", exact/suffix domains, optional ports, IPs, and CIDRs).
func shouldBypassNoProxy(targetURL *url.URL, noProxy string) bool {
	if targetURL == nil || strings.TrimSpace(noProxy) == "" {
		return false
	}

	host := strings.ToLower(strings.TrimSuffix(targetURL.Hostname(), "."))
	if host == "" {
		return false
	}
	port := targetURL.Port()
	if port == "" {
		switch strings.ToLower(targetURL.Scheme) {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	reqIP := net.ParseIP(host)

	for _, rawEntry := range strings.Split(noProxy, ",") {
		entry := strings.ToLower(strings.TrimSpace(rawEntry))
		if entry == "" {
			continue
		}
		if entry == "*" {
			return true
		}

		// CIDR rule (e.g. 127.0.0.0/8, 10.0.0.0/8).
		if strings.Contains(entry, "/") {
			if _, ipNet, err := net.ParseCIDR(entry); err == nil {
				if reqIP != nil && ipNet.Contains(reqIP) {
					return true
				}
			}
			continue
		}

		// Bare IP rule (IPv4 or IPv6 without port, e.g. 127.0.0.1, ::1, [::1]).
		if entryIP := net.ParseIP(strings.Trim(entry, "[]")); entryIP != nil {
			if reqIP != nil && reqIP.Equal(entryIP) {
				return true
			}
			continue
		}

		// Host:port or [ipv6]:port rule.
		entryHost := entry
		if h, p, err := net.SplitHostPort(entry); err == nil {
			if p != "" && p != port {
				continue
			}
			entryHost = h
			if entryIP := net.ParseIP(entryHost); entryIP != nil {
				if reqIP != nil && reqIP.Equal(entryIP) {
					return true
				}
				continue
			}
		}

		// Domain / hostname match (matching Go httpproxy semantics:
		// ".example.com" matches subdomains only, while "example.com" matches
		// both exact domain and subdomains).
		hasLeadingDot := strings.HasPrefix(entryHost, ".")
		domain := strings.TrimSuffix(strings.TrimPrefix(entryHost, "."), ".")
		if domain == "" || strings.HasPrefix(domain, ".") {
			continue
		}
		if hasLeadingDot {
			if strings.HasSuffix(host, "."+domain) {
				return true
			}
		} else if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}

	return false
}

// sanitizeProxyError strips any raw proxy URL or password from err so credentials
// are never leaked in UI errors or logs.
func sanitizeProxyError(err error, rawProxyURL string) error {
	if err == nil || rawProxyURL == "" {
		return err
	}
	msg := err.Error()
	masked := config.MaskProxyURL(rawProxyURL)
	sanitized := strings.ReplaceAll(msg, rawProxyURL, masked)
	if parsed, parseErr := url.Parse(rawProxyURL); parseErr == nil && parsed.User != nil {
		if pass, hasPass := parsed.User.Password(); hasPass && pass != "" {
			sanitized = strings.ReplaceAll(sanitized, parsed.User.String()+"@", parsed.User.Username()+":***@")
			sanitized = strings.ReplaceAll(sanitized, ":"+pass+"@", ":***@")
			sanitized = strings.ReplaceAll(sanitized, pass, "***")
		}
	}
	if sanitized == msg {
		return err
	}
	return errors.New(sanitized)
}
