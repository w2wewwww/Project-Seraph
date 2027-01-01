package adminbridge

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const defaultBodyLimit = 8 << 20
const maxResponseBytes = 64 << 20

type Options struct {
	AdminToken   string
	LilypadBase  string
	HTML         []byte
	HTTPClient   *http.Client
	SessionTTL   time.Duration
	Now          func() time.Time
	MaxBodyBytes int64
	SDKHandler   http.Handler
	SaveEditor   *SaveEditorOptions
}

type Bridge struct {
	base                *url.URL
	adminToken          string
	adminHash           [32]byte
	html                []byte
	client              *http.Client
	ttl                 time.Duration
	now                 func() time.Time
	maxBody             int64
	mu                  sync.Mutex
	sessions            map[string]time.Time
	sdk                 http.Handler
	maintenanceRequests atomic.Uint64
	save                *saveEditor
}

type route struct{ method, path, upstream string }

var routes = []route{
	{"GET", "/api/pools", "/api/admin/lottery-shops"},
	{"POST", "/api/pool-override", "/api/admin/lottery-shops/override"},
	{"GET", "/api/packs", "/api/admin/shop-packs"},
	{"POST", "/api/pack-override", "/api/admin/shop-packs/override"},
	{"POST", "/api/pack-purchase", "/api/admin/shop-packs/purchase"},
	{"POST", "/api/admin/shop-packs/repair-items", "/api/admin/shop-packs/repair-items"},
	{"POST", "/api/admin/lottery/repair-payment", "/api/admin/lottery/repair-payment"},
	{"POST", "/api/admin/lottery/repair-paid-payment", "/api/admin/lottery/repair-paid-payment"},
	{"GET", "/api/events", "/api/admin/events"},
	{"POST", "/api/event-override", "/api/admin/events/override"},
	{"GET", "/api/exchanges", "/api/admin/exchange-shops"},
	{"POST", "/api/exchange-override", "/api/admin/exchange-shops/override"},
	{"GET", "/api/server-clock", "/api/admin/server-clock"},
	{"POST", "/api/server-clock", "/api/admin/server-clock"},
	{"GET", "/api/admin/gift/list", "/api/admin/gift/list"},
	{"GET", "/api/admin/gift/catalog", "/api/admin/gift/catalog"},
	{"POST", "/api/admin/gift/grant", "/api/admin/gift/grant"},
	{"POST", "/api/admin/gift/delete", "/api/admin/gift/delete"},
	{"GET", "/api/admin/save/state", "/api/admin/save/state"},
	{"POST", "/api/admin/save/modify", "/api/admin/save/modify"},
	{"GET", "/api/admin/subscription/products", "/api/admin/subscription/products"},
	{"POST", "/api/admin/subscription/purchase", "/api/admin/subscription/purchase"},
}

func New(options Options) (*Bridge, error) {
	base, err := url.Parse(options.LilypadBase)
	if err != nil || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, errors.New("upstream must be a loopback HTTP(S) origin")
	}
	ip := net.ParseIP(base.Hostname())
	if ip == nil || !ip.IsLoopback() || base.Port() == "" {
		return nil, errors.New("upstream must use an explicit loopback IP and port")
	}
	if len(options.AdminToken) < 16 || strings.ContainsAny(options.AdminToken, "\r\n") {
		return nil, errors.New("admin token must contain at least 16 characters")
	}
	client := &http.Client{Timeout: 15 * time.Second}
	if options.HTTPClient != nil {
		*client = *options.HTTPClient
	}
	// Never forward the upstream admin credential through a redirect.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if client.Timeout == 0 {
		client.Timeout = 15 * time.Second
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.SessionTTL <= 0 {
		options.SessionTTL = 8 * time.Hour
	}
	if options.MaxBodyBytes <= 0 {
		options.MaxBodyBytes = defaultBodyLimit
	}
	var editor *saveEditor
	if options.SaveEditor != nil {
		editor, err = newSaveEditor(*options.SaveEditor)
		if err != nil {
			return nil, err
		}
	}
	return &Bridge{base: base, adminToken: options.AdminToken, adminHash: sha256.Sum256([]byte(options.AdminToken)), html: append([]byte(nil), options.HTML...), client: client, ttl: options.SessionTTL, now: options.Now, maxBody: options.MaxBodyBytes, sessions: map[string]time.Time{}, sdk: options.SDKHandler, save: editor}, nil
}

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if !localHost(r.Host) || !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "local origin required"})
		return
	}
	if b.serveSaveSync(w, r) || b.serveSaveEditor(w, r) {
		return
	}
	if (strings.HasPrefix(r.URL.Path, "/v1.0/") || r.URL.Path == "/moderate/keywordlist") && b.sdk != nil {
		b.sdk.ServeHTTP(w, r)
		return
	}
	if r.URL.Path == maintenancePath && b.sdk != nil {
		if !requireMethod(w, r, "GET") {
			return
		}
		b.maintenanceRequests.Add(1)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(maintenanceWire)
		return
	}
	if r.Method == "GET" && (r.URL.Path == "/" || r.URL.Path == "/index.html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		_, _ = w.Write(b.html)
		return
	}
	switch r.URL.Path {
	case "/api/health":
		if !requireMethod(w, r, "GET") {
			return
		}
		b.health(w, r)
		return
	case "/api/client/server-clock":
		if !requireMethod(w, r, "GET") {
			return
		}
		b.clientClock(w, r)
		return
	case "/api/login":
		if !requireMethod(w, r, "POST") {
			return
		}
		b.login(w, r)
		return
	case "/api/logout":
		if !requireMethod(w, r, "POST") {
			return
		}
		b.mu.Lock()
		delete(b.sessions, r.Header.Get("X-Tool-Token"))
		b.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	pathKnown := false
	for _, candidate := range routes {
		if candidate.path != r.URL.Path {
			continue
		}
		pathKnown = true
		if candidate.method != r.Method {
			continue
		}
		if !b.authorized(r.Header.Get("X-Tool-Token")) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "not logged in"})
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, b.maxBody))
		if err != nil {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "request body too large"})
			return
		}
		status, response, err := b.upstream(r, candidate.method, candidate.upstream, r.URL.RawQuery, body, true)
		if err != nil {
			upstreamError(w)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write(response)
		return
	}
	status := http.StatusNotFound
	if pathKnown {
		status = http.StatusMethodNotAllowed
	}
	writeJSON(w, status, map[string]any{"ok": false, "error": "unsupported route or method"})
}

func localHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "http" && u.Host == r.Host && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "unsupported method"})
	return false
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func upstreamError(w http.ResponseWriter) {
	writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": "isolated Lilypad service unavailable or invalid response"})
}

func (b *Bridge) upstream(r *http.Request, method, path, query string, body []byte, admin bool) (int, []byte, error) {
	u := *b.base
	u.Path, u.RawQuery = path, query
	req, err := http.NewRequestWithContext(r.Context(), method, u.String(), bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	if admin {
		req.Header.Set("X-Admin-Token", b.adminToken)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := b.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		return 0, nil, errors.New("upstream redirect refused")
	}
	result, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(result) > maxResponseBytes {
		return 0, nil, errors.New("invalid upstream response size")
	}
	return response.StatusCode, result, nil
}

func (b *Bridge) login(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Token string `json:"token"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid login request"})
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "expected one login document"})
		return
	}
	hash := sha256.Sum256([]byte(input.Token))
	if subtle.ConstantTimeCompare(hash[:], b.adminHash[:]) != 1 {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "wrong admin token"})
		return
	}
	status, _, err := b.upstream(r, "GET", "/api/admin/lottery-shops", "", nil, true)
	if err != nil || status != http.StatusOK {
		upstreamError(w)
		return
	}
	token, err := b.issueSession()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "cannot issue local session"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
}

func (b *Bridge) cleanupLocked(now time.Time) {
	for token, expires := range b.sessions {
		if !now.Before(expires) {
			delete(b.sessions, token)
		}
	}
}

func (b *Bridge) issueSession() (string, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(entropy[:])
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cleanupLocked(b.now())
	if len(b.sessions) >= 1024 {
		return "", errors.New("session limit reached")
	}
	b.sessions[token] = b.now().Add(b.ttl)
	return token, nil
}

func (b *Bridge) authorized(token string) bool {
	if token == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	b.cleanupLocked(now)
	expires, exists := b.sessions[token]
	return exists && now.Before(expires)
}

func (b *Bridge) health(w http.ResponseWriter, r *http.Request) {
	status, body, err := b.upstream(r, "GET", "/readyz", "", nil, false)
	ready := err == nil && status == http.StatusOK && strings.TrimSpace(string(body)) == "ok"
	code := http.StatusOK
	if !ready {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{"ok": ready, "schemaVersion": 1, "bridgeReady": true, "lilypadReady": ready,
		"androidBootstrapMaintenanceRequests": b.maintenanceRequests.Load()})
}

// ClientClock exposes read-only samples without granting Android clients the
// administrator credential. Packet creation uses RealUnixMs; progression uses
// NowUnixMs. Queue/retry timestamps must remain unchanged after creation.
type ClientClock struct {
	OK            bool   `json:"ok"`
	SchemaVersion int    `json:"schemaVersion"`
	Mode          string `json:"mode"`
	NowUnix       int64  `json:"nowUnix"`
	NowUnixMs     int64  `json:"nowUnixMs"`
	RealUnix      int64  `json:"realUnix"`
	RealUnixMs    int64  `json:"realUnixMs"`
	OffsetSeconds int64  `json:"offsetSeconds"`
	Revision      uint64 `json:"revision"`
}

func (b *Bridge) clientClock(w http.ResponseWriter, r *http.Request) {
	status, body, err := b.upstream(r, "GET", "/api/admin/server-clock", "", nil, true)
	if err != nil || status != http.StatusOK {
		upstreamError(w)
		return
	}
	var clock ClientClock
	if err := json.Unmarshal(body, &clock); err != nil || !clock.OK || clock.SchemaVersion != 1 || clock.RealUnixMs <= 0 || clock.NowUnixMs <= 0 || (clock.Mode != "realtime" && clock.Mode != "adjusted") {
		upstreamError(w)
		return
	}
	clock.RealUnix = clock.RealUnixMs / 1000
	clock.NowUnix = clock.NowUnixMs / 1000
	writeJSON(w, http.StatusOK, clock)
}
