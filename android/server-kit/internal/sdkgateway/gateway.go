package sdkgateway

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const timestampWindow = int64(300)
const maxRequestBody = 64 << 10
const maxSDKResponse = 8 << 20

// Event contains protocol outcome metadata only. It must never carry header
// values, public-key tokens, device IDs, migration credentials or consumer keys.
type Event struct {
	Method    string
	Path      string
	Algorithm string
	Accepted  bool
	Reason    string
}

type Options struct {
	Now        func() time.Time
	HTTPClient *http.Client
	Observer   func(Event)
}

type Gateway struct {
	settings Settings
	registry *registry
	client   *http.Client
	now      func() time.Time
	observer func(Event)
	config   []byte
	etag     string
	mu       sync.Mutex
	closed   bool
}

func New(settings Settings, options Options) (*Gateway, error) {
	if err := settings.validate(); err != nil {
		return nil, err
	}
	registry, err := openRegistry(settings)
	if err != nil {
		return nil, err
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	client := &http.Client{Timeout: 15 * time.Second}
	if options.HTTPClient != nil {
		*client = *options.HTTPClient
	}
	if client.Transport == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		client.Transport = transport
	}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if client.Timeout <= 0 || client.Timeout > 15*time.Second {
		client.Timeout = 15 * time.Second
	}
	config, err := json.Marshal(struct {
		Result string                     `json:"result"`
		Config map[string]json.RawMessage `json:"config"`
	}{"OK", settings.Config})
	if err != nil {
		_ = registry.close()
		return nil, errors.New("cannot encode local client configuration")
	}
	config = append(config, '\n')
	hash := sha256.Sum256(config)
	return &Gateway{settings: settings, registry: registry, client: client, now: options.Now, observer: options.Observer, config: config, etag: "\"" + hex.EncodeToString(hash[:]) + "\""}, nil
}

func (g *Gateway) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	g.closed = true
	return g.registry.close()
}

type authenticated struct {
	parameters           map[string]string
	actor                int // -1 denotes only the HMAC consumer, never a player account.
	timestamp            int64
	migrationAlias       string // Set only after a consumer completion matches a verified token.
	migrationTokenSHA256 string // Authenticated completion proof; never a raw token.
	migrationSourceUUID  string // Immutable source-owner snapshot from verification.
}

type authenticationPolicy int

const (
	deviceAuthentication authenticationPolicy = iota
	consumerAuthentication
	migrationAuthentication
)

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	base, _ := url.Parse(g.settings.ServerURL)
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(remote)
	if r.Host != base.Host || err != nil || ip == nil || !ip.IsLoopback() || r.TLS != nil || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != g.settings.ServerURL || r.URL.User != nil || r.URL.Fragment != "" || r.URL.Opaque != "" || r.URL.RawPath != "" {
		g.fail(w, r, http.StatusForbidden, "local-context-required", "")
		return
	}
	if r.URL.Host != "" && r.URL.Host != base.Host || r.URL.Scheme != "" && r.URL.Scheme != base.Scheme {
		g.fail(w, r, http.StatusForbidden, "request-target-origin-mismatch", "")
		return
	}
	mode := ""
	switch r.URL.Path {
	case "/v1.0/auth/initialize", "/v1.0/migration/auth/initialize":
		if r.Method == http.MethodPost {
			mode = "initialize"
		}
	case "/v1.0/auth/authorize":
		if r.Method == http.MethodPost {
			mode = "authorize"
		}
	case "/v1.0/client/app/config":
		if r.Method == http.MethodGet {
			mode = "config"
		}
	case "/v1.0/auth/x_uid":
		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			mode = "forward"
		}
	case "/moderate/keywordlist", "/v1.0/moderate/keywordlist":
		if r.Method == http.MethodGet {
			mode = "forward"
		}
	case "/v1.0/payment/balance", "/v1.0/payment/history", "/v1.0/payment/productlist":
		if r.Method == http.MethodGet {
			mode = "forward"
		}
	case "/v1.0/payment/subscription/productlist":
		if r.Method == http.MethodGet {
			mode = "forward"
		}
	case "/v1.0/payment/purchase/alert":
		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			mode = "forward"
		}
	case "/v1.0/payment/purchase/alert/setting", "/v1.0/payment/subscription/status":
		if r.Method == http.MethodGet {
			mode = "forward"
		}
	case "/v1.0/payment/subscription/history":
		if r.Method == http.MethodGet {
			mode = "forward"
		}
	case "/v1.0/payment/purchase", "/v1.0/payment/subscription/purchase", "/v1.0/payment/purchase/alert/setting/update":
		if r.Method == http.MethodPost {
			mode = "forward"
		}
	case "/v1.0/payment/purchase/commit", "/v1.0/payment/subscription/purchase/commit":
		if r.Method == http.MethodPost {
			mode = "purchase-commit-disabled"
		}
	case "/v1.0/linked/active/info":
		if r.Method == http.MethodGet {
			mode = "forward"
		}
	case "/v1.0/linked/active/update":
		if r.Method == http.MethodPost {
			mode = "forward"
		}
	case "/v1.0/migration/code/verify", "/v1.0/migration":
		if r.Method == http.MethodPost && g.settings.EnableMigration {
			mode = "forward"
		}
	}
	if mode == "" {
		g.fail(w, r, http.StatusNotFound, "route-or-method-disabled", "")
		return
	}
	linkedActive := r.URL.Path == "/v1.0/linked/active/info" || r.URL.Path == "/v1.0/linked/active/update"
	if err := validateQuery(r.URL.RawQuery); err != nil || (r.Method == http.MethodPost || linkedActive) && r.URL.RawQuery != "" {
		g.fail(w, r, http.StatusBadRequest, "invalid-or-ambiguous-query", "")
		return
	}
	if r.Header.Get("Content-Encoding") != "" {
		g.fail(w, r, http.StatusUnsupportedMediaType, "encoded-request-body-refused", "")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBody))
	if err != nil {
		g.fail(w, r, http.StatusRequestEntityTooLarge, "request-body-limit", "")
		return
	}
	if (r.Method == http.MethodGet || mode == "authorize" || linkedActive) && len(body) != 0 {
		g.fail(w, r, http.StatusBadRequest, "expected-empty-body", "")
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.registry.poisoned {
		g.fail(w, r, http.StatusServiceUnavailable, "registry-unavailable", "")
		return
	}
	policy := deviceAuthentication
	if mode == "initialize" || mode == "config" || r.URL.Path == "/moderate/keywordlist" {
		policy = consumerAuthentication
	} else if r.URL.Path == "/v1.0/migration/code/verify" || r.URL.Path == "/v1.0/migration" {
		policy = migrationAuthentication
	}
	auth, err := g.authenticate(r, body, policy)
	if err != nil {
		reason, algorithm := authenticationFailureMetadata(err)
		g.fail(w, r, http.StatusUnauthorized, reason, algorithm)
		return
	}
	algorithm := auth.parameters["oauth_signature_method"]
	next, err := g.withNonce(auth)
	if err != nil {
		g.fail(w, r, http.StatusConflict, "replayed-nonce-or-clock-window", algorithm)
		return
	}
	switch mode {
	case "initialize":
		g.initialize(w, r, body, auth, next)
	case "authorize":
		if err := g.registry.commit(next); err != nil {
			g.fail(w, r, http.StatusServiceUnavailable, "registry-commit-failed", algorithm)
			return
		}
		g.reply(w, r, http.StatusOK, []byte("{\"result\":\"OK\"}\n"), "authorized", algorithm)
	case "config":
		query := r.URL.Query()
		if len(query) != 1 || len(query["platform"]) != 1 || !printableASCII(query.Get("platform"), 1, 64) {
			g.fail(w, r, http.StatusBadRequest, "config-platform-required", algorithm)
			return
		}
		if err := g.registry.commit(next); err != nil {
			g.fail(w, r, http.StatusServiceUnavailable, "registry-commit-failed", algorithm)
			return
		}
		w.Header().Set("ETag", g.etag)
		if r.Header.Get("If-None-Match") == g.etag {
			g.reply(w, r, http.StatusNotModified, nil, "config-not-modified", algorithm)
		} else {
			g.reply(w, r, http.StatusOK, g.config, "config-read", algorithm)
		}
	case "forward":
		g.forward(w, r, body, auth, next)
	case "purchase-commit-disabled":
		if _, err := validatePaymentRequest(r.URL.Path, body); err != nil {
			g.fail(w, r, http.StatusBadRequest, "invalid-purchase-commit", algorithm)
			return
		}
		g.reply(w, r, http.StatusOK, []byte(androidPurchaseUnavailableBody), "purchase-commit-disabled", algorithm)
	}
}

func (g *Gateway) authenticate(r *http.Request, body []byte, policy authenticationPolicy) (authenticated, error) {
	if len(r.Header.Values("Authorization")) != 1 {
		return authenticated{}, rejectAuthentication(authHeaderCountInvalid, "")
	}
	values, err := parseOAuth(r.Header.Get("Authorization"))
	if err != nil {
		return authenticated{}, err
	}
	algorithm := validatedSignatureAlgorithm(values["oauth_signature_method"])
	// The inspected title-screen SDK uses HMAC while its auth storage is
	// temporary. Only the explicitly enabled migration routes accept that
	// branch; account reads and authorization still require the pinned RSA key.
	consumerOnly := policy == consumerAuthentication || policy == migrationAuthentication && values["oauth_signature_method"] == "HMAC-SHA1"
	allowed := map[string]bool{"oauth_body_hash": true, "oauth_consumer_key": true, "oauth_nonce": true, "oauth_timestamp": true, "oauth_signature_method": true, "oauth_version": true, "oauth_signature": true}
	if !consumerOnly {
		allowed["xoauth_as_hash"], allowed["xoauth_requestor_id"] = true, true
	}
	_, hasOffset := values["offset"]
	_, hasLimit := values["limit"]
	if hasOffset || hasLimit {
		if consumerOnly || !matchingHistoryPagination(r, values) {
			return authenticated{}, rejectAuthentication(authParameterSetInvalid, algorithm)
		}
		allowed["offset"], allowed["limit"] = true, true
	}
	if len(values) != len(allowed) {
		return authenticated{}, rejectAuthentication(authParameterSetInvalid, algorithm)
	}
	for key := range allowed {
		if values[key] == "" {
			return authenticated{}, rejectAuthentication(authRequiredParameterMissing, algorithm)
		}
	}
	if values["oauth_version"] != "1.0" {
		return authenticated{}, rejectAuthentication(authVersionInvalid, algorithm)
	}
	if values["oauth_consumer_key"] != g.settings.ConsumerKey {
		return authenticated{}, rejectAuthentication(authConsumerMismatch, algorithm)
	}
	if !printableASCII(values["oauth_nonce"], 1, 128) {
		return authenticated{}, rejectAuthentication(authNonceInvalid, algorithm)
	}
	if !hmac.Equal([]byte(values["oauth_body_hash"]), []byte(bodyHash(body))) {
		return authenticated{}, rejectAuthentication(authBodyHashMismatch, algorithm)
	}
	stamp, err := strconv.ParseInt(values["oauth_timestamp"], 10, 64)
	now := g.now().Unix() // Authentication never uses the adjusted game calendar.
	if err != nil || stamp <= 0 || strconv.FormatInt(stamp, 10) != values["oauth_timestamp"] {
		return authenticated{}, rejectAuthentication(authTimestampInvalid, algorithm)
	}
	if stamp < now-timestampWindow || stamp > now+timestampWindow {
		return authenticated{}, rejectAuthentication(authTimestampOutsideWindow, algorithm)
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(values["oauth_signature"])
	if err != nil || base64.StdEncoding.EncodeToString(signature) != values["oauth_signature"] {
		return authenticated{}, rejectAuthentication(authSignatureEncodingInvalid, algorithm)
	}
	auth := authenticated{parameters: values, actor: -1, timestamp: stamp}
	if consumerOnly {
		if values["oauth_signature_method"] != "HMAC-SHA1" {
			return authenticated{}, rejectAuthentication(authAlgorithmRejected, algorithm)
		}
		expected, err := hmacSignature(r.Method, g.contextURL(r), values, g.settings.ConsumerSecret)
		if err != nil {
			return authenticated{}, rejectAuthentication(authSignatureContextInvalid, algorithm)
		}
		if !hmac.Equal([]byte(expected), []byte(values["oauth_signature"])) {
			return authenticated{}, rejectAuthentication(authHMACSignatureMismatch, algorithm)
		}
	} else {
		if values["oauth_signature_method"] != "RSA-SHA1" {
			return authenticated{}, rejectAuthentication(authAlgorithmRejected, algorithm)
		}
		auth.actor = recordForRequestor(g.registry.state, values["xoauth_requestor_id"])
		if auth.actor < 0 {
			return authenticated{}, rejectAuthentication(authRequestorUnknown, algorithm)
		}
		public, err := parseDER(g.registry.state.Devices[auth.actor].PublicKeyDER)
		if err != nil {
			return authenticated{}, rejectAuthentication(authRegistryKeyInvalid, algorithm)
		}
		asHash, err := base64.StdEncoding.Strict().DecodeString(values["xoauth_as_hash"])
		asContext := sha1.Sum([]byte(g.settings.ConsumerSecret + values["oauth_timestamp"]))
		if err != nil || base64.StdEncoding.EncodeToString(asHash) != values["xoauth_as_hash"] {
			return authenticated{}, rejectAuthentication(authASHashEncodingInvalid, algorithm)
		}
		if rsa.VerifyPKCS1v15(public, crypto.SHA1, asContext[:], asHash) != nil {
			return authenticated{}, rejectAuthentication(authASHashMismatch, algorithm)
		}
		context, err := baseString(r.Method, g.contextURL(r), values)
		if err != nil {
			return authenticated{}, rejectAuthentication(authSignatureContextInvalid, algorithm)
		}
		hash := sha1.Sum([]byte(context))
		if rsa.VerifyPKCS1v15(public, crypto.SHA1, hash[:], signature) != nil {
			return authenticated{}, rejectAuthentication(authRSASignatureMismatch, algorithm)
		}
	}
	return auth, nil
}

func (g *Gateway) contextURL(r *http.Request) string {
	return g.settings.ServerURL + r.URL.RequestURI()
}

func (g *Gateway) withNonce(auth authenticated) (registryState, error) {
	next := g.registry.snapshot()
	now := g.now().Unix()
	if now <= 0 || now < next.LastRealUnix-timestampWindow {
		return next, errors.New("real clock moved outside the replay window")
	}
	if now > next.LastRealUnix {
		next.LastRealUnix = now
	}
	retainedMigrations := next.ConsumerMigrations[:0]
	for _, pending := range next.ConsumerMigrations {
		if pending.Expires > now {
			retainedMigrations = append(retainedMigrations, pending)
		}
	}
	next.ConsumerMigrations = retainedMigrations
	for i := range next.Devices {
		if pending := next.Devices[i].Pending; pending != nil && pending.Expires > 0 && pending.Expires <= now {
			next.Devices[i].Pending = nil
		}
	}
	scope := "consumer"
	if auth.actor >= 0 {
		scope = next.Devices[auth.actor].UUID // Aliases share the same replay domain.
	}
	hash := sha256.Sum256([]byte(g.settings.ConsumerKey + "\x00" + scope + "\x00" + auth.parameters["oauth_nonce"]))
	key := hex.EncodeToString(hash[:])
	retained := next.Nonces[:0]
	for _, nonce := range next.Nonces {
		// Retain one extra window for tolerated small real-clock corrections.
		if nonce.Expires > now-timestampWindow {
			if nonce.SHA256 == key {
				return next, errors.New("nonce already used")
			}
			retained = append(retained, nonce)
		}
	}
	if len(retained) >= maxNonces {
		return next, errors.New("replay ledger full")
	}
	next.Nonces = append(retained, nonceRecord{SHA256: key, Expires: auth.timestamp + timestampWindow + 1})
	return next, nil
}

func (g *Gateway) initialize(w http.ResponseWriter, r *http.Request, body []byte, auth authenticated, next registryState) {
	var input struct {
		DeviceID   string          `json:"device_id"`
		Token      string          `json:"token"`
		Payload    *string         `json:"payload"`
		IsTestUser *bool           `json:"is_test_user"`
		Reroll     json.RawMessage `json:"p_reroll"`
	}
	algorithm := auth.parameters["oauth_signature_method"]
	if strictJSON(body, &input, true) != nil || !printableASCII(input.DeviceID, 1, 128) || input.Payload != nil && len(*input.Payload) > 4096 {
		g.fail(w, r, http.StatusBadRequest, "invalid-initialize-document", algorithm)
		return
	}
	if input.Reroll != nil {
		var reroll map[string]json.RawMessage
		if len(input.Reroll) > 4096 || strictJSON(input.Reroll, &reroll, false) != nil || reroll == nil {
			g.fail(w, r, http.StatusBadRequest, "invalid-reroll-document", algorithm)
			return
		}
	}
	public, err := parsePublicToken(input.Token)
	if err != nil {
		g.fail(w, r, http.StatusBadRequest, "invalid-public-key-token", algorithm)
		return
	}
	// A reset/reinstall creates a new key pair on the same physical device.
	// Like the Steam installation handle, frame the consumer/device/public-key
	// tuple so it selects a separate unbound identity, never replaces a pinned
	// key or inherits an account. Old raw-device records remain usable only
	// when the submitted public key matches exactly.
	installation := installationID(g.settings.ConsumerKey, input.DeviceID, public)
	uuid := ""
	for _, device := range next.Devices {
		if device.DeviceID == installation {
			if device.PublicKeyDER != public {
				g.fail(w, r, http.StatusConflict, "registered-device-key-change-refused", algorithm)
				return
			}
			uuid = device.UUID
			break
		}
		if device.DeviceID == input.DeviceID && device.PublicKeyDER == public {
			uuid = device.UUID
		}
	}
	if uuid == "" {
		if len(next.Devices) >= maxDevices {
			g.fail(w, r, http.StatusTooManyRequests, "device-registry-full", algorithm)
			return
		}
		uuid, err = newDeviceUUID()
		if err != nil || recordForRequestor(next, uuid) >= 0 {
			g.fail(w, r, http.StatusServiceUnavailable, "device-identity-generation-failed", algorithm)
			return
		}
		next.Devices = append(next.Devices, deviceRecord{UUID: uuid, DeviceID: installation, PublicKeyDER: public, CreatedAt: g.now().Unix()})
	}
	if err := g.registry.commit(next); err != nil {
		g.fail(w, r, http.StatusServiceUnavailable, "registry-commit-failed", algorithm)
		return
	}
	response, _ := json.Marshal(map[string]string{"result": "OK", "uuid": uuid})
	g.reply(w, r, http.StatusOK, append(response, '\n'), "device-initialized-without-player", algorithm)
}

func validateQuery(raw string) error {
	if len(raw) > 4096 {
		return errors.New("query too large")
	}
	if raw == "" {
		return nil
	}
	fields := strings.Split(raw, "&")
	if len(fields) > 32 {
		return errors.New("too many query fields")
	}
	seen := map[string]bool{}
	for _, field := range fields {
		rawName, rawValue, present := strings.Cut(field, "=")
		name, err := url.QueryUnescape(rawName)
		if err != nil || !present || !oauthName(name) || seen[name] || strings.HasPrefix(strings.ToLower(name), "oauth_") || strings.HasPrefix(strings.ToLower(name), "xoauth_") {
			return errors.New("ambiguous or reserved query field")
		}
		value, err := url.QueryUnescape(rawValue)
		if err != nil || len(value) > 2048 || strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("invalid query value")
		}
		if _, err := percent(value); err != nil {
			return err
		}
		seen[name] = true
	}
	return nil
}

func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, body []byte, auth authenticated, next registryState) {
	algorithm := auth.parameters["oauth_signature_method"]
	forwardBody := body
	// The pinned Android updateActiveDevice method sends an empty POST, not a
	// JSON document. Its body/query boundary was checked before authentication.
	if isPaymentPost(r.URL.Path) {
		clean, err := validatePaymentRequest(r.URL.Path, body)
		if err != nil {
			g.fail(w, r, http.StatusBadRequest, "invalid-payment-document", algorithm)
			return
		}
		forwardBody = clean
	} else if r.Method == http.MethodPost && r.URL.Path != "/v1.0/linked/active/update" {
		var fields map[string]string
		if strictJSON(body, &fields, false) != nil || fields == nil {
			g.fail(w, r, http.StatusBadRequest, "invalid-forward-document", algorithm)
			return
		}
		switch r.URL.Path {
		case "/v1.0/auth/x_uid":
			if len(fields) != 2 || !lowerHex(fields["x_uid"], 32) || !printableASCII(fields["x_app_id"], 1, 128) {
				g.fail(w, r, http.StatusBadRequest, "invalid-xuid-registration", algorithm)
				return
			}
		case "/v1.0/migration/code/verify":
			if len(fields) != 2 || !printableASCII(fields["migration_code"], 1, 256) || !printableASCII(fields["migration_password"], 1, 4096) {
				g.fail(w, r, http.StatusBadRequest, "invalid-migration-credentials", algorithm)
				return
			}
		case "/v1.0/migration":
			if auth.actor < 0 {
				if status, reason := g.prepareConsumerMigration(fields, &auth, &next); reason != "" {
					g.fail(w, r, status, reason, algorithm)
					return
				}
				break
			}
			if status, reason := g.prepareDeviceMigration(fields, &auth, &next); reason != "" {
				g.fail(w, r, status, reason, algorithm)
				return
			}
		}
	}
	// Consume the verified nonce before any upstream side effect. A retry has to
	// obtain a fresh nonce; repeating a signed packet cannot repeat migration.
	if err := g.registry.commit(next); err != nil {
		g.fail(w, r, http.StatusServiceUnavailable, "registry-commit-failed", algorithm)
		return
	}
	upstream, _ := url.Parse(g.settings.LilypadOrigin)
	upstream.Path, upstream.RawQuery = r.URL.Path, r.URL.RawQuery
	if r.URL.Path == "/v1.0/payment/subscription/productlist" {
		// The upstream has a combined Steam shelf. Fetch it through the same
		// bounded authenticated client, then select Android subscription entries.
		upstream.Path = "/v1.0/payment/productlist"
	}
	if r.URL.Path == "/moderate/keywordlist" {
		// The isolated shim's entire router is mounted under /v1.0. Keep
		// Android's versioned device route unchanged and translate only the
		// consumer alias, after authenticating its original client URL.
		upstream.Path = "/v1.0/moderate/keywordlist"
	}
	request, err := http.NewRequestWithContext(r.Context(), r.Method, upstream.String(), bytes.NewReader(forwardBody))
	if err != nil {
		g.fail(w, r, http.StatusBadGateway, "cannot-construct-isolated-request", algorithm)
		return
	}
	// The legacy shim trusts requestor headers, so only authenticated RSA
	// identities reach it. Fresh HMAC migration has no requestor; its submitted
	// credentials must be verified before any alias can become an RSA identity.
	if requestor := auth.parameters["xoauth_requestor_id"]; requestor != "" {
		header, _ := oauthHeader(map[string]string{"xoauth_requestor_id": requestor})
		request.Header.Set("Authorization", header)
	}
	if r.URL.Path == "/v1.0/linked/active/info" || r.URL.Path == "/v1.0/linked/active/update" {
		// Construct only a fixed local platform label for the isolated shim's
		// last-active response. Never forward the incoming SDK/device header:
		// it may contain identity values and is not part of OAuth verification.
		request.Header.Set("X-GREE-GAMELIB", "model=Android")
	}
	if len(forwardBody) != 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := g.client.Do(request)
	if err != nil {
		g.fail(w, r, http.StatusBadGateway, "isolated-service-unavailable", algorithm)
		return
	}
	defer response.Body.Close()
	result, err := io.ReadAll(io.LimitReader(response.Body, maxSDKResponse+1))
	if err != nil || len(result) > maxSDKResponse || response.StatusCode >= 300 && response.StatusCode < 400 {
		g.fail(w, r, http.StatusBadGateway, "invalid-isolated-response", algorithm)
		return
	}
	var output map[string]json.RawMessage
	var outcome string
	if strictJSON(result, &output, false) != nil || json.Unmarshal(output["result"], &outcome) != nil || outcome != "OK" && outcome != "NG" || outcome == "OK" && response.StatusCode != http.StatusOK {
		g.fail(w, r, http.StatusBadGateway, "invalid-isolated-response-document", algorithm)
		return
	}
	if outcome == "OK" {
		if isPurchasePath(r.URL.Path) {
			if err := validatePurchaseOrderResponse(forwardBody, output); err != nil {
				g.fail(w, r, http.StatusBadGateway, "invalid-local-purchase-order", algorithm)
				return
			}
		}
		if r.URL.Path == "/v1.0/payment/productlist" || r.URL.Path == "/v1.0/payment/subscription/productlist" {
			if err := g.adaptProductList(output, r.URL.Path == "/v1.0/payment/subscription/productlist"); err != nil {
				g.fail(w, r, http.StatusBadGateway, "invalid-android-product-catalog", algorithm)
				return
			}
			result, err = json.Marshal(output)
			if err != nil {
				g.fail(w, r, http.StatusBadGateway, "invalid-android-product-catalog", algorithm)
				return
			}
		}
		if err := g.acceptUpstreamTransition(r.URL.Path, output, auth); err != nil {
			g.fail(w, r, http.StatusBadGateway, "invalid-or-unpersisted-isolated-transition", algorithm)
			return
		}
	}
	g.reply(w, r, response.StatusCode, result, "isolated-result-"+strings.ToLower(outcome), algorithm)
}

func (g *Gateway) acceptUpstreamTransition(path string, output map[string]json.RawMessage, auth authenticated) error {
	switch path {
	case "/v1.0/linked/active/info", "/v1.0/linked/active/update":
		// LinkedDeviceInfo reads these root strings, unlike payment entry
		// objects. The pinned constructor itself supplies identifier and active;
		// neither field from the server can grant an account or device binding.
		var model, activeTime string
		if json.Unmarshal(output["model"], &model) != nil || !printableASCII(model, 1, 128) || json.Unmarshal(output["activeTime"], &activeTime) != nil {
			return errors.New("missing typed linked-active root fields")
		}
		const activeTimeLayout = "2006-01-02T15:04:05-0700"
		parsed, err := time.Parse(activeTimeLayout, activeTime)
		if err != nil || parsed.Format(activeTimeLayout) != activeTime {
			return errors.New("invalid linked-active timestamp")
		}
	case "/moderate/keywordlist", "/v1.0/moderate/keywordlist":
		var entry struct {
			Timestamp string            `json:"timestamp"`
			Keywords  []json.RawMessage `json:"keywords"`
		}
		if json.Unmarshal(output["entry"], &entry) != nil || entry.Keywords == nil || len(entry.Timestamp) == 0 || len(entry.Timestamp) > 19 {
			return errors.New("missing typed keyword list")
		}
		for _, value := range entry.Timestamp {
			if value < '0' || value > '9' {
				return errors.New("invalid keyword list timestamp")
			}
		}
		if _, err := strconv.ParseInt(entry.Timestamp, 10, 64); err != nil {
			return errors.New("keyword list timestamp overflow")
		}
	case "/v1.0/auth/x_uid":
		var xuid, appID string
		if json.Unmarshal(output["x_uid"], &xuid) != nil || json.Unmarshal(output["x_app_id"], &appID) != nil || !lowerHex(xuid, 32) || !printableASCII(appID, 1, 128) {
			return errors.New("missing bound XUID fields")
		}
	case "/v1.0/payment/balance":
		var entry map[string]json.RawMessage
		if json.Unmarshal(output["entry"], &entry) != nil || entry == nil {
			return errors.New("missing balance entry")
		}
		for _, key := range []string{"balance_charge_gem", "balance_free_gem", "balance_total_gem"} {
			var value string
			if json.Unmarshal(entry[key], &value) != nil {
				value = string(entry[key])
			}
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 {
				return errors.New("invalid typed balance")
			}
		}
	case "/v1.0/payment/productlist":
		var entry struct {
			Products []json.RawMessage `json:"products"`
		}
		if json.Unmarshal(output["entry"], &entry) != nil || entry.Products == nil {
			return errors.New("missing product array")
		}
	case "/v1.0/payment/purchase/alert":
		var entry struct {
			TotalAmount     json.Number `json:"total_amount"`
			ThresholdAmount json.Number `json:"threshold_amount"`
			Price           json.Number `json:"price"`
			PurchaseAlert   *bool       `json:"purchase_alert"`
			DisplayAlert    *bool       `json:"display_alert"`
		}
		if strictJSON(output["entry"], &entry, false) != nil || entry.PurchaseAlert == nil || entry.DisplayAlert == nil || !nonNegativeJSONNumber(entry.TotalAmount) || !nonNegativeJSONNumber(entry.ThresholdAmount) || !nonNegativeJSONNumber(entry.Price) {
			return errors.New("invalid purchase alert entry")
		}
	case "/v1.0/payment/purchase/alert/setting", "/v1.0/payment/purchase/alert/setting/update":
		var entry struct {
			ThresholdAmount json.Number `json:"threshold_amount"`
			PurchaseAlert   *bool       `json:"purchase_alert"`
		}
		if strictJSON(output["entry"], &entry, false) != nil || entry.PurchaseAlert == nil || !nonNegativeJSONNumber(entry.ThresholdAmount) {
			return errors.New("invalid purchase alert setting entry")
		}
	case "/v1.0/payment/subscription/status":
		var subscriptions []json.RawMessage
		if strictJSON(output["entry"], &subscriptions, false) != nil || subscriptions == nil || len(subscriptions) > 1024 {
			return errors.New("invalid subscription status list")
		}
		for _, raw := range subscriptions {
			var subscription struct {
				Label     string `json:"subscription_label"`
				Start     string `json:"start_datetime"`
				End       string `json:"end_datetime"`
				AutoRenew *int   `json:"auto_renew"`
				Status    *int   `json:"status"`
				Provider  string `json:"provider"`
				TermType  *int   `json:"term_type"`
				Grace     *int   `json:"grace_period_type"`
				Count     *int   `json:"count_purchase"`
			}
			if strictJSON(raw, &subscription, false) != nil || !printableASCII(subscription.Label, 1, 256) || !printableASCII(subscription.Provider, 1, 128) || subscription.Start == "" || subscription.End == "" || subscription.AutoRenew == nil || (*subscription.AutoRenew != 0 && *subscription.AutoRenew != 1) || subscription.Status == nil || (*subscription.Status != 0 && *subscription.Status != 1) || subscription.TermType == nil || (*subscription.TermType != 0 && *subscription.TermType != 1) || subscription.Grace == nil || (*subscription.Grace != 0 && *subscription.Grace != 1) || subscription.Count == nil || *subscription.Count < 0 {
				return errors.New("invalid subscription status row")
			}
		}
	case "/v1.0/payment/subscription/history":
		var entry struct {
			Offset        *int              `json:"offset"`
			Limit         *int              `json:"limit"`
			HasNext       *bool             `json:"has_next"`
			Subscriptions []json.RawMessage `json:"subscriptions"`
		}
		if strictJSON(output["entry"], &entry, false) != nil || entry.Offset == nil || entry.Limit == nil || *entry.Offset < 0 || *entry.Limit < 1 || *entry.Limit > 100 || entry.HasNext == nil || entry.Subscriptions == nil || len(entry.Subscriptions) > *entry.Limit {
			return errors.New("invalid subscription history page")
		}
		for _, raw := range entry.Subscriptions {
			var notification struct {
				Label    string `json:"subscription_label"`
				Provider string `json:"provider"`
				Type     string `json:"notification_type"`
				Date     string `json:"notification_datetime"`
			}
			if strictJSON(raw, &notification, false) != nil || !printableASCII(notification.Label, 1, 256) || !printableASCII(notification.Provider, 1, 128) || !printableASCII(notification.Type, 1, 128) || !printableASCII(notification.Date, 1, 64) {
				return errors.New("invalid subscription history row")
			}
		}
	case "/v1.0/migration/code/verify":
		return g.acceptMigrationVerification(output, auth)
	case "/v1.0/migration":
		return g.acceptMigrationCompletion(auth)
	}
	return nil
}

func (g *Gateway) reply(w http.ResponseWriter, r *http.Request, status int, body []byte, reason, algorithm string) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		g.fail(w, r, http.StatusServiceUnavailable, "response-signing-entropy-unavailable", algorithm)
		return
	}
	parameters := map[string]string{"oauth_nonce": hex.EncodeToString(random[:]), "oauth_timestamp": strconv.FormatInt(g.now().Unix(), 10), "oauth_signature_method": "HMAC-SHA1", "oauth_body_hash": bodyHash(body)}
	signature, err := hmacSignature(r.Method, g.contextURL(r), parameters, g.settings.ConsumerSecret)
	if err != nil {
		g.fail(w, r, http.StatusServiceUnavailable, "response-signing-context-unavailable", algorithm)
		return
	}
	parameters["oauth_signature"] = signature
	header, err := oauthHeader(parameters)
	if err != nil {
		g.fail(w, r, http.StatusServiceUnavailable, "response-signing-header-unavailable", algorithm)
		return
	}
	// The assessed Java SDK uses a case-sensitive map lookup and requires exactly
	// two space-separated tokens. Values are percent-encoded, so only separator
	// spaces are removed. Preserve the single exact wire field without changing
	// signature context or authentication policy.
	w.Header()["X-GREE-Authorization"] = []string{strings.ReplaceAll(header, ", ", ",")}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if status != http.StatusNotModified {
		_, _ = w.Write(body)
	}
	g.observe(r, algorithm, true, reason)
}

func (g *Gateway) fail(w http.ResponseWriter, r *http.Request, status int, reason, algorithm string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "{\"result\":\"NG\",\"code\":17220,\"message\":\"Client Internal Error\"}\n")
	g.observe(r, algorithm, false, reason)
}

func (g *Gateway) observe(r *http.Request, algorithm string, accepted bool, reason string) {
	if g.observer != nil {
		path := "<unsupported>"
		switch r.URL.Path {
		case "/v1.0/auth/initialize", "/v1.0/migration/auth/initialize", "/v1.0/auth/authorize", "/v1.0/client/app/config", "/v1.0/auth/x_uid", "/v1.0/payment/balance", "/v1.0/payment/history", "/v1.0/payment/productlist", "/v1.0/migration/code/verify", "/v1.0/migration", "/moderate/keywordlist", "/v1.0/moderate/keywordlist", "/v1.0/linked/active/info", "/v1.0/linked/active/update", "/v1.0/payment/subscription/productlist", "/v1.0/payment/purchase", "/v1.0/payment/purchase/commit", "/v1.0/payment/subscription/purchase", "/v1.0/payment/subscription/purchase/commit", "/v1.0/payment/purchase/alert", "/v1.0/payment/purchase/alert/setting", "/v1.0/payment/purchase/alert/setting/update", "/v1.0/payment/subscription/status", "/v1.0/payment/subscription/history":
			path = r.URL.Path
		}
		// Unknown SDK paths are intentionally never written to the local log: a
		// request path can contain an opaque identifier. A short SHA-256 label is
		// enough to correlate a live observation with a finite candidate list
		// during protocol review without disclosing the path or query values.
		if path == "<unsupported>" {
			digest := sha256.Sum256([]byte(r.URL.Path))
			path = "<unsupported-sha256:" + hex.EncodeToString(digest[:8]) + ">"
		}
		method := "<unsupported>"
		if r.Method == http.MethodGet || r.Method == http.MethodPost {
			method = r.Method
		}
		g.observer(Event{Method: method, Path: path, Algorithm: validatedSignatureAlgorithm(algorithm), Accepted: accepted, Reason: reason})
	}
}
