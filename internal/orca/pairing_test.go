package orca

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"
)

func encodeOffer(t *testing.T, payload map[string]any, enc *base64.Encoding) string {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal offer: %v", err)
	}
	return enc.EncodeToString(raw)
}

func TestParseRuntimePairingCode_ValidForms(t *testing.T) {
	baseOffer := map[string]any{
		"v":            2,
		"endpoint":     "ws://192.168.1.10:12345",
		"deviceToken":  "tok-abc-123",
		"publicKeyB64": "cHVibGljLWtleQ==",
	}
	runtimeOffer := map[string]any{
		"v":            2,
		"endpoint":     "wss://dev.example.com:443/ws",
		"deviceToken":  "tok-xyz-789",
		"publicKeyB64": "cHVibGljLWtleQ==",
		"scope":        "runtime",
	}

	queryCode := "orca://pair?code=" + encodeOffer(t, baseOffer, base64.RawURLEncoding)
	fragCode := "orca://pair#" + encodeOffer(t, runtimeOffer, base64.RawURLEncoding)
	bareURLCode := encodeOffer(t, runtimeOffer, base64.RawURLEncoding)
	bareStdCode := encodeOffer(t, baseOffer, base64.StdEncoding)

	tests := []struct {
		name              string
		raw               string
		wantCode          string
		wantEndpoint      string
		wantSuggestedName string
	}{
		{
			name:              "orca query code without explicit scope",
			raw:               "  " + queryCode + "\n",
			wantCode:          queryCode,
			wantEndpoint:      "ws://192.168.1.10:12345",
			wantSuggestedName: "192.168.1.10",
		},
		{
			name:              "orca fragment code with runtime scope",
			raw:               fragCode,
			wantCode:          fragCode,
			wantEndpoint:      "wss://dev.example.com:443/ws",
			wantSuggestedName: "dev.example.com",
		},
		{
			name:              "bare base64url offer",
			raw:               bareURLCode,
			wantCode:          bareURLCode,
			wantEndpoint:      "wss://dev.example.com:443/ws",
			wantSuggestedName: "dev.example.com",
		},
		{
			name:              "bare standard base64 offer with padding",
			raw:               bareStdCode,
			wantCode:          bareStdCode,
			wantEndpoint:      "ws://192.168.1.10:12345",
			wantSuggestedName: "192.168.1.10",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRuntimePairingCode(tc.raw)
			if err != nil {
				t.Fatalf("ParseRuntimePairingCode returned unexpected error: %v", err)
			}
			if got.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", got.Code, tc.wantCode)
			}
			if got.Endpoint != tc.wantEndpoint {
				t.Errorf("Endpoint = %q, want %q", got.Endpoint, tc.wantEndpoint)
			}
			if got.SuggestedName != tc.wantSuggestedName {
				t.Errorf("SuggestedName = %q, want %q", got.SuggestedName, tc.wantSuggestedName)
			}
		})
	}
}

func TestParseRuntimePairingCode_SuggestedNameExtraction(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     string
	}{
		{name: "ipv4 with port", endpoint: "ws://192.168.1.10:12345", want: "192.168.1.10"},
		{name: "hostname with port and path", endpoint: "wss://dev.example.com:443/ws", want: "dev.example.com"},
		{name: "ipv6 with scheme and port", endpoint: "wss://[fd00::1]:8443/ws", want: "fd00-1"},
		{name: "bare ipv6 with port", endpoint: "[fd00::1]:8443", want: "fd00-1"},
		{name: "ipv6 with zone id and scheme", endpoint: "wss://[fe80::1%25eth0]:8443/ws", want: "fe80-1"},
		{name: "bare ipv6 with zone id", endpoint: "[fe80::1%25eth0]:8443", want: "fe80-1"},
		{name: "leading and trailing dashes trimmed", endpoint: "ws://-my--box-:8080/ws", want: "my-box"},
		{name: "leading and trailing dots trimmed", endpoint: "ws://..node.01..:8080", want: "node.01"},
		{name: "only dashes rejected", endpoint: "ws://---:8080", want: ""},
		{name: "dotted reserved local rejected", endpoint: "ws://.local.:8080", want: ""},
		{name: "reserved local host", endpoint: "ws://local:8080", want: ""},
		{name: "reserved LOCAL case-insensitive", endpoint: "ws://LOCAL:8080", want: ""},
		{name: "reserved localhost", endpoint: "ws://localhost:8080/ws", want: ""},
		{name: "missing host in url", endpoint: "ws:///ws", want: ""},
		{name: "path only fallback", endpoint: "/unix/socket", want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			offer := map[string]any{
				"v":            2,
				"endpoint":     tc.endpoint,
				"deviceToken":  "tok-1",
				"publicKeyB64": "a2V5",
				"scope":        "runtime",
			}
			code := "orca://pair?code=" + encodeOffer(t, offer, base64.RawURLEncoding)
			got, err := ParseRuntimePairingCode(code)
			if err != nil {
				t.Fatalf("ParseRuntimePairingCode error: %v", err)
			}
			if got.SuggestedName != tc.want {
				t.Errorf("SuggestedName = %q, want %q", got.SuggestedName, tc.want)
			}
		})
	}
}

func TestParseRuntimePairingCode_MobileOnlyRejected(t *testing.T) {
	offer := map[string]any{
		"v":            2,
		"endpoint":     "wss://relay.orca.example/ws",
		"deviceToken":  "tok-mobile",
		"publicKeyB64": "a2V5",
		"scope":        "mobile",
	}
	for _, raw := range []string{
		"orca://pair?code=" + encodeOffer(t, offer, base64.RawURLEncoding),
		"orca://pair#" + encodeOffer(t, offer, base64.RawURLEncoding),
		encodeOffer(t, offer, base64.RawURLEncoding),
	} {
		got, err := ParseRuntimePairingCode(raw)
		if !errors.Is(err, ErrMobileOnlyPairingCode) {
			t.Errorf("ParseRuntimePairingCode(%q) err = %v, want ErrMobileOnlyPairingCode", raw, err)
		}
		if got != nil {
			t.Errorf("expected nil result on mobile-scoped offer, got %+v", got)
		}
	}
}

func TestParseRuntimePairingCode_InvalidPayloads(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "empty", raw: ""},
		{name: "whitespace only", raw: "   \t\n "},
		{name: "http url", raw: "https://example.com/pair?code=abc"},
		{name: "wifi qr", raw: "WIFI:T:WPA;S:MyNet;P:secret;;"},
		{name: "wrong orca host", raw: "orca://other?code=abc"},
		{name: "empty orca query", raw: "orca://pair?code="},
		{name: "empty orca fragment", raw: "orca://pair#"},
		{name: "invalid base64", raw: "orca://pair?code=%%%not-base64%%%"},
		{name: "valid base64 non-json", raw: "orca://pair?code=" + base64.RawURLEncoding.EncodeToString([]byte("hello world"))},
		{
			name: "wrong version v=1",
			raw: "orca://pair?code=" + encodeOffer(t, map[string]any{
				"v":            1,
				"endpoint":     "ws://192.168.1.10:12345",
				"deviceToken":  "tok",
				"publicKeyB64": "a2V5",
			}, base64.RawURLEncoding),
		},
		{
			name: "unknown scope",
			raw: "orca://pair?code=" + encodeOffer(t, map[string]any{
				"v":            2,
				"endpoint":     "ws://192.168.1.10:12345",
				"deviceToken":  "tok",
				"publicKeyB64": "a2V5",
				"scope":        "desktop",
			}, base64.RawURLEncoding),
		},
		{
			name: "missing endpoint",
			raw: "orca://pair?code=" + encodeOffer(t, map[string]any{
				"v":            2,
				"deviceToken":  "tok",
				"publicKeyB64": "a2V5",
			}, base64.RawURLEncoding),
		},
		{
			name: "missing deviceToken",
			raw: "orca://pair?code=" + encodeOffer(t, map[string]any{
				"v":            2,
				"endpoint":     "ws://192.168.1.10:12345",
				"publicKeyB64": "a2V5",
			}, base64.RawURLEncoding),
		},
		{
			name: "missing publicKeyB64",
			raw: "orca://pair?code=" + encodeOffer(t, map[string]any{
				"v":           2,
				"endpoint":    "ws://192.168.1.10:12345",
				"deviceToken": "tok",
			}, base64.RawURLEncoding),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRuntimePairingCode(tc.raw)
			if !errors.Is(err, ErrInvalidPairingCode) {
				t.Errorf("ParseRuntimePairingCode(%q) err = %v, want ErrInvalidPairingCode", tc.raw, err)
			}
			if got != nil {
				t.Errorf("expected nil result on invalid pairing code, got %+v", got)
			}
		})
	}
}
