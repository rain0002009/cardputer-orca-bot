package orca

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

var (
	// ErrMobileOnlyPairingCode indicates a mobile-scoped QR code (e.g. `orca pair --mobile`),
	// which Orca CLI (`orca environment add`) does not accept.
	ErrMobileOnlyPairingCode = errors.New("mobile-only pairing code")

	// ErrInvalidPairingCode indicates an empty, malformed, unsupported, or non-Orca payload.
	ErrInvalidPairingCode = errors.New("invalid pairing code")
)

// ParsedPairingCode holds a validated Runtime Pairing Code ready to pass to
// `orca environment add --pairing-code` along with metadata extracted from its offer.
type ParsedPairingCode struct {
	Code          string
	Endpoint      string
	SuggestedName string
}

type pairingOfferPayload struct {
	V            int    `json:"v"`
	Endpoint     string `json:"endpoint"`
	DeviceToken  string `json:"deviceToken"`
	PublicKeyB64 string `json:"publicKeyB64"`
	Scope        string `json:"scope"`
}

// ParseRuntimePairingCode parses and validates an Orca Runtime Pairing Code in any of:
//   - `orca://pair?code=<base64url>`
//   - `orca://pair#<base64url>`
//   - bare base64url/base64 encoded offer JSON
func ParseRuntimePairingCode(raw string) (*ParsedPairingCode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, ErrInvalidPairingCode
	}

	token, err := extractPairingToken(trimmed)
	if err != nil {
		return nil, err
	}

	payloadBytes, err := decodePairingBase64(token)
	if err != nil {
		return nil, ErrInvalidPairingCode
	}

	var offer pairingOfferPayload
	if err := json.Unmarshal(payloadBytes, &offer); err != nil {
		return nil, ErrInvalidPairingCode
	}
	if offer.V != 2 {
		return nil, ErrInvalidPairingCode
	}

	scope := strings.TrimSpace(offer.Scope)
	if scope == "mobile" {
		return nil, ErrMobileOnlyPairingCode
	}
	if scope != "" && scope != "runtime" {
		return nil, ErrInvalidPairingCode
	}

	endpoint := strings.TrimSpace(offer.Endpoint)
	deviceToken := strings.TrimSpace(offer.DeviceToken)
	publicKeyB64 := strings.TrimSpace(offer.PublicKeyB64)
	if endpoint == "" || deviceToken == "" || publicKeyB64 == "" {
		return nil, ErrInvalidPairingCode
	}

	return &ParsedPairingCode{
		Code:          trimmed,
		Endpoint:      endpoint,
		SuggestedName: extractSuggestedName(endpoint),
	}, nil
}

func extractPairingToken(trimmed string) (string, error) {
	if strings.HasPrefix(strings.ToLower(trimmed), "orca://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", ErrInvalidPairingCode
		}
		if !strings.EqualFold(u.Host, "pair") || (u.Path != "" && u.Path != "/") {
			return "", ErrInvalidPairingCode
		}
		if code := strings.TrimSpace(u.Query().Get("code")); code != "" {
			return code, nil
		}
		if frag := strings.TrimSpace(u.Fragment); frag != "" {
			if strings.HasPrefix(frag, "code=") {
				frag = strings.TrimSpace(strings.TrimPrefix(frag, "code="))
			}
			if frag != "" {
				return frag, nil
			}
		}
		return "", ErrInvalidPairingCode
	}

	if strings.Contains(trimmed, "://") {
		return "", ErrInvalidPairingCode
	}
	return trimmed, nil
}

func decodePairingBase64(token string) ([]byte, error) {
	encodings := []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	}
	for _, enc := range encodings {
		if b, err := enc.DecodeString(token); err == nil && len(b) > 0 {
			return b, nil
		}
	}
	return nil, ErrInvalidPairingCode
}

func extractSuggestedName(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}

	var host string
	if strings.Contains(endpoint, "://") {
		u, err := url.Parse(endpoint)
		if err != nil {
			return ""
		}
		host = strings.TrimSpace(u.Hostname())
	} else if !strings.HasPrefix(endpoint, "/") {
		u, err := url.Parse("ws://" + endpoint)
		if err != nil {
			return ""
		}
		host = strings.TrimSpace(u.Hostname())
	}

	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}

	var b strings.Builder
	b.Grow(len(host))
	prevDash := false
	for i := 0; i < len(host); i++ {
		ch := host[i]
		allowed := (ch >= 'A' && ch <= 'Z') ||
			(ch >= 'a' && ch <= 'z') ||
			(ch >= '0' && ch <= '9') ||
			ch == '.' || ch == '_' || ch == '-'
		if !allowed {
			ch = '-'
		}
		if ch == '-' {
			if prevDash {
				continue
			}
			prevDash = true
		} else {
			prevDash = false
		}
		b.WriteByte(ch)
	}

	sanitized := strings.Trim(b.String(), "-.")
	lower := strings.ToLower(sanitized)
	if sanitized == "" || lower == "local" || lower == "localhost" {
		return ""
	}
	return sanitized
}
