package lanpairing

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func testPairingCode(t *testing.T, scope, endpoint string) string {
	t.Helper()
	payload := map[string]any{
		"v":            2,
		"endpoint":     endpoint,
		"deviceToken":  "test-device-token",
		"publicKeyB64": "cHVibGljLWtleQ==",
	}
	if scope != "" {
		payload["scope"] = scope
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal test pairing offer: %v", err)
	}
	return "orca://pair?code=" + base64.RawURLEncoding.EncodeToString(raw)
}

func startLoopbackReceiver(t *testing.T, opts Options) *Receiver {
	t.Helper()
	opts.ResolveAddress = func() (netip.Addr, Source, error) {
		return netip.MustParseAddr("127.0.0.1"), SourceLoopback, nil
	}
	receiver, err := Start(context.Background(), opts)
	if err != nil {
		t.Fatalf("Start receiver: %v", err)
	}
	t.Cleanup(func() {
		_ = receiver.Close()
	})
	return receiver
}

func receiverEvent(t *testing.T, receiver *Receiver) Event {
	t.Helper()
	select {
	case event := <-receiver.Events():
		return event
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for receiver event")
		return Event{}
	}
}

func expectClosed(t *testing.T, receiver *Receiver, reason CloseReason) Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case event := <-receiver.Events():
			if event.Type == EventClosed {
				if event.Reason != reason {
					t.Fatalf("close reason = %q, want %q", event.Reason, reason)
				}
				return event
			}
		case <-deadline:
			t.Fatalf("timed out waiting for close reason %q", reason)
		}
	}
}

func requestReceiver(t *testing.T, client *http.Client, method, target, contentType, body string) (*http.Response, string) {
	t.Helper()
	request, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return response, string(responseBody)
}

func TestReceiverDefaultsAndOneTimeTokenPolicy(t *testing.T) {
	if DefaultPort != 18765 {
		t.Fatalf("DefaultPort = %d, want 18765", DefaultPort)
	}
	if DefaultLifetime != 3*time.Minute {
		t.Fatalf("DefaultLifetime = %v, want 3m", DefaultLifetime)
	}

	for i := 0; i < 100; i++ {
		token, err := newToken()
		if err != nil {
			t.Fatalf("newToken: %v", err)
		}
		if len(token) != tokenLength {
			t.Fatalf("token %q length = %d, want %d", token, len(token), tokenLength)
		}
		for _, character := range token {
			if !strings.ContainsRune(tokenAlphabet, character) {
				t.Fatalf("token %q contains %q outside the unambiguous alphabet", token, character)
			}
			if strings.ContainsRune("0O1IL2Z5S8B", character) {
				t.Fatalf("token %q contains ambiguous character %q", token, character)
			}
		}
	}
}
func TestReceiverDirectQueryParsesAndPrefersExplicitName(t *testing.T) {
	receiver := startLoopbackReceiver(t, Options{})
	if event := receiverEvent(t, receiver); event.Type != EventReady {
		t.Fatalf("first event type = %v, want EventReady", event.Type)
	}

	code := testPairingCode(t, "runtime", "ws://suggested.example.test:7777")
	query := url.Values{}
	query.Set("code", code)
	query.Set("name", "explicit-pc")
	target := receiver.State().URL + "?" + query.Encode()

	client := &http.Client{Timeout: 2 * time.Second}
	response, body := requestReceiver(t, client, http.MethodGet, target, "", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", response.StatusCode, http.StatusOK, body)
	}

	event := receiverEvent(t, receiver)
	if event.Type != EventReceived {
		t.Fatalf("event type = %v, want EventReceived", event.Type)
	}
	if event.Receipt == nil || event.Receipt.PairingCode == nil {
		t.Fatalf("received event did not include a parsed pairing code: %+v", event.Receipt)
	}
	if event.Receipt.PairingCode.Code != strings.TrimSpace(code) {
		t.Errorf("parsed Code = %q, want %q", event.Receipt.PairingCode.Code, strings.TrimSpace(code))
	}
	if event.Receipt.Name != "explicit-pc" {
		t.Errorf("Name = %q, want explicit-pc", event.Receipt.Name)
	}
	if !event.Receipt.ExplicitName {
		t.Error("ExplicitName = false, want true")
	}
	expectClosed(t, receiver, CloseReasonReceived)
}

func TestReceiverPOSTUsesSuggestedNameAndMinimalGETForm(t *testing.T) {
	receiver := startLoopbackReceiver(t, Options{})
	if event := receiverEvent(t, receiver); event.Type != EventReady {
		t.Fatalf("first event type = %v, want EventReady", event.Type)
	}
	client := &http.Client{Timeout: 2 * time.Second}

	response, body := requestReceiver(t, client, http.MethodGet, receiver.State().URL, "", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("GET form status = %d, want %d; body: %s", response.StatusCode, http.StatusOK, body)
	}
	for _, want := range []string{
		`method="post"`,
		`action="/` + receiver.State().Token + `"`,
		`name="code"`,
		`name="name"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("GET form does not contain %q; body: %s", want, body)
		}
	}

	code := testPairingCode(t, "", "wss://suggested-name.example.test:8443/ws")
	form := url.Values{}
	form.Set("code", code)
	response, body = requestReceiver(
		t,
		client,
		http.MethodPost,
		receiver.State().URL,
		"application/x-www-form-urlencoded",
		form.Encode(),
	)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("POST status = %d, want %d; body: %s", response.StatusCode, http.StatusOK, body)
	}

	event := receiverEvent(t, receiver)
	if event.Type != EventReceived || event.Receipt == nil {
		t.Fatalf("received event = %+v, want EventReceived with receipt", event)
	}
	if event.Receipt.Name != "suggested-name.example.test" {
		t.Errorf("Name = %q, want suggested-name.example.test", event.Receipt.Name)
	}
	if event.Receipt.ExplicitName {
		t.Error("ExplicitName = true, want false")
	}
	expectClosed(t, receiver, CloseReasonReceived)
}

func TestReceiverRejectsParserErrorsWithoutClosing(t *testing.T) {
	receiver := startLoopbackReceiver(t, Options{})
	if event := receiverEvent(t, receiver); event.Type != EventReady {
		t.Fatalf("first event type = %v, want EventReady", event.Type)
	}
	client := &http.Client{Timeout: 2 * time.Second}

	invalidForm := url.Values{"code": {"not-a-pairing-code"}}
	response, body := requestReceiver(
		t,
		client,
		http.MethodPost,
		receiver.State().URL,
		"application/x-www-form-urlencoded",
		invalidForm.Encode(),
	)
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(body, "invalid pairing code") {
		t.Fatalf("invalid response = %d %q, want 400 invalid pairing code", response.StatusCode, body)
	}

	mobileCode := testPairingCode(t, "mobile", "wss://relay.example.test/ws")
	mobileForm := url.Values{"code": {mobileCode}}
	response, body = requestReceiver(
		t,
		client,
		http.MethodPost,
		receiver.State().URL,
		"application/x-www-form-urlencoded",
		mobileForm.Encode(),
	)
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(body, "mobile-only") {
		t.Fatalf("mobile response = %d %q, want 400 mobile-only error", response.StatusCode, body)
	}

	select {
	case event := <-receiver.Events():
		t.Fatalf("unexpected event after rejected submissions: %+v", event)
	default:
	}

	response, _ = requestReceiver(t, client, http.MethodGet, receiver.State().URL, "", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("receiver closed after parser rejection: status = %d", response.StatusCode)
	}

	validForm := url.Values{"code": {testPairingCode(t, "runtime", "ws://retry.example.test:1234")}}
	response, body = requestReceiver(
		t,
		client,
		http.MethodPost,
		receiver.State().URL,
		"application/x-www-form-urlencoded",
		validForm.Encode(),
	)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("valid retry status = %d, want 200; body: %s", response.StatusCode, body)
	}
	expectClosed(t, receiver, CloseReasonReceived)
}

func TestReceiverRejectsWrongTokenAndPath(t *testing.T) {
	receiver := startLoopbackReceiver(t, Options{})
	if event := receiverEvent(t, receiver); event.Type != EventReady {
		t.Fatalf("first event type = %v, want EventReady", event.Type)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	code := testPairingCode(t, "runtime", "ws://token.example.test:1234")
	form := url.Values{"code": {code}}.Encode()

	wrongToken := strings.Replace(receiver.State().URL, receiver.State().Token, "ZZZZ", 1)
	trailingSlash := receiver.State().URL + "/"

	for _, target := range []string{wrongToken, trailingSlash} {
		response, _ := requestReceiver(t, client, http.MethodGet, target, "", "")
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", target, response.StatusCode)
		}
		response, _ = requestReceiver(
			t,
			client,
			http.MethodPost,
			target,
			"application/x-www-form-urlencoded",
			form,
		)
		if response.StatusCode != http.StatusNotFound {
			t.Errorf("POST %s status = %d, want 404", target, response.StatusCode)
		}
	}

	response, _ := requestReceiver(t, client, http.MethodGet, receiver.State().URL, "", "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("valid token status = %d, want 200", response.StatusCode)
	}
}

func TestReceiverAcceptsOnlyOneSubmissionAndSuppressesStaleReceipts(t *testing.T) {
	receiver := startLoopbackReceiver(t, Options{})
	if event := receiverEvent(t, receiver); event.Type != EventReady {
		t.Fatalf("first event type = %v, want EventReady", event.Type)
	}

	const submissions = 12
	form := url.Values{
		"code": {testPairingCode(t, "runtime", "ws://one-shot.example.test:1234")},
		"name": {"one-shot-pc"},
	}.Encode()
	start := make(chan struct{})
	results := make(chan int, submissions)
	var wg sync.WaitGroup
	for i := 0; i < submissions; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			request, err := http.NewRequest(
				http.MethodPost,
				receiver.State().URL,
				strings.NewReader(form),
			)
			if err != nil {
				results <- 0
				return
			}
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			response, err := (&http.Client{Timeout: 2 * time.Second}).Do(request)
			if err != nil {
				results <- 0
				return
			}
			defer response.Body.Close()
			_, _ = io.Copy(io.Discard, response.Body)
			results <- response.StatusCode
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	okCount := 0
	for status := range results {
		if status == http.StatusOK {
			okCount++
		}
	}
	if okCount != 1 {
		t.Fatalf("successful submissions = %d, want exactly 1", okCount)
	}

	receiptCount := 0
	for {
		event := receiverEvent(t, receiver)
		switch event.Type {
		case EventReceived:
			receiptCount++
			if event.Receipt == nil || event.Receipt.Name != "one-shot-pc" {
				t.Fatalf("one-shot receipt = %+v", event.Receipt)
			}
		case EventClosed:
			if event.Reason != CloseReasonReceived {
				t.Fatalf("close reason = %q, want %q", event.Reason, CloseReasonReceived)
			}
			if receiptCount != 1 {
				t.Fatalf("receipt events = %d, want 1", receiptCount)
			}
			return
		}
	}
}

func TestReceiverCancellationAndLifetimeTimeout(t *testing.T) {
	t.Run("context cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		receiver, err := Start(ctx, Options{
			ResolveAddress: func() (netip.Addr, Source, error) {
				return netip.MustParseAddr("127.0.0.1"), SourceLoopback, nil
			},
		})
		if err != nil {
			t.Fatalf("Start receiver: %v", err)
		}
		defer receiver.Close()

		if event := receiverEvent(t, receiver); event.Type != EventReady {
			t.Fatalf("first event type = %v, want EventReady", event.Type)
		}
		cancel()
		expectClosed(t, receiver, CloseReasonCanceled)
	})

	t.Run("three minute lifetime is bounded by configured deadline", func(t *testing.T) {
		receiver := startLoopbackReceiver(t, Options{Lifetime: 30 * time.Millisecond})
		ready := receiverEvent(t, receiver)
		if ready.Type != EventReady {
			t.Fatalf("first event type = %v, want EventReady", ready.Type)
		}
		if ready.Snapshot.Lifetime != 30*time.Millisecond {
			t.Fatalf("Lifetime = %v, want 30ms", ready.Snapshot.Lifetime)
		}
		if ready.Snapshot.Remaining(time.Now()) <= 0 {
			t.Fatal("Remaining unexpectedly exhausted before timeout")
		}
		expectClosed(t, receiver, CloseReasonTimeout)
	})
}

func assertBoundToLoopback(t *testing.T, receiver *Receiver) int {
	t.Helper()
	address, ok := receiver.listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address type = %T, want *net.TCPAddr", receiver.listener.Addr())
	}
	if !address.IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("listener IP = %s, want exact 127.0.0.1 binding", address.IP)
	}
	parsedURL, err := url.Parse(receiver.State().URL)
	if err != nil {
		t.Fatalf("parse receiver URL: %v", err)
	}
	if parsedURL.Hostname() != "127.0.0.1" {
		t.Fatalf("advertised host = %q, want 127.0.0.1", parsedURL.Hostname())
	}
	return address.Port
}

func TestReceiverBindsExactResolvedAddress(t *testing.T) {
	receiver := startLoopbackReceiver(t, Options{Port: DefaultPort})
	assertBoundToLoopback(t, receiver)
}

func TestReceiverFallsBackToEphemeralPortOnSameExactAddress(t *testing.T) {
	blocker, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("occupy preferred loopback port: %v", err)
	}
	defer blocker.Close()
	busyPort := blocker.Addr().(*net.TCPAddr).Port

	receiver := startLoopbackReceiver(t, Options{Port: busyPort})
	boundPort := assertBoundToLoopback(t, receiver)
	if boundPort == busyPort || boundPort == 0 {
		t.Fatalf("bound port = %d, want ephemeral port different from busy port %d", boundPort, busyPort)
	}
}

func TestReceiverRejectsPublicAndVPNLikeAddresses(t *testing.T) {
	for _, text := range []string{
		"8.8.8.8",
		"203.0.113.20",
		"100.64.10.20",
		"198.18.0.20",
	} {
		address := netip.MustParseAddr(text)
		_, _, err := selectReceiverAddress([]netip.Addr{address}, false)
		if !errors.Is(err, ErrNoLANAddress) {
			t.Fatalf("selectReceiverAddress(%s) error = %v, want ErrNoLANAddress", address, err)
		}

		_, err = Start(context.Background(), Options{
			ResolveAddress: func() (netip.Addr, Source, error) {
				return address, SourceLAN, nil
			},
		})
		if err == nil || !strings.Contains(err.Error(), "private RFC1918") {
			t.Fatalf("Start(SourceLAN, %s) error = %v, want private RFC1918 rejection", address, err)
		}
	}

	_, err := Start(context.Background(), Options{
		ResolveAddress: func() (netip.Addr, Source, error) {
			return netip.MustParseAddr("10.0.0.8"), SourceLoopback, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "not a loopback IPv4 address") {
		t.Fatalf("Start(SourceLoopback, 10.0.0.8) error = %v, want source mismatch rejection", err)
	}
}

func TestReceiverLANAndLoopbackPolicy(t *testing.T) {
	addresses := []netip.Addr{
		netip.MustParseAddr("fe80::1"),
		netip.MustParseAddr("169.254.10.20"),
		netip.MustParseAddr("127.0.0.1"),
		netip.MustParseAddr("192.168.1.20"),
	}

	address, source, err := selectReceiverAddress(addresses, false)
	if err != nil {
		t.Fatalf("select LAN address: %v", err)
	}
	if address.String() != "192.168.1.20" || source != SourceLAN {
		t.Fatalf("selected %s (%s), want 192.168.1.20 (LAN)", address, source)
	}

	_, _, err = selectReceiverAddress([]netip.Addr{netip.MustParseAddr("127.0.0.1")}, false)
	if !errors.Is(err, ErrNoLANAddress) {
		t.Fatalf("strict loopback policy error = %v, want ErrNoLANAddress", err)
	}

	address, source, err = selectReceiverAddress([]netip.Addr{netip.MustParseAddr("127.0.0.1")}, true)
	if err != nil {
		t.Fatalf("select loopback fallback: %v", err)
	}
	if address.String() != "127.0.0.1" || source != SourceLoopback {
		t.Fatalf("selected %s (%s), want 127.0.0.1 (Loopback)", address, source)
	}

	wantPlatformFallback := runtime.GOOS != "linux"
	if got := loopbackFallbackAllowed(false); got != wantPlatformFallback {
		t.Fatalf("default loopback fallback on %s = %t, want %t", runtime.GOOS, got, wantPlatformFallback)
	}
	if !loopbackFallbackAllowed(true) {
		t.Fatal("explicit loopback fallback was not allowed")
	}
}

func TestReceiverEmitsFatalErrorAndClosure(t *testing.T) {
	receiver := startLoopbackReceiver(t, Options{})
	if event := receiverEvent(t, receiver); event.Type != EventReady {
		t.Fatalf("first event type = %v, want EventReady", event.Type)
	}

	if err := receiver.listener.Close(); err != nil {
		t.Fatalf("close receiver listener to simulate fatal Serve error: %v", err)
	}

	fatal := receiverEvent(t, receiver)
	if fatal.Type != EventFatal || fatal.Err == nil {
		t.Fatalf("fatal event = %+v, want EventFatal with error", fatal)
	}
	expectClosed(t, receiver, CloseReasonFailed)
}
