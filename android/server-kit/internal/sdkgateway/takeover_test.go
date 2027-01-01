package sdkgateway

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const takeoverAlias = "lilypad-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const unrelatedAlias = "lilypad-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
const takeoverToken = "public-synthetic-takeover-token"
const newInstallation = "synthetic-new-takeover-installation"

func takeoverResponse(w http.ResponseWriter) {
	_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": takeoverAlias, "src_x_uid": strings.Repeat("a", 32), "migration_token": takeoverToken})
}
func seedTakeoverOwner(t *testing.T, g *Gateway) string {
	t.Helper()
	u := initializeDevice(t, g, "synthetic-old-installation", "seed-old", testKey(t))
	n := g.registry.snapshot()
	n.Devices[0].Aliases = []string{takeoverAlias, unrelatedAlias}
	if e := g.registry.commit(n); e != nil {
		t.Fatal(e)
	}
	return u
}
func takeoverBody(t *testing.T, k *rsa.PrivateKey) []byte {
	t.Helper()
	b, e := json.Marshal(map[string]string{"src_uuid": takeoverAlias, "migration_token": takeoverToken, "device_id": newInstallation, "token": publicToken(t, k)})
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestCredentialVerifiedTakeoverPreservesOwnerUntilFinalSuccess(t *testing.T) {
	for _, mode := range []string{"fresh-consumer", "initialized-consumer", "restart-reservation", "rsa-destination"} {
		t.Run(mode, func(t *testing.T) {
			completions := 0
			g, settings := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1.0/migration/code/verify":
					takeoverResponse(w)
				case "/v1.0/migration":
					completions++
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK"})
				case "/v1.0/auth/x_uid":
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "x_uid": strings.Repeat("a", 32), "x_app_id": "synthetic-app"})
				default:
					t.Error("unexpected takeover fixture route")
				}
			}, true, Options{})
			oldUUID := seedTakeoverOwner(t, g)
			oldKey := g.registry.state.Devices[0].PublicKeyDER
			newKey, e := rsa.GenerateKey(rand.Reader, 2048)
			if e != nil {
				t.Fatal(e)
			}
			dst := ""
			if mode != "fresh-consumer" {
				dst = initializeDevice(t, g, newInstallation, "seed-new", newKey)
			}
			who := ""
			var signer *rsa.PrivateKey
			if mode == "rsa-destination" {
				who = dst
				signer = newKey
			}
			req := signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "takeover-verify", who, signer)
			got := serve(g, req)
			if got.Code != 200 || recordForRequestor(g.registry.state, takeoverAlias) != 0 {
				t.Fatalf("verification moved/failed old owner: %d", got.Code)
			}
			verifyResponse(t, g, req, got)
			if mode == "rsa-destination" {
				p := g.registry.state.Devices[1].Pending
				if p == nil || p.SourceOwnerUUID != oldUUID || p.Expires <= g.now().Unix() {
					t.Fatal("missing source-owner proof")
				}
			} else if len(g.registry.state.ConsumerMigrations) != 1 || g.registry.state.ConsumerMigrations[0].SourceOwnerUUID != oldUUID {
				t.Fatal("consumer proof missing owner")
			}
			data, e := os.ReadFile(filepath.Join(settings.instanceRoot, filepath.FromSlash(registryFile)))
			if e != nil {
				t.Fatal(e)
			}
			if bytes.Contains(data, []byte(takeoverToken)) || bytes.Contains(data, []byte("synthetic-fresh-password")) {
				t.Fatal("token or credentials persisted")
			}
			if x := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "new-before", takeoverAlias, newKey)); x.Code != 401 {
				t.Fatal("verification granted new key account access")
			}
			if mode == "restart-reservation" {
				if e := g.Close(); e != nil {
					t.Fatal(e)
				}
				n, e := New(settings, Options{Now: g.now})
				if e != nil {
					t.Fatal(e)
				}
				t.Cleanup(func() { _ = n.Close() })
				g = n
			}
			body := takeoverBody(t, newKey)
			if mode == "rsa-destination" {
				var f map[string]string
				_ = json.Unmarshal(body, &f)
				f["dst_uuid"] = dst
				body, _ = json.Marshal(f)
			}
			final := signedRequest(t, g, "POST", "/v1.0/migration", body, "takeover-final", who, signer)
			done := serve(g, final)
			if done.Code != 200 || completions != 1 || recordForRequestor(g.registry.state, takeoverAlias) != 1 {
				t.Fatalf("takeover final=%d completions=%d", done.Code, completions)
			}
			verifyResponse(t, g, final, done)
			if g.registry.state.Devices[0].UUID != oldUUID || g.registry.state.Devices[0].PublicKeyDER != oldKey || recordForRequestor(g.registry.state, unrelatedAlias) != 0 {
				t.Fatal("unrelated old identity changed")
			}
			if len(g.registry.state.ConsumerMigrations) != 0 || g.registry.state.Devices[1].Pending != nil {
				t.Fatal("proof not consumed")
			}
			if x := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "old-after", takeoverAlias, testKey(t))); x.Code != 401 {
				t.Fatal("old key retained migrated alias")
			}
			if x := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "new-after", takeoverAlias, newKey)); x.Code != 200 {
				t.Fatal("new key cannot authenticate alias")
			}
			if x := serve(g, signedRequest(t, g, "GET", "/v1.0/auth/x_uid", nil, "consumer-after", takeoverAlias, nil)); x.Code != 401 {
				t.Fatal("HMAC gained account read")
			}
			if x := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "takeover-final", who, signer)); x.Code != 409 || completions != 1 {
				t.Fatal("packet replay reached upstream")
			}
			if x := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "reused-token", who, signer)); x.Code != 401 || completions != 1 {
				t.Fatal("consumed token reused")
			}
			if validateRegistry(g.registry.state) != nil {
				t.Fatal("takeover invalid registry")
			}
		})
	}
}
func TestTakeoverFailuresPreserveOldAlias(t *testing.T) {
	for _, mode := range []string{"wrong-token", "wrong-alias", "expired", "source-owner-changed", "tampered-signature", "upstream-ng", "upstream-http-error", "upstream-malformed", "expires-during-upstream"} {
		t.Run(mode, func(t *testing.T) {
			now := int64(1806441600)
			completions := 0
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1.0/migration/code/verify" {
					takeoverResponse(w)
					return
				}
				completions++
				switch mode {
				case "upstream-ng":
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "NG"})
				case "upstream-http-error":
					w.WriteHeader(503)
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "NG"})
				case "upstream-malformed":
					_, _ = w.Write([]byte("not-json"))
				case "expires-during-upstream":
					now += timestampWindow
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK"})
				default:
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK"})
				}
			}, true, Options{Now: func() time.Time { return time.Unix(now, 0) }})
			seedTakeoverOwner(t, g)
			initializeDevice(t, g, newInstallation, "seed-new", testKey(t))
			if x := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "reserve", "", nil)); x.Code != 200 {
				t.Fatal("verification failed")
			}
			var f map[string]string
			_ = json.Unmarshal(takeoverBody(t, testKey(t)), &f)
			want := 401
			calls := 0
			owner := 0
			switch mode {
			case "wrong-token":
				f["migration_token"] = "unverified-token"
			case "wrong-alias":
				f["src_uuid"] = unrelatedAlias
			case "expired":
				now += timestampWindow
			case "source-owner-changed":
				g.registry.state.Devices[0].Aliases = []string{unrelatedAlias}
				g.registry.state.Devices[1].Aliases = []string{takeoverAlias}
				owner = 1
			case "upstream-ng":
				want = 200
				calls = 1
			case "upstream-http-error":
				want = 503
				calls = 1
			case "upstream-malformed", "expires-during-upstream":
				want = 502
				calls = 1
			}
			body, _ := json.Marshal(f)
			req := signedRequest(t, g, "POST", "/v1.0/migration", body, "invalid-final", "", nil)
			if mode == "tampered-signature" {
				req.Header.Set("Authorization", strings.Replace(req.Header.Get("Authorization"), "oauth_signature=", "untrusted_signature=", 1))
			}
			x := serve(g, req)
			if x.Code != want || completions != calls || recordForRequestor(g.registry.state, takeoverAlias) != owner || recordForRequestor(g.registry.state, unrelatedAlias) != 0 {
				t.Fatalf("mode=%s status=%d calls=%d", mode, x.Code, completions)
			}
			if mode == "upstream-ng" {
				if x := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", body, "invalid-final", "", nil)); x.Code != 409 || completions != 1 {
					t.Fatal("NG replay reused nonce")
				}
				if len(g.registry.state.ConsumerMigrations) != 1 {
					t.Fatal("NG discarded proof")
				}
			}
		})
	}
}
func TestTakeoverVerificationNGNeverCreatesOwnerProof(t *testing.T) {
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "NG", "message": "synthetic"})
	}, true, Options{})
	seedTakeoverOwner(t, g)
	x := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "invalid-credentials", "", nil))
	if x.Code != 200 || len(g.registry.state.ConsumerMigrations) != 0 || recordForRequestor(g.registry.state, takeoverAlias) != 0 {
		t.Fatal("invalid credentials created proof")
	}
}

func TestConcurrentTakeoverCompletionCommitsExactlyOnce(t *testing.T) {
	completions := 0
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1.0/migration/code/verify" {
			takeoverResponse(w)
			return
		}
		completions++
		_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK"})
	}, true, Options{})
	seedTakeoverOwner(t, g)
	if x := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", consumerVerifyBody, "concurrent-verify", "", nil)); x.Code != 200 {
		t.Fatal("verification failed")
	}
	body := takeoverBody(t, testKey(t))
	a := signedRequest(t, g, "POST", "/v1.0/migration", body, "concurrent-final-a", "", nil)
	b := signedRequest(t, g, "POST", "/v1.0/migration", body, "concurrent-final-b", "", nil)
	done := make(chan int, 2)
	start := make(chan struct{})
	go func() { <-start; done <- serve(g, a).Code }()
	go func() { <-start; done <- serve(g, b).Code }()
	close(start)
	x, y := <-done, <-done
	if !((x == 200 && y == 401) || (y == 200 && x == 401)) || completions != 1 || recordForRequestor(g.registry.state, takeoverAlias) != 1 || recordForRequestor(g.registry.state, unrelatedAlias) != 0 {
		t.Fatalf("non-atomic concurrent takeover: statuses=%d,%d completions=%d", x, y, completions)
	}
	if len(g.registry.state.ConsumerMigrations) != 0 || validateRegistry(g.registry.state) != nil {
		t.Fatal("concurrent completion corrupted registry")
	}
}
