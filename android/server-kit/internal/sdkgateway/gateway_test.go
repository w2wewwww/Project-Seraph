package sdkgateway

import (
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const fixtureSecret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const fixtureConsumer = "public-synthetic-android-app-id"
const fixtureOrigin = "http://127.0.0.1:18767"

var keyOnce sync.Once
var sharedKey *rsa.PrivateKey

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	keyOnce.Do(func() { sharedKey, _ = rsa.GenerateKey(rand.Reader, 2048) })
	if sharedKey == nil {
		t.Fatal("cannot generate disposable synthetic RSA fixture")
	}
	return sharedKey
}

func fixtureSettings(t *testing.T, upstream string, migration bool) Settings {
	t.Helper()
	root := t.TempDir()
	for _, directory := range []string{"private", "lilypad", "state"} {
		if err := os.Mkdir(filepath.Join(root, directory), 0700); err != nil {
			t.Fatal(err)
		}
	}
	settings := Settings{SchemaVersion: 1, Kind: GatewayKind, Enabled: true, InstanceID: strings.Repeat("a", 32), PackageName: ClonePackage, ClientFingerprint: VerifiedClientFingerprint(), ServerURL: fixtureOrigin, LilypadOrigin: upstream, ConsumerKey: fixtureConsumer, ConsumerSecret: fixtureSecret, EnableMigration: migration, Config: map[string]json.RawMessage{"fixture_flag": json.RawMessage(`true`)}}
	u, _ := url.Parse(upstream)
	gamePort, _ := strconv.Atoi(u.Port())
	marker := map[string]any{"schemaVersion": 1, "kind": "seraph-android-test", "state": "prepared", "instanceId": settings.InstanceID, "target": "windows-amd64", "assetVersion": "6.13.0", "containsImportedAccounts": false, "ports": map[string]int{"game": gamePort, "admin": 18767, "postgres": 15432}}
	writeJSONFile(t, filepath.Join(root, "instance.json"), marker)
	gameConfig := filepath.Join(root, "lilypad", "config.android-test.yaml")
	if err := os.WriteFile(gameConfig, []byte("# synthetic isolated fixture; no database is started\n"), 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(root, "private", "sdk-gateway.json")
	writeJSONFile(t, config, settings)
	loaded, err := LoadSettings(config, gameConfig, "127.0.0.1:18767", upstream)
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func writeJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil || os.WriteFile(path, append(body, '\n'), 0600) != nil {
		t.Fatal("cannot write synthetic private fixture")
	}
}

func fixtureGateway(t *testing.T, upstream http.HandlerFunc, migration bool, options Options) (*Gateway, Settings) {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	settings := fixtureSettings(t, server.URL, migration)
	if options.Now == nil {
		options.Now = func() time.Time { return time.Unix(1806441600, 0) }
	}
	gateway, err := New(settings, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gateway.Close() })
	return gateway, settings
}

func signedRequest(t *testing.T, g *Gateway, method, path string, body []byte, nonce, requestor string, key *rsa.PrivateKey) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, fixtureOrigin+path, bytes.NewReader(body))
	r.RemoteAddr = "127.0.0.1:42424"
	values := map[string]string{"oauth_body_hash": bodyHash(body), "oauth_consumer_key": fixtureConsumer, "oauth_nonce": nonce, "oauth_timestamp": strconv.FormatInt(g.now().Unix(), 10), "oauth_signature_method": "HMAC-SHA1", "oauth_version": "1.0"}
	if key == nil {
		signature, err := hmacSignature(method, fixtureOrigin+path, values, fixtureSecret)
		if err != nil {
			t.Fatal(err)
		}
		values["oauth_signature"] = signature
	} else {
		values["oauth_signature_method"], values["xoauth_requestor_id"] = "RSA-SHA1", requestor
		hash := sha1.Sum([]byte(fixtureSecret + values["oauth_timestamp"]))
		signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		values["xoauth_as_hash"] = base64.StdEncoding.EncodeToString(signature)
		context, err := baseString(method, fixtureOrigin+path, values)
		if err != nil {
			t.Fatal(err)
		}
		hash = sha1.Sum([]byte(context))
		signature, err = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, hash[:])
		if err != nil {
			t.Fatal(err)
		}
		values["oauth_signature"] = base64.StdEncoding.EncodeToString(signature)
	}
	header, err := oauthHeader(values)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", header)
	return r
}

func serve(g *Gateway, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func publicToken(t *testing.T, key *rsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(der)
	var lines []string
	for len(encoded) > 63 {
		lines = append(lines, encoded[:63])
		encoded = encoded[63:]
	}
	lines = append(lines, encoded)
	return "-----BEGIN PUBLIC KEY-----\n" + strings.Join(lines, "\n") + "\n-----END PUBLIC KEY-----\n"
}

func initializeDevice(t *testing.T, g *Gateway, deviceID, nonce string, key *rsa.PrivateKey) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"device_id": deviceID, "token": publicToken(t, key), "payload": "synthetic-payload-not-an-account", "is_test_user": true, "p_reroll": map[string]string{"fixture": "only"}})
	r := signedRequest(t, g, "POST", "/v1.0/auth/initialize", body, nonce, "", nil)
	w := serve(g, r)
	var output map[string]any
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &output) != nil || output["result"] != "OK" || !deviceUUID(output["uuid"].(string)) || len(output) != 2 {
		t.Fatalf("fresh device response invalid: status=%d", w.Code)
	}
	verifyResponse(t, g, r, w)
	return output["uuid"].(string)
}

func verifyResponse(t *testing.T, g *Gateway, r *http.Request, w *httptest.ResponseRecorder) {
	t.Helper()
	headers := w.Header()["X-GREE-Authorization"]
	if len(headers) != 1 {
		t.Fatal("SDK response signature field is missing or ambiguous")
	}
	values, err := parseOAuth(headers[0])
	if err != nil || values["oauth_signature_method"] != "HMAC-SHA1" || values["oauth_body_hash"] != bodyHash(w.Body.Bytes()) {
		t.Fatal("SDK response signature metadata missing")
	}
	expected, err := hmacSignature(r.Method, fixtureOrigin+r.URL.RequestURI(), values, fixtureSecret)
	if err != nil || !hmac.Equal([]byte(expected), []byte(values["oauth_signature"])) {
		t.Fatal("SDK response did not sign the client-facing context")
	}
	wrongOrigin, _ := hmacSignature(r.Method, g.settings.LilypadOrigin+r.URL.RequestURI(), values, fixtureSecret)
	if wrongOrigin == expected {
		t.Error("upstream and client-facing signature contexts were conflated")
	}
}

func TestDeviceUUIDEmptyBodyRSAAndNonceSurviveRestart(t *testing.T) {
	g, settings := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("identity endpoint reached upstream") }, false, Options{})
	key := testKey(t)
	uuid := initializeDevice(t, g, "clone-synthetic-device", "fresh-nonce", key)
	r := signedRequest(t, g, "POST", "/v1.0/auth/authorize", nil, "authorize-nonce", uuid, key)
	w := serve(g, r)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"result":"OK"}` {
		t.Fatalf("empty-body authorize rejected: %d", w.Code)
	}
	verifyResponse(t, g, r, w)
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(settings, Options{Now: g.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if got := initializeDevice(t, restarted, "clone-synthetic-device", "new-fresh-nonce", key); got != uuid {
		t.Error("server restart changed the registered device UUID")
	}
	if got := serve(restarted, signedRequest(t, restarted, "POST", "/v1.0/auth/authorize", nil, "authorize-nonce", uuid, key)); got.Code != 409 {
		t.Error("nonce replay survived a server restart")
	}
	state, err := os.ReadFile(filepath.Join(settings.instanceRoot, filepath.FromSlash(registryFile)))
	if err != nil || bytes.Contains(state, []byte(fixtureSecret)) || bytes.Contains(state, []byte("synthetic-payload-not-an-account")) || bytes.Contains(state, []byte("x_uid")) {
		t.Error("SDK device registry stored consumer secret, payload or a fabricated player")
	}
}

func TestRSARejectsUnknownKeysASHashBodiesAndChangedContext(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("bad authentication reached upstream") }, false, Options{})
	key := testKey(t)
	uuid := initializeDevice(t, g, "rsa-bound-device", "rsa-fresh", key)
	other, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*http.Request){
		"unknown requestor": func(r *http.Request) {
			r.Header.Set("Authorization", signedRequest(t, g, "POST", "/v1.0/auth/authorize", nil, "unknown", "lilypad-"+strings.Repeat("b", 32), key).Header.Get("Authorization"))
		},
		"wrong private key": func(r *http.Request) {
			r.Header.Set("Authorization", signedRequest(t, g, "POST", "/v1.0/auth/authorize", nil, "wrong-key", uuid, other).Header.Get("Authorization"))
		},
		"as hash changed": func(r *http.Request) {
			values, _ := parseOAuth(r.Header.Get("Authorization"))
			wrongHash := sha1.Sum([]byte("different-public-synthetic-secret" + values["oauth_timestamp"]))
			wrongAS, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, wrongHash[:])
			values["xoauth_as_hash"] = base64.StdEncoding.EncodeToString(wrongAS)
			context, _ := baseString(r.Method, g.contextURL(r), values)
			hash := sha1.Sum([]byte(context))
			validRequestSignature, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, hash[:])
			values["oauth_signature"] = base64.StdEncoding.EncodeToString(validRequestSignature)
			header, _ := oauthHeader(values)
			r.Header.Set("Authorization", header)
		},
		"body added":              func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(`{}`)) },
		"method changed":          func(r *http.Request) { r.Method = "GET" },
		"path changed":            func(r *http.Request) { r.URL.Path = "/v1.0/auth/x_uid"; r.Method = "GET" },
		"host changed":            func(r *http.Request) { r.Host = "127.0.0.1:18443" },
		"nonlocal peer":           func(r *http.Request) { r.RemoteAddr = "192.0.2.3:42424" },
		"origin changed":          func(r *http.Request) { r.Header.Set("Origin", "http://evil.example") },
		"duplicate Authorization": func(r *http.Request) { r.Header.Add("Authorization", r.Header.Get("Authorization")) },
	} {
		t.Run(name, func(t *testing.T) {
			r := signedRequest(t, g, "POST", "/v1.0/auth/authorize", nil, "reject-"+strings.ReplaceAll(name, " ", "-"), uuid, key)
			mutate(r)
			if got := serve(g, r); got.Code == 200 {
				t.Error("invalid RSA/HTTP boundary returned success")
			}
		})
	}
}

func TestHMACRejectsWrongSecretConsumerVersionAndBodyHash(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("bad HMAC reached upstream") }, false, Options{})
	body, _ := json.Marshal(map[string]string{"device_id": "hmac-fixture", "token": publicToken(t, testKey(t))})
	for name, change := range map[string]func(map[string]string) string{
		"wrong secret":          func(map[string]string) string { return strings.Repeat("b", 64) },
		"standard OAuth suffix": func(map[string]string) string { return fixtureSecret + "&" },
		"wrong consumer": func(values map[string]string) string {
			values["oauth_consumer_key"] = "another-public-app-id"
			return fixtureSecret
		},
		"wrong version": func(values map[string]string) string { values["oauth_version"] = "2.0"; return fixtureSecret },
		"wrong body hash": func(values map[string]string) string {
			values["oauth_body_hash"] = bodyHash([]byte("different-body"))
			return fixtureSecret
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := signedRequest(t, g, "POST", "/v1.0/auth/initialize", body, "hmac-"+strings.ReplaceAll(name, " ", "-"), "", nil)
			values, _ := parseOAuth(r.Header.Get("Authorization"))
			secret := change(values)
			values["oauth_signature"], _ = hmacSignature(r.Method, g.contextURL(r), values, secret)
			header, _ := oauthHeader(values)
			r.Header.Set("Authorization", header)
			if got := serve(g, r); got.Code != 401 || len(g.registry.state.Devices) != 0 {
				t.Error("invalid HMAC key or independently signed incorrect identity/hash was accepted")
			}
		})
	}
	r := signedRequest(t, g, "POST", "/v1.0/auth/initialize", body, "hmac-body-changed", "", nil)
	r.Body = io.NopCloser(bytes.NewReader(bytes.Replace(body, []byte("hmac-fixture"), []byte("changed-device"), 1)))
	if got := serve(g, r); got.Code != 401 {
		t.Error("body mutation kept a valid request signature")
	}
	oversized := bytes.Repeat([]byte("x"), maxRequestBody+1)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/auth/initialize", oversized, "hmac-body-limit", "", nil)); got.Code != 413 {
		t.Error("oversized SDK body was accepted")
	}
}

func TestInitializeRejectsAmbiguousJSONKeyChangesAndPrivateTokens(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("initialize forwarded") }, false, Options{})
	key := testKey(t)
	validToken := publicToken(t, key)
	for i, body := range [][]byte{
		[]byte(`{"device_id":"a","device_id":"b","token":"invalid"}`),
		[]byte(`{"device_id":"a","token":"invalid","p_reroll":{"x":1,"x":2}}`),
		[]byte(`{"device_id":"a","token":"invalid","is_test_user":"true"}`),
		[]byte(`{"device_id":"a","token":"invalid","id_token":"not-the-Android-branch"}`),
		[]byte(`{}`),
	} {
		if got := serve(g, signedRequest(t, g, "POST", "/v1.0/auth/initialize", body, "bad-json-"+strconv.Itoa(i), "", nil)); got.Code != 400 {
			t.Errorf("invalid initialize document accepted: %d", got.Code)
		}
	}
	for _, token := range []string{strings.Replace(validToken, "PUBLIC KEY", "PRIVATE KEY", -1), validToken + "garbage", strings.ReplaceAll(validToken, "\n", "\r\n"), "-----BEGIN PUBLIC KEY-----\nAA==\n-----END PUBLIC KEY-----\n"} {
		if _, err := parsePublicToken(token); err == nil {
			t.Error("invalid/nonpublic key token accepted")
		}
	}
	if len(g.registry.state.Devices) != 0 {
		t.Error("invalid requests minted device identities")
	}
}

func TestSameDeviceNewInstallationCannotReplacePinnedIdentity(t *testing.T) {
	g, settings := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("installation authentication reached upstream") }, false, Options{})
	firstKey := testKey(t)
	secondKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	first := initializeDevice(t, g, "same-physical-device", "installation-first", firstKey)
	// Preserve the schema-v1 record produced by the previous raw-device policy.
	legacy := g.registry.snapshot()
	legacy.Devices[0].DeviceID = "same-physical-device"
	if err := g.registry.commit(legacy); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(g.registry.state.Devices[0])
	if repeated := initializeDevice(t, g, "same-physical-device", "installation-legacy-repeat", firstKey); repeated != first || len(g.registry.state.Devices) != 1 {
		t.Fatal("matching legacy installation changed identity")
	}
	second := initializeDevice(t, g, "same-physical-device", "installation-second", secondKey)
	after, _ := json.Marshal(g.registry.state.Devices[0])
	if second == first || len(g.registry.state.Devices) != 2 || !bytes.Equal(before, after) || len(g.registry.state.Devices[1].Aliases) != 0 || g.registry.state.Devices[1].Pending != nil {
		t.Fatal("new installation replaced a pinned record or inherited an account binding")
	}
	if repeated := initializeDevice(t, g, "same-physical-device", "installation-second-repeat", secondKey); repeated != second || len(g.registry.state.Devices) != 2 {
		t.Fatal("repeated new installation did not retain its identity")
	}
	_ = g.Close()
	restarted, err := New(settings, Options{Now: g.now})
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	for i, attempt := range []struct {
		uuid string
		key  *rsa.PrivateKey
		code int
	}{
		{first, firstKey, 200}, {second, secondKey, 200},
		{first, secondKey, 401}, {second, firstKey, 401},
	} {
		r := signedRequest(t, restarted, "POST", "/v1.0/auth/authorize", nil, "installation-auth-"+strconv.Itoa(i), attempt.uuid, attempt.key)
		if got := serve(restarted, r); got.Code != attempt.code {
			t.Errorf("pinned key authorization %d: got %d, want %d", i, got.Code, attempt.code)
		}
	}
	if got := serve(restarted, signedRequest(t, restarted, "POST", "/v1.0/auth/authorize", nil, "installation-auth-0", first, firstKey)); got.Code != 409 {
		t.Error("installation policy lost the persisted nonce ledger")
	}
}

func TestConfigRootObjectAndETagCacheUseConsumerHMAC(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("local config forwarded") }, false, Options{})
	r := signedRequest(t, g, "GET", "/v1.0/client/app/config?platform=android", nil, "config-first", "", nil)
	w := serve(g, r)
	var output map[string]json.RawMessage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &output) != nil || len(output) != 2 || output["config"] == nil || output["entry"] != nil || w.Header().Get("ETag") == "" {
		t.Error("Android root config parser/caching contract missing")
	}
	verifyResponse(t, g, r, w)
	second := signedRequest(t, g, "GET", "/v1.0/client/app/config?platform=android", nil, "config-second", "", nil)
	second.Header.Set("If-None-Match", w.Header().Get("ETag"))
	unchanged := serve(g, second)
	if unchanged.Code != 304 || unchanged.Body.Len() != 0 || unchanged.Header().Get("ETag") != w.Header().Get("ETag") {
		t.Error("conditional config read lost the empty 304 body")
	}
	verifyResponse(t, g, second, unchanged)
	for i, path := range []string{"/v1.0/client/app/config", "/v1.0/client/app/config?platform=android&oauth_nonce=overwrite", "/v1.0/client/app/config?platform=android&platform=other"} {
		if got := serve(g, signedRequest(t, g, "GET", path, nil, "config-bad-"+strconv.Itoa(i), "", nil)); got.Code == 200 {
			t.Error("ambiguous or incomplete config query accepted")
		}
	}
}

func TestForwardStripsCredentialsPreservesUnboundNGAndRefusesPurchases(t *testing.T) {
	calls := 0
	var expectedUUID string
	const unbound = `{"result":"NG","code":17220,"message":"Client Internal Error"}`
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		values, err := parseOAuth(r.Header.Get("Authorization"))
		if err != nil || len(values) != 1 || values["xoauth_requestor_id"] != expectedUUID || r.URL.RawQuery != "offset=0&limit=20" || r.Header.Get("X-Admin-Token") != "" || r.Header.Get("X-Tool-Token") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-GREE-Authorization") != "" || strings.Contains(r.Header.Get("Authorization"), fixtureSecret) {
			t.Error("SDK/upstream identity or credential boundary failed")
		}
		_, _ = io.WriteString(w, unbound)
	}, false, Options{})
	key := testKey(t)
	expectedUUID = initializeDevice(t, g, "unbound-device", "unbound-fresh", key)
	r := signedRequest(t, g, "GET", "/v1.0/payment/history?offset=0&limit=20", nil, "history-read", expectedUUID, key)
	r.Header.Set("Cookie", "browser-private=synthetic")
	r.Header.Set("X-Admin-Token", "synthetic-admin-never-forward")
	r.Header.Set("X-Tool-Token", "synthetic-browser-never-forward")
	w := serve(g, r)
	if w.Code != 200 || w.Body.String() != unbound || calls != 1 {
		t.Error("gateway changed missing account binding into success")
	}
	verifyResponse(t, g, r, w)
	for i, path := range []string{"/v1.0/payment/purchase/google", "/v1.0/payment/purchase/steam/userinfo", "/api/admin/gift/grant", "/v1.0/migration/code/verify"} {
		if got := serve(g, signedRequest(t, g, "POST", path, []byte(`{}`), "disabled-"+strconv.Itoa(i), expectedUUID, key)); got.Code != 404 {
			t.Error("unsupported purchase/admin/migration route enabled")
		}
	}
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/payment/purchase", []byte(`{}`), "invalid-purchase", expectedUUID, key)); got.Code != 400 || calls != 1 {
		t.Error("purchase route did not validate the product before any upstream call")
	}
	if got := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "forged-alias", "lilypad-"+strings.Repeat("b", 32), key)); got.Code != 401 || calls != 1 {
		t.Error("unregistered XUID-shaped identity reached the trusted legacy shim")
	}
}

func TestMigrationAliasRequiresVerifiedTokenAndSuccessfulTransition(t *testing.T) {
	const alias = "lilypad-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const token = "public-synthetic-migration-token"
	calls := 0
	g, settings := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/v1.0/migration/code/verify":
			_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": alias, "src_x_uid": strings.Repeat("b", 32), "migration_token": token})
		case "/v1.0/migration":
			_, _ = io.WriteString(w, `{"result":"OK"}`)
		default:
			t.Error("unexpected synthetic upstream migration path")
		}
	}, true, Options{})
	key := testKey(t)
	uuid := initializeDevice(t, g, "migration-fixture-device", "migration-fresh", key)
	verifyBody := []byte(`{"migration_code":"synthetic-code","migration_password":"synthetic-password-form"}`)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", verifyBody, "migration-verify", uuid, key)); got.Code != 200 || g.registry.state.Devices[0].Pending == nil {
		t.Error("verified synthetic migration was not correlated")
	}
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/auth/authorize", nil, "premature-alias", alias, key)); got.Code != 401 {
		t.Error("pending alias authorized before migration completion")
	}
	wrong := []byte(`{"src_uuid":"` + alias + `","migration_token":"wrong"}`)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", wrong, "migration-wrong-token", uuid, key)); got.Code != 401 || calls != 1 {
		t.Error("unverified token caused an upstream migration")
	}
	complete := []byte(`{"src_uuid":"` + alias + `","migration_token":"` + token + `","dst_uuid":"` + uuid + `"}`)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", complete, "migration-complete", uuid, key)); got.Code != 200 || calls != 2 || g.registry.state.Devices[0].Pending != nil {
		t.Error("successful transition did not persist the verified public-key alias")
	}
	_ = g.Close()
	restarted, err := New(settings, Options{Now: g.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if got := serve(restarted, signedRequest(t, restarted, "POST", "/v1.0/auth/authorize", nil, "completed-alias", alias, key)); got.Code != 200 {
		t.Error("completed alias/public key was lost after restart")
	}
	state, _ := os.ReadFile(filepath.Join(settings.instanceRoot, filepath.FromSlash(registryFile)))
	if bytes.Contains(state, []byte(token)) || bytes.Contains(state, []byte("synthetic-password-form")) {
		t.Error("registry retained raw migration credentials")
	}
}

func TestRedirectAndMalformedUpstreamNeverReturnSuccess(t *testing.T) {
	redirected := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected = true }))
	defer other.Close()
	for _, mode := range []string{"redirect", "malformed", "fake XUID", "missing balance fields"} {
		t.Run(mode, func(t *testing.T) {
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				switch mode {
				case "redirect":
					http.Redirect(w, r, other.URL, 302)
				case "malformed":
					_, _ = io.WriteString(w, `{"result":"OK","result":"NG"}`)
				case "fake XUID":
					_, _ = io.WriteString(w, `{"result":"OK","entry":{"x_uid":"not-root"}}`)
				case "missing balance fields":
					_, _ = io.WriteString(w, `{"result":"OK","entry":{}}`)
				}
			}, false, Options{})
			key := testKey(t)
			uuid := initializeDevice(t, g, "upstream-boundary", "upstream-fresh", key)
			path := "/v1.0/auth/x_uid"
			if mode == "missing balance fields" {
				path = "/v1.0/payment/balance"
			}
			if got := serve(g, signedRequest(t, g, "GET", path, nil, "bad-upstream", uuid, key)); got.Code != 502 || redirected {
				t.Error("redirect or malformed upstream gave a usable SDK response")
			}
		})
	}
}

func TestRealClockWindowAndDurableReplayLedger(t *testing.T) {
	now := time.Unix(1806441600, 0)
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, false, Options{Now: func() time.Time { return now }})
	for i, shift := range []int64{-300, 300, -301, 301} {
		real := now
		now = now.Add(time.Duration(shift) * time.Second)
		r := signedRequest(t, g, "GET", "/v1.0/client/app/config?platform=android", nil, "clock-"+strconv.Itoa(i), "", nil)
		now = real
		w := serve(g, r)
		if (shift == -300 || shift == 300) != (w.Code == 200) {
			t.Errorf("real timestamp boundary %d returned %d", shift, w.Code)
		}
	}
	now = now.Add(-301 * time.Second)
	if got := serve(g, signedRequest(t, g, "GET", "/v1.0/client/app/config?platform=android", nil, "large-clock-rollback", "", nil)); got.Code != 409 {
		t.Error("real-clock rollback discarded the persistent replay boundary")
	}
}

func TestObserverNeverIncludesArbitraryPathOrHeaderValues(t *testing.T) {
	var events []Event
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, false, Options{Observer: func(event Event) { events = append(events, event) }})
	r := httptest.NewRequest("POST", fixtureOrigin+"/v1.0/private-secret-in-url", strings.NewReader("sensitive body"))
	r.RemoteAddr = "127.0.0.1:42424"
	r.Header.Set("Authorization", "sensitive header")
	serve(g, r)
	digest := sha256.Sum256([]byte("/v1.0/private-secret-in-url"))
	expectedPath := "<unsupported-sha256:" + hex.EncodeToString(digest[:8]) + ">"
	if len(events) != 1 || events[0].Path != expectedPath || strings.Contains(events[0].Path, "private-secret") || strings.Contains(events[0].Reason, "secret") {
		t.Error("protocol observer exposed arbitrary request values")
	}
}
