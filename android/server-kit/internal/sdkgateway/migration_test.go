package sdkgateway

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAndroidMigrationCompletionValidatesInstallation(t *testing.T) {
	const alias = "lilypad-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const token = "public-synthetic-android-migration-token"
	const deviceID = "synthetic-android-migration-device"
	key := testKey(t)
	expectedPublic, err := parsePublicToken(publicToken(t, key))
	if err != nil {
		t.Fatal("synthetic public-key fixture is invalid")
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("cannot create disposable second migration key")
	}
	for _, test := range []struct {
		name       string
		initialize string
		legacy     bool
		change     func(map[string]string, string)
		status     int
	}{
		{"registered-destination", "/v1.0/auth/initialize", false, nil, http.StatusOK},
		{"migration-initialized-without-destination", "/v1.0/migration/auth/initialize", false, func(fields map[string]string, _ string) { delete(fields, "dst_uuid") }, http.StatusOK},
		{"legacy-pinned-installation", "/v1.0/auth/initialize", true, nil, http.StatusOK},
		{"different-device", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { fields["device_id"] = "another-synthetic-device" }, http.StatusUnauthorized},
		{"different-public-key", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { fields["token"] = publicToken(t, otherKey) }, http.StatusUnauthorized},
		{"missing-device", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { delete(fields, "device_id") }, http.StatusBadRequest},
		{"missing-public-key", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { delete(fields, "token") }, http.StatusBadRequest},
		{"empty-device", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { fields["device_id"] = "" }, http.StatusBadRequest},
		{"malformed-public-key", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { fields["token"] = "invalid-public-key" }, http.StatusBadRequest},
		{"unknown-field", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { delete(fields, "dst_uuid"); fields["extra"] = "unsupported" }, http.StatusBadRequest},
		{"different-destination", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { fields["dst_uuid"] = "another-destination" }, http.StatusUnauthorized},
		{"unverified-token", "/v1.0/auth/initialize", false, func(fields map[string]string, _ string) { fields["migration_token"] = "unverified-token" }, http.StatusUnauthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			verifications, completions := 0, 0
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1.0/migration/code/verify":
					verifications++
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": alias, "src_x_uid": strings.Repeat("b", 32), "migration_token": token})
				case "/v1.0/migration":
					completions++
					var fields map[string]string
					if json.NewDecoder(r.Body).Decode(&fields) != nil || fields["device_id"] != deviceID || fields["token"] != publicToken(t, key) {
						t.Error("Android installation fields changed while forwarding")
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK"})
				default:
					t.Error("unexpected synthetic upstream route")
				}
			}, true, Options{})
			initialBody, _ := json.Marshal(map[string]string{"device_id": deviceID, "token": publicToken(t, key)})
			initial := serve(g, signedRequest(t, g, "POST", test.initialize, initialBody, "android-migration-initialize", "", nil))
			var initialized map[string]string
			if initial.Code != http.StatusOK || json.Unmarshal(initial.Body.Bytes(), &initialized) != nil {
				t.Fatal("synthetic migration installation did not initialize")
			}
			uuid := initialized["uuid"]
			if test.legacy {
				next := g.registry.snapshot()
				next.Devices[0].DeviceID = deviceID
				if err := g.registry.commit(next); err != nil {
					t.Fatal("cannot simulate a persisted legacy installation")
				}
			}
			verifyBody := []byte(`{"migration_code":"synthetic-code","migration_password":"synthetic-password-form"}`)
			verified := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", verifyBody, "android-migration-verify", uuid, key))
			if verified.Code != http.StatusOK || g.registry.state.Devices[0].Pending == nil {
				t.Fatal("synthetic migration did not create pending correlation")
			}
			fields := map[string]string{"src_uuid": alias, "migration_token": token, "dst_uuid": uuid, "device_id": deviceID, "token": publicToken(t, key)}
			if test.change != nil {
				test.change(fields, uuid)
			}
			completeBody, _ := json.Marshal(fields)
			request := signedRequest(t, g, "POST", "/v1.0/migration", completeBody, "android-migration-complete", uuid, key)
			result := serve(g, request)
			if result.Code != test.status || verifications != 1 {
				t.Fatalf("migration result=%d; expected=%d", result.Code, test.status)
			}
			device := g.registry.state.Devices[0]
			if test.status == http.StatusOK {
				verifyResponse(t, g, request, result)
				if completions != 1 || device.Pending != nil || recordForRequestor(g.registry.state, alias) != 0 || device.PublicKeyDER != expectedPublic {
					t.Error("verified Android migration was not promoted to its pinned key")
				}
				replay := signedRequest(t, g, "POST", "/v1.0/migration", completeBody, "android-migration-complete", uuid, key)
				if got := serve(g, replay); got.Code != http.StatusConflict || completions != 1 {
					t.Errorf("replayed Android migration status=%d, upstream completions=%d", got.Code, completions)
				}
			} else if completions != 0 || device.Pending == nil || recordForRequestor(g.registry.state, alias) >= 0 {
				t.Error("invalid Android installation changed pending migration or reached upstream")
			}
		})
	}
}

func TestCompetingMigrationAliasNeverReachesUpstreamCompletion(t *testing.T) {
	const alias = "lilypad-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const token = "public-synthetic-shared-migration-token"
	verifications, completions := 0, 0
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.0/migration/code/verify":
			verifications++
			_ = json.NewEncoder(w).Encode(map[string]string{"result": "OK", "src_uuid": alias, "src_x_uid": strings.Repeat("b", 32), "migration_token": token})
		case "/v1.0/migration":
			completions++
			_, _ = io.WriteString(w, `{"result":"OK"}`)
		default:
			t.Error("unexpected synthetic migration route")
		}
	}, true, Options{})
	key := testKey(t)
	first := initializeDevice(t, g, "migration-reservation-A", "reserve-A-fresh", key)
	second := initializeDevice(t, g, "migration-reservation-B", "reserve-B-fresh", key)
	body := []byte(`{"migration_code":"synthetic-code","migration_password":"synthetic-password-form"}`)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", body, "reserve-A-verify", first, key)); got.Code != 200 {
		t.Fatal("first synthetic migration reservation failed")
	}
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration/code/verify", body, "reserve-B-verify", second, key)); got.Code != 502 || g.registry.state.Devices[1].Pending != nil {
		t.Error("second device obtained the same pending alias")
	}
	complete := []byte(`{"src_uuid":"` + alias + `","migration_token":"` + token + `"}`)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", complete, "reserve-A-complete", first, key)); got.Code != 200 {
		t.Fatal("reserved owner could not complete migration")
	}
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", complete, "reserve-B-complete", second, key)); got.Code != 401 || verifications != 2 || completions != 1 {
		t.Error("competing device reached upstream migration completion")
	}
	// Model an old/changed pending state after A's completion. The preflight has
	// to reject it before nonce commit or upstream side effects, independently of
	// the registry's duplicate-reservation validator.
	hash := sha256.Sum256([]byte(token))
	g.registry.state.Devices[1].Pending = &pendingMigration{Alias: alias, TokenSHA256: hex.EncodeToString(hash[:])}
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/migration", complete, "reserve-B-old-state", second, key)); got.Code != 401 || completions != 1 {
		t.Error("bound alias conflict was detected only after an upstream side effect")
	}
	if validateRegistry(g.registry.state) == nil {
		t.Error("registry accepted a pending alias owned by another completed key")
	}
}
