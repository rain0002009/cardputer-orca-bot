package lanpairing

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wuji/cardputer-orca-bot/internal/orca"
)

const (
	// DefaultPort is the preferred LAN receiver port.
	DefaultPort = 18765

	// DefaultLifetime bounds how long the ephemeral receiver stays available.
	DefaultLifetime = 3 * time.Minute

	tokenLength = 4

	// tokenAlphabet omits visually ambiguous pairs including 0/O, 1/I/L,
	// 2/Z, 5/S, and 8/B.
	tokenAlphabet = "ACDEFHJKMNPRTUVWXY3479"
)

// ErrNoLANAddress indicates that no usable LAN IPv4 address was discovered and
// loopback fallback was not explicitly enabled.
var ErrNoLANAddress = errors.New("no usable LAN IPv4 address")

// Source describes the network address source shown by the UI.
type Source string

const (
	SourceLAN      Source = "LAN"
	SourceLoopback Source = "Loopback"
)

// EventType identifies an ordered receiver lifecycle update.
type EventType uint8

const (
	// EventReady carries the initial Snapshot after the listener is bound.
	EventReady EventType = iota
	// EventReceived is emitted at most once with a valid parsed receipt.
	EventReceived
	// EventFatal is emitted at most once for an unexpected listener failure.
	EventFatal
	// EventClosed is always the final event.
	EventClosed
)

// CloseReason explains why a receiver stopped.
type CloseReason string

const (
	CloseReasonReceived CloseReason = "received"
	CloseReasonTimeout  CloseReason = "timeout"
	CloseReasonCanceled CloseReason = "canceled"
	CloseReasonFailed   CloseReason = "failed"
	CloseReasonClosed   CloseReason = "closed"
)

// Snapshot is the stable UI-facing receiver state.
type Snapshot struct {
	URL      string
	Token    string
	Source   Source
	Lifetime time.Duration
	Deadline time.Time
}

// Remaining reports the non-negative lifetime remaining at now.
func (s Snapshot) Remaining(now time.Time) time.Duration {
	if s.Deadline.IsZero() {
		return 0
	}
	remaining := s.Deadline.Sub(now)
	if remaining < 0 {
		return 0
	}
	return remaining
}

// Receipt is the one-shot result of a valid Runtime Pairing Code submission.
// Name is the preferred display name: an explicit submission name when present,
// otherwise the parser's SuggestedName. ExplicitName lets UI code preserve a
// node name that the user already entered without treating a suggestion as an
// overwrite instruction.
type Receipt struct {
	PairingCode  *orca.ParsedPairingCode
	Name         string
	ExplicitName bool
}

// Event is emitted in lifecycle order: EventReady, then either EventReceived or
// EventFatal when applicable, then exactly one EventClosed.
type Event struct {
	Type     EventType
	Snapshot Snapshot
	Receipt  *Receipt
	Err      error
	Reason   CloseReason
}

// AddressResolver supplies the advertised IPv4 address and source. It is an
// engine test seam; UI callers normally leave it nil.
type AddressResolver func() (netip.Addr, Source, error)

// Options configures an ephemeral receiver.
type Options struct {
	// Lifetime defaults to DefaultLifetime.
	Lifetime time.Duration

	// Port is the preferred TCP port. Zero selects DefaultPort. If binding the
	// preferred port fails, the receiver falls back to an ephemeral port.
	Port int

	// AllowLoopback permits 127.0.0.1 for local desktop development when no LAN
	// IPv4 address is available. Linux defaults to requiring a LAN address;
	// other desktop platforms permit loopback fallback by default.
	AllowLoopback bool

	// ResolveAddress overrides normal interface discovery.
	ResolveAddress AddressResolver
}

// Receiver is an ephemeral LAN HTTP pairing receiver.
type Receiver struct {
	events   chan Event
	done     chan struct{}
	snapshot Snapshot

	listener net.Listener
	server   *http.Server

	closeRequest chan struct{}
	closeOnce    sync.Once
	acceptOnce   sync.Once

	mu          sync.Mutex
	closeReason CloseReason
	closeErr    error
}

// Start binds the listener and begins its bounded lifetime. The returned
// Receiver is ready for HTTP requests before Start returns.
func Start(ctx context.Context, opts Options) (*Receiver, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	lifetime := opts.Lifetime
	if lifetime == 0 {
		lifetime = DefaultLifetime
	}
	if lifetime < 0 {
		return nil, errors.New("receiver lifetime must be positive")
	}

	port := opts.Port
	if port == 0 {
		port = DefaultPort
	}
	if port < 0 || port > 65535 {
		return nil, errors.New("receiver port must be between 0 and 65535")
	}

	resolve := opts.ResolveAddress
	if resolve == nil {
		resolve = func() (netip.Addr, Source, error) {
			return discoverReceiverAddress(opts.AllowLoopback)
		}
	}
	address, source, err := resolve()
	if err != nil {
		return nil, err
	}
	if address.Zone() != "" || !address.Is4() || address.IsUnspecified() || address.IsMulticast() {
		return nil, fmt.Errorf("receiver address %q is not a usable IPv4 address", address)
	}
	switch source {
	case SourceLAN:
		if !isUsableLANIPv4(address) {
			return nil, fmt.Errorf("receiver LAN address %q is not a private RFC1918 IPv4 address", address)
		}
	case SourceLoopback:
		if !address.IsLoopback() {
			return nil, fmt.Errorf("receiver loopback address %q is not a loopback IPv4 address", address)
		}
	default:
		return nil, fmt.Errorf("unsupported receiver source %q", source)
	}

	token, err := newToken()
	if err != nil {
		return nil, fmt.Errorf("generate receiver token: %w", err)
	}

	listener, boundPort, err := listenPreferred(address, port)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	snapshot := Snapshot{
		URL:      "http://" + net.JoinHostPort(address.String(), strconv.Itoa(boundPort)) + "/" + token,
		Token:    token,
		Source:   source,
		Lifetime: lifetime,
		Deadline: now.Add(lifetime),
	}

	r := &Receiver{
		events:       make(chan Event, 4),
		done:         make(chan struct{}),
		snapshot:     snapshot,
		listener:     listener,
		closeRequest: make(chan struct{}),
	}
	r.server = &http.Server{
		Handler:           r.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	r.emit(Event{Type: EventReady, Snapshot: snapshot})
	go r.run(ctx)
	return r, nil
}

// State returns the stable URL/token/source/lifetime snapshot.
func (r *Receiver) State() Snapshot {
	return r.snapshot
}

// Events returns the ordered lifecycle event stream.
func (r *Receiver) Events() <-chan Event {
	return r.events
}

// Done closes after the final EventClosed has been queued.
func (r *Receiver) Done() <-chan struct{} {
	return r.done
}

// Close requests immediate closure. It is idempotent and waits until the
// listener has stopped and the final closure event is queued.
func (r *Receiver) Close() error {
	r.requestClose(CloseReasonClosed, nil)
	<-r.done
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeErr
}

func (r *Receiver) run(ctx context.Context) {
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- r.server.Serve(r.listener)
	}()

	timer := time.NewTimer(time.Until(r.snapshot.Deadline))
	defer timer.Stop()

	var reason CloseReason
	var fatalErr error

	select {
	case <-r.closeRequest:
		reason, fatalErr = r.requestedClose()
	case <-timer.C:
		reason = CloseReasonTimeout
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = CloseReasonTimeout
		} else {
			reason = CloseReasonCanceled
		}
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			reason = CloseReasonFailed
			fatalErr = err
		} else {
			reason = CloseReasonClosed
		}
	}

	if fatalErr != nil {
		r.emit(Event{Type: EventFatal, Snapshot: r.snapshot, Err: fatalErr, Reason: reason})
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	err := r.server.Shutdown(shutdownCtx)
	cancel()
	if err != nil {
		_ = r.server.Close()
	}

	select {
	case <-serveErr:
	case <-time.After(100 * time.Millisecond):
	}

	r.mu.Lock()
	r.closeReason = reason
	r.closeErr = fatalErr
	r.mu.Unlock()

	r.emit(Event{Type: EventClosed, Snapshot: r.snapshot, Err: fatalErr, Reason: reason})
	close(r.done)
}

func (r *Receiver) requestClose(reason CloseReason, err error) {
	select {
	case <-r.done:
		return
	default:
	}

	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closeReason = reason
		r.closeErr = err
		r.mu.Unlock()
		close(r.closeRequest)
	})
}

func (r *Receiver) requestedClose() (CloseReason, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closeReason, r.closeErr
}

func (r *Receiver) emit(event Event) {
	r.events <- event
}

func (r *Receiver) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", r.handleHTTP)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'")
		mux.ServeHTTP(w, req)
	})
}

func (r *Receiver) handleHTTP(w http.ResponseWriter, req *http.Request) {
	if req.URL.EscapedPath() != "/"+r.snapshot.Token {
		http.NotFound(w, req)
		return
	}

	switch req.Method {
	case http.MethodGet:
		query := req.URL.Query()
		if !query.Has("code") {
			r.writePairingForm(w)
			return
		}
		r.acceptSubmission(w, query)
	case http.MethodPost:
		if err := req.ParseForm(); err != nil {
			http.Error(w, "invalid form submission", http.StatusBadRequest)
			return
		}
		r.acceptSubmission(w, req.PostForm)
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (r *Receiver) acceptSubmission(w http.ResponseWriter, values url.Values) {
	parsed, err := orca.ParseRuntimePairingCode(values.Get("code"))
	if err != nil {
		message := "invalid pairing code"
		if errors.Is(err, orca.ErrMobileOnlyPairingCode) {
			message = "mobile-only pairing code is not supported"
		}
		http.Error(w, message, http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(values.Get("name"))
	explicitName := name != ""
	if !explicitName {
		name = parsed.SuggestedName
	}

	receipt := &Receipt{
		PairingCode:  parsed,
		Name:         name,
		ExplicitName: explicitName,
	}

	accepted := false
	r.acceptOnce.Do(func() {
		accepted = true
		r.emit(Event{Type: EventReceived, Snapshot: r.snapshot, Receipt: receipt})
	})
	if !accepted {
		http.Error(w, "pairing already received", http.StatusGone)
		return
	}

	// Stop new accepts immediately. Graceful shutdown lets this active handler
	// finish its small success response; acceptOnce suppresses stale receipts.
	r.requestClose(CloseReasonReceived, nil)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, receivedDocument)
}

func discoverReceiverAddress(allowLoopback bool) (netip.Addr, Source, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return netip.Addr{}, "", fmt.Errorf("discover network interfaces: %w", err)
	}

	var addresses []netip.Addr
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			parsed, ok := parseInterfaceAddr(addr)
			if ok {
				addresses = append(addresses, parsed)
			}
		}
	}

	return selectReceiverAddress(addresses, loopbackFallbackAllowed(allowLoopback))
}

func parseInterfaceAddr(addr net.Addr) (netip.Addr, bool) {
	var text string
	switch value := addr.(type) {
	case *net.IPNet:
		text = value.IP.String()
	case *net.IPAddr:
		text = value.IP.String()
	default:
		text = addr.String()
		if slash := strings.IndexByte(text, '/'); slash >= 0 {
			text = text[:slash]
		}
	}
	parsed, err := netip.ParseAddr(text)
	if err != nil {
		return netip.Addr{}, false
	}
	parsed = parsed.Unmap()
	return parsed, parsed.Is4()
}

func loopbackFallbackAllowed(explicit bool) bool {
	return explicit || runtime.GOOS != "linux"
}

func selectReceiverAddress(addresses []netip.Addr, allowLoopback bool) (netip.Addr, Source, error) {
	for _, address := range addresses {
		if isUsableLANIPv4(address) {
			return address, SourceLAN, nil
		}
	}
	if allowLoopback {
		return netip.MustParseAddr("127.0.0.1"), SourceLoopback, nil
	}
	return netip.Addr{}, "", ErrNoLANAddress
}

func isUsableLANIPv4(address netip.Addr) bool {
	return address.IsValid() &&
		address.Is4() &&
		address.IsPrivate() &&
		!address.IsUnspecified() &&
		!address.IsMulticast()
}

func listenPreferred(address netip.Addr, preferredPort int) (net.Listener, int, error) {
	host := address.String()
	listener, err := net.Listen("tcp4", net.JoinHostPort(host, strconv.Itoa(preferredPort)))
	if err == nil {
		return listener, listener.Addr().(*net.TCPAddr).Port, nil
	}
	if preferredPort == 0 {
		return nil, 0, fmt.Errorf("listen for pairing receiver: %w", err)
	}

	fallback, fallbackErr := net.Listen("tcp4", net.JoinHostPort(host, "0"))
	if fallbackErr != nil {
		return nil, 0, fmt.Errorf("listen on preferred port %d: %v; ephemeral fallback: %w", preferredPort, err, fallbackErr)
	}
	return fallback, fallback.Addr().(*net.TCPAddr).Port, nil
}

func newToken() (string, error) {
	max := big.NewInt(int64(len(tokenAlphabet)))
	token := make([]byte, tokenLength)
	for i := range token {
		index, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		token[i] = tokenAlphabet[index.Int64()]
	}
	return string(token), nil
}

func (r *Receiver) writePairingForm(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, strings.Replace(formDocument, "{{token}}", html.EscapeString(r.snapshot.Token), 1))
}

const formDocument = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>CardputerZero Pairing</title>
<style>body{font-family:sans-serif;max-width:42rem;margin:2rem auto;padding:0 1rem}label{display:block;margin:1rem 0}textarea,input{box-sizing:border-box;width:100%;font:inherit;padding:.5rem}button{font:inherit;padding:.5rem 1rem}</style>
</head>
<body>
<h1>CardputerZero Pairing</h1>
<p>Paste a Runtime Pairing Code. The receiver closes after one valid submission.</p>
<form method="post" action="/{{token}}">
<label>Runtime Pairing Code<textarea name="code" rows="7" required autofocus></textarea></label>
<label>Node name (optional)<input name="name" autocomplete="off"></label>
<button type="submit">Submit pairing code</button>
</form>
</body>
</html>
`

const receivedDocument = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Pairing received</title></head>
<body><h1>Pairing code received</h1><p>Return to CardputerZero to confirm the pairing.</p></body>
</html>
`
