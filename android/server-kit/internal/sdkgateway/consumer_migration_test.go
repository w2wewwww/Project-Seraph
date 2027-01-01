package sdkgateway

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const consumerMigrationAlias = "lilypad-cccccccccccccccccccccccccccccccc"
const consumerMigrationToken = "public-synthetic-consumer-migration-token"

var consumerVerifyBody = []byte(`{"migration_code":"synthetic-fresh-code","migration_password":"synthetic-fresh-password"}`)

func consumerCompleteBody(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{"src_uuid": consumerMigrationAlias, "migration_token": consumerMigrationToken, "device_id": "synthetic-fresh-installation", "token": publicToken(t, testKey(t))}
}

func TestFreshConsumerMigrationPinsRSAIdentityAndSurvivesRestart(t *testing.T) {
	for _, test := range []struct {
		name                 string
		initialized, restart bool
	}{
		{"no-existing-device", false, false},
		{"existing-unbound-installation", true, false},
		{"restart-after-verification", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifications, completions, queries := 0, 0, 0
			g, settings := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1.0/migration/code/verify":
					verifications++
					if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
						t.Error("fresh verification forwarded a trusted requestor or cookie")
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": consumerMigrationAlias, "src_x_uid": strings.Repeat("c", 32), "migration_token": consumerMigrationToken})
				case "/v1.0/migration":
					completions++
					var fields map[string]string
					if json.NewDecoder(r.Body).Decode(&fields) != nil || len(fields) != 4 || fields["token"] != publicToken(t, testKey(t)) || r.Header.Get("Authorization") != "" {
						t.Error("fresh completion changed fields or introduced a requestor")
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK"})
				case "/v1.0/auth/x_uid":
					queries++
					header, err := parseOAuth(r.Header.Get("Authorization"))
					if err != nil || len(header) != 1 || header["xoauth_requestor_id"] != consumerMigrationAlias {
						t.Error("post-migration requestor was not the authenticated alias")
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "x_uid": strings.Repeat("c", 32), "x_app_id": "synthetic-app"})
				default:
					t.Error("unexpected synthetic upstream route")
				}
			}, true, Options{})
			key := testKey(t)
			if test.initialized {
				initializeDevice(t, g, "synthetic-fresh-installation", "consumer-initialize", key)
			}
			beforeDevices := len(g.registry.state.Devices)
			verifyRequest := signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "consumer-verify", "", nil)
			verified := serve(g, verifyRequest)
			if verified.Code != http.StatusOK || verifications != 1 || len(g.registry.state.ConsumerMigrations) != 1 || len(g.registry.state.Devices) != beforeDevices || recordForRequestor(g.registry.state, consumerMigrationAlias) >= 0 {
				t.Fatalf("fresh verification did not retain an unbound correlation: status=%d", verified.Code)
			}
			verifyResponse(t, g, verifyRequest, verified)
			stateBytes, err := os.ReadFile(filepath.Join(settings.instanceRoot, filepath.FromSlash(registryFile)))
			if err != nil || bytes.Contains(stateBytes, []byte(consumerMigrationToken)) || bytes.Contains(stateBytes, []byte("synthetic-fresh-code")) || bytes.Contains(stateBytes, []byte("synthetic-fresh-password")) {
				t.Error("consumer correlation persisted a token or credentials")
			}
			if test.restart {
				if err := g.Close(); err != nil {
					t.Fatal(err)
				}
				restarted, err := New(settings, Options{Now: g.now})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = restarted.Close() })
				g = restarted
			}
			if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "consumer-verify", "", nil)); got.Code != http.StatusConflict || verifications != 1 {
				t.Error("consumer verification replay reached upstream")
			}
			if got := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "alias-before-completion", consumerMigrationAlias, key)); got.Code != http.StatusUnauthorized || queries != 0 {
				t.Error("verified credentials alone granted alias access")
			}
			body, _ := json.Marshal(consumerCompleteBody(t))
			request := signedRequest(t, g, "POST", "/v1.0/migration", body, "consumer-complete", "", nil)
			completed := serve(g, request)
			if completed.Code != http.StatusOK || completions != 1 || len(g.registry.state.ConsumerMigrations) != 0 || len(g.registry.state.Devices) != 1 || recordForRequestor(g.registry.state, consumerMigrationAlias) != 0 {
				t.Fatalf("fresh completion did not pin the installation: status=%d", completed.Code)
			}
			verifyResponse(t, g, request, completed)
			public, _ := parsePublicToken(publicToken(t, key))
			if g.registry.state.Devices[0].PublicKeyDER != public || g.registry.state.Devices[0].Pending != nil {
				t.Error("completion replaced the pinned key or retained a pending alias")
			}
			if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "consumer-complete", "", nil)); got.Code != http.StatusConflict || completions != 1 {
				t.Error("completion packet replay reached upstream")
			}
			if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "consumed-token-new-nonce", "", nil)); got.Code != http.StatusUnauthorized || completions != 1 {
				t.Error("consumed consumer token was reused with a fresh nonce")
			}
			if got := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "consumer-read-refused", "", nil)); got.Code != http.StatusUnauthorized || queries != 0 {
				t.Error("consumer HMAC gained account access after completion")
			}
			if got := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "rsa-read-after-completion", consumerMigrationAlias, key)); got.Code != http.StatusOK || queries != 1 {
				t.Error("completed alias did not authenticate with its pinned RSA key")
			}
			if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "consumer-can-reserve-bound-alias-after-credentials", "", nil)); got.Code != http.StatusOK || len(g.registry.state.ConsumerMigrations) != 1 || recordForRequestor(g.registry.state, consumerMigrationAlias) != 0 {
				t.Error("credential-verified reservation changed existing account ownership")
			}
		})
	}
}

func TestConsumerMigrationRejectsUnverifiedOrMalformedTransitions(t *testing.T) {
	for _, test := range []struct {
		name           string
		verify, expire bool
		change         func(map[string]string)
		status         int
	}{
		{"no-verification", false, false, nil, http.StatusUnauthorized},
		{"expired-verification", true, true, nil, http.StatusUnauthorized},
		{"wrong-token", true, false, func(f map[string]string) { f["migration_token"] = "unverified-token" }, http.StatusUnauthorized},
		{"wrong-alias", true, false, func(f map[string]string) { f["src_uuid"] = "lilypad-" + strings.Repeat("d", 32) }, http.StatusUnauthorized},
		{"missing-device", true, false, func(f map[string]string) { delete(f, "device_id") }, http.StatusBadRequest},
		{"empty-device", true, false, func(f map[string]string) { f["device_id"] = "" }, http.StatusBadRequest},
		{"missing-public-key", true, false, func(f map[string]string) { delete(f, "token") }, http.StatusBadRequest},
		{"malformed-public-key", true, false, func(f map[string]string) { f["token"] = "invalid-public-key" }, http.StatusBadRequest},
		{"consumer-destination-refused", true, false, func(f map[string]string) { f["dst_uuid"] = "untrusted-destination" }, http.StatusBadRequest},
		{"unknown-field", true, false, func(f map[string]string) { f["extra"] = "unsupported" }, http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := int64(1806441600)
			completions := 0
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1.0/migration" {
					completions++
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": consumerMigrationAlias, "src_x_uid": strings.Repeat("c", 32), "migration_token": consumerMigrationToken})
			}, true, Options{Now: func() time.Time { return time.Unix(now, 0) }})
			if test.verify {
				if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "consumer-check", "", nil)); got.Code != http.StatusOK {
					t.Fatal("synthetic verification failed")
				}
			}
			if test.expire {
				now += timestampWindow
			}
			fields := consumerCompleteBody(t)
			if test.change != nil {
				test.change(fields)
			}
			body, _ := json.Marshal(fields)
			got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "invalid-consumer-completion", "", nil))
			if got.Code != test.status || completions != 0 || len(g.registry.state.Devices) != 0 || recordForRequestor(g.registry.state, consumerMigrationAlias) >= 0 {
				t.Fatalf("invalid completion changed identity or reached upstream: status=%d, expected=%d", got.Code, test.status)
			}
		})
	}
}

func TestConsumerMigrationDoesNotExtendAccountAuthentication(t *testing.T) {
	for _, test := range []struct{ method, path string }{
		{"POST", "/v1.0/auth/authorize"},
		{"GET", "/v1.0/auth/x_uid"},
		{"POST", "/v1.0/auth/x_uid"},
		{"GET", "/v1.0/payment/balance"},
		{"GET", "/v1.0/payment/history"},
		{"GET", "/v1.0/payment/productlist"},
	} {
		t.Run(test.method+test.path, func(t *testing.T) {
			g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("consumer account request reached upstream") }, true, Options{})
			if got := serve(g, signedRequest(t, g, test.method, test.path, nil, "consumer-account-refused", "", nil)); got.Code != http.StatusUnauthorized {
				t.Errorf("consumer account request status=%d", got.Code)
			}
		})
	}
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("disabled migration reached upstream") }, false, Options{})
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "disabled-consumer-migration", "", nil)); got.Code != http.StatusNotFound {
		t.Error("consumer migration bypassed the explicit flag")
	}
}

func TestConsumerMigrationRetainsSignatureAndClockChecks(t *testing.T) {
	for _, name := range []string{"changed-body", "wrong-secret", "old-clock", "future-clock", "extra-requestor", "extra-as-hash"} {
		t.Run(name, func(t *testing.T) {
			g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("invalid consumer signature reached upstream") }, true, Options{})
			r := signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "invalid-consumer-signature", "", nil)
			if name == "changed-body" {
				r.Body = io.NopCloser(strings.NewReader(`{"migration_code":"altered","migration_password":"synthetic-fresh-password"}`))
			} else {
				values, err := parseOAuth(r.Header.Get("Authorization"))
				if err != nil {
					t.Fatal(err)
				}
				secret := fixtureSecret
				switch name {
				case "wrong-secret":
					secret = "unrelated-synthetic-secret"
				case "old-clock":
					values["oauth_timestamp"] = strconv.FormatInt(g.now().Unix()-timestampWindow-1, 10)
				case "future-clock":
					values["oauth_timestamp"] = strconv.FormatInt(g.now().Unix()+timestampWindow+1, 10)
				case "extra-requestor":
					values["xoauth_requestor_id"] = "untrusted-requestor"
				case "extra-as-hash":
					values["xoauth_as_hash"] = "untrusted-as-hash"
				}
				values["oauth_signature"], err = hmacSignature(r.Method, fixtureOrigin+r.URL.RequestURI(), values, secret)
				if err != nil {
					t.Fatal(err)
				}
				header, err := oauthHeader(values)
				if err != nil {
					t.Fatal(err)
				}
				r.Header.Set("Authorization", header)
			}
			if got := serve(g, r); got.Code != http.StatusUnauthorized || len(g.registry.state.ConsumerMigrations) != 0 || len(g.registry.state.Nonces) != 0 {
				t.Errorf("invalid consumer authentication changed state: status=%d", got.Code)
			}
		})
	}
}

func TestConsumerMigrationNGDoesNotPromoteOrConsumeCorrelation(t *testing.T) {
	completions := 0
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.0/migration/code/verify" {
			_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": consumerMigrationAlias, "src_x_uid": strings.Repeat("c", 32), "migration_token": consumerMigrationToken})
			return
		}
		completions++
		if completions == 1 {
			_ = json.NewEncoder(w).Encode(map[string]string{"result": "NG"})
		} else {
			_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK"})
		}
	}, true, Options{})
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "ng-verify", "", nil)); got.Code != http.StatusOK {
		t.Fatal("synthetic verification failed")
	}
	body, _ := json.Marshal(consumerCompleteBody(t))
	request := signedRequest(t, g, "POST", "/v1.0/migration", body, "ng-complete", "", nil)
	result := serve(g, request)
	if result.Code != http.StatusOK || !strings.Contains(result.Body.String(), `"NG"`) || recordForRequestor(g.registry.state, consumerMigrationAlias) >= 0 || len(g.registry.state.ConsumerMigrations) != 1 {
		t.Fatal("upstream NG promoted or lost the consumer correlation")
	}
	verifyResponse(t, g, request, result)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "ng-complete", "", nil)); got.Code != http.StatusConflict || completions != 1 {
		t.Error("NG packet nonce was not consumed")
	}
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "ng-fresh-retry", "", nil)); got.Code != http.StatusOK || completions != 2 || len(g.registry.state.ConsumerMigrations) != 0 || recordForRequestor(g.registry.state, consumerMigrationAlias) != 0 {
		t.Error("NG retry with a fresh nonce did not complete its existing installation")
	}
}

func TestConsumerAndDeviceMigrationReservationsCannotOverlap(t *testing.T) {
	for _, consumerFirst := range []bool{true, false} {
		name := "device-first"
		if consumerFirst {
			name = "consumer-first"
		}
		t.Run(name, func(t *testing.T) {
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": consumerMigrationAlias, "src_x_uid": strings.Repeat("c", 32), "migration_token": consumerMigrationToken})
			}, true, Options{})
			key := testKey(t)
			uuid := initializeDevice(t, g, "synthetic-fresh-installation", "reservation-initialize", key)
			firstRequest := signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "first-reservation", uuid, key)
			secondRequest := signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "second-reservation", "", nil)
			if consumerFirst {
				firstRequest = signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "first-reservation", "", nil)
				secondRequest = signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "second-reservation", uuid, key)
			}
			if got := serve(g, firstRequest); got.Code != http.StatusOK {
				t.Fatal("first synthetic reservation failed")
			}
			if got := serve(g, secondRequest); got.Code != http.StatusBadGateway {
				t.Error("competing verification replaced the existing reservation")
			}
			if consumerFirst {
				if len(g.registry.state.ConsumerMigrations) != 1 || g.registry.state.Devices[0].Pending != nil {
					t.Error("consumer reservation changed ownership")
				}
			} else if len(g.registry.state.ConsumerMigrations) != 0 || g.registry.state.Devices[0].Pending == nil {
				t.Error("device reservation changed ownership")
			}
			if validateRegistry(g.registry.state) != nil {
				t.Error("competing verification corrupted the registry")
			}
		})
	}
}

func TestConsumerCompletionPreservesUnrelatedDeviceReservation(t *testing.T) {
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": consumerMigrationAlias, "src_x_uid": strings.Repeat("c", 32), "migration_token": consumerMigrationToken})
	}, true, Options{})
	initializeDevice(t, g, "synthetic-fresh-installation", "unrelated-reservation-initialize", testKey(t))
	next := g.registry.snapshot()
	next.Devices[0].Pending = &pendingMigration{Alias: "lilypad-" + strings.Repeat("d", 32), TokenSHA256: strings.Repeat("e", 64)}
	if err := g.registry.commit(next); err != nil {
		t.Fatal(err)
	}
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "unrelated-consumer-verify", "", nil)); got.Code != http.StatusOK {
		t.Fatal("synthetic consumer verification failed")
	}
	body, _ := json.Marshal(consumerCompleteBody(t))
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "unrelated-consumer-complete", "", nil)); got.Code != http.StatusOK {
		t.Fatal("synthetic consumer completion failed")
	}
	if g.registry.state.Devices[0].Pending == nil || g.registry.state.Devices[0].Pending.Alias != "lilypad-"+strings.Repeat("d", 32) {
		t.Error("consumer completion removed an unrelated device reservation")
	}
}

func TestConsumerMigrationRegistryRejectsInvalidReservations(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, true, Options{})
	initializeDevice(t, g, "registry-consumer-installation", "registry-consumer-initialize", testKey(t))
	valid := consumerMigration{Alias: consumerMigrationAlias, TokenSHA256: strings.Repeat("f", 64), Expires: g.now().Unix() + timestampWindow}
	for _, test := range []struct {
		name   string
		change func(*registryState)
	}{
		{"malformed-alias", func(s *registryState) { s.ConsumerMigrations[0].Alias = "untrusted-alias" }},
		{"malformed-token-digest", func(s *registryState) { s.ConsumerMigrations[0].TokenSHA256 = "untrusted-token" }},
		{"invalid-expiry", func(s *registryState) { s.ConsumerMigrations[0].Expires = 0 }},
		{"duplicate-alias", func(s *registryState) {
			duplicate := valid
			duplicate.TokenSHA256 = strings.Repeat("e", 64)
			s.ConsumerMigrations = append(s.ConsumerMigrations, duplicate)
		}},
		{"duplicate-token", func(s *registryState) {
			duplicate := valid
			duplicate.Alias = "lilypad-" + strings.Repeat("d", 32)
			s.ConsumerMigrations = append(s.ConsumerMigrations, duplicate)
		}},
		{"bound-alias-conflict", func(s *registryState) { s.Devices[0].Aliases = []string{consumerMigrationAlias} }},
		{"device-reservation-conflict", func(s *registryState) {
			s.Devices[0].Pending = &pendingMigration{Alias: consumerMigrationAlias, TokenSHA256: strings.Repeat("e", 64)}
		}},
		{"ledger-limit", func(s *registryState) { s.ConsumerMigrations = make([]consumerMigration, maxConsumerMigrations+1) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			next := g.registry.snapshot()
			next.ConsumerMigrations = []consumerMigration{valid}
			if validateRegistry(next) != nil {
				t.Fatal("valid consumer reservation rejected")
			}
			test.change(&next)
			if validateRegistry(next) == nil {
				t.Error("invalid consumer reservation accepted")
			}
		})
	}
	next := g.registry.snapshot()
	next.ConsumerMigrations = []consumerMigration{valid}
	if err := g.registry.commit(next); err != nil {
		t.Fatal(err)
	}
	copy := g.registry.snapshot()
	copy.ConsumerMigrations[0].Alias = "altered-copy"
	if g.registry.state.ConsumerMigrations[0].Alias != consumerMigrationAlias {
		t.Error("registry snapshot shared mutable consumer reservations")
	}
}
