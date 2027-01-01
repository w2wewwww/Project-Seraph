package sdkgateway

import (
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const linkedActiveReply = `{"result":"OK","model":"Android","activeTime":"2026-12-05T18:00:00+0900"}`

func TestLinkedActiveKeepsAuthenticatedIdentityAndFixedLocalPlatform(t *testing.T) {
	var requestor string
	var events []Event
	calls := 0
	g, settings := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		identity, err := parseOAuth(r.Header.Get("Authorization"))
		body, readErr := io.ReadAll(r.Body)
		if err != nil || len(identity) != 1 || identity["xoauth_requestor_id"] != requestor ||
			readErr != nil || len(body) != 0 || r.URL.RawQuery != "" ||
			r.Header.Get("X-GREE-GAMELIB") != "model=Android" || r.Header.Get("Content-Type") != "" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("X-Admin-Token") != "" || r.Header.Get("X-SDK-Secret") != "" {
			t.Error("linked-active request leaked incoming headers or changed the authenticated empty request")
		}
		if r.Method == http.MethodGet && r.URL.Path != "/v1.0/linked/active/info" ||
			r.Method == http.MethodPost && r.URL.Path != "/v1.0/linked/active/update" ||
			r.Method != http.MethodGet && r.Method != http.MethodPost {
			t.Error("linked-active request reached the wrong isolated route or method")
		}
		_, _ = io.WriteString(w, linkedActiveReply)
	}, false, Options{Observer: func(event Event) { events = append(events, event) }})
	key := testKey(t)
	requestor = initializeDevice(t, g, "linked-active-device", "linked-active-initialize", key)
	before := g.registry.snapshot()
	var updateRequest *http.Request
	for index, item := range []struct{ method, path string }{
		{"GET", "/v1.0/linked/active/info"},
		{"POST", "/v1.0/linked/active/update"},
	} {
		r := signedRequest(t, g, item.method, item.path, nil, fmt.Sprintf("linked-active-%d", index), requestor, key)
		r.Header.Set("X-GREE-GAMELIB", "model=untrusted-device&uuid=untrusted-identity")
		r.Header.Set("Cookie", "untrusted-cookie")
		r.Header.Set("X-Admin-Token", "untrusted-admin-value")
		r.Header.Set("X-SDK-Secret", "untrusted-private-value")
		w := serve(g, r)
		if w.Code != http.StatusOK || w.Body.String() != linkedActiveReply {
			t.Fatal("linked-active request did not preserve the validated root response")
		}
		verifyResponse(t, g, r, w)
		last := events[len(events)-1]
		if last.Path != item.path || last.Method != item.method || !last.Accepted || last.Algorithm != "RSA-SHA1" {
			t.Fatal("linked-active event lost its fixed client context")
		}
		if item.method == "POST" {
			updateRequest = r
		}
	}
	if calls != 2 || !reflect.DeepEqual(before.Devices, g.registry.state.Devices) {
		t.Fatal("linked-active requests changed device keys, aliases or pending migration")
	}
	if serve(g, updateRequest).Code != http.StatusConflict || calls != 2 {
		t.Fatal("replayed linked-active update reached the isolated service")
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(settings, Options{Now: g.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close() })
	if serve(restarted, updateRequest).Code != http.StatusConflict || calls != 2 {
		t.Fatal("linked-active update replay crossed a gateway restart")
	}
}

func TestLinkedActiveRequiresRsaAndExactEmptyRequestShape(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("rejected linked-active request reached upstream") }, false, Options{})
	key := testKey(t)
	requestor := initializeDevice(t, g, "linked-active-boundary-device", "linked-active-boundary-initialize", key)
	for index, item := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "/v1.0/linked/active/info", "", http.StatusNotFound},
		{"GET", "/v1.0/linked/active/update", "", http.StatusNotFound},
		{"PUT", "/v1.0/linked/active/update", "", http.StatusNotFound},
		{"POST", "/v1.0/linked/active/update/extra", "", http.StatusNotFound},
		{"GET", "/v1.0/linked/active/info?device=other", "", http.StatusBadRequest},
		{"POST", "/v1.0/linked/active/update?device=other", "", http.StatusBadRequest},
		{"GET", "/v1.0/linked/active/info", "{}", http.StatusBadRequest},
		{"POST", "/v1.0/linked/active/update", "{}", http.StatusBadRequest},
		{"POST", "/v1.0/linked/active/update", "null", http.StatusBadRequest},
		{"POST", "/v1.0/linked/active/update", " ", http.StatusBadRequest},
		{"POST", "/v1.0/payment/purchase/commit", "", http.StatusBadRequest},
		{"POST", "/v1.0/auth/clientlog", "", http.StatusNotFound},
	} {
		t.Run(fmt.Sprintf("shape-%d", index), func(t *testing.T) {
			r := signedRequest(t, g, item.method, item.path, []byte(item.body), fmt.Sprintf("linked-invalid-%d", index), requestor, key)
			if w := serve(g, r); w.Code != item.status {
				t.Fatalf("status=%d; expected=%d", w.Code, item.status)
			}
		})
	}
	for index, item := range []struct{ method, path string }{
		{"GET", "/v1.0/linked/active/info"},
		{"POST", "/v1.0/linked/active/update"},
	} {
		if serve(g, signedRequest(t, g, item.method, item.path, nil, fmt.Sprintf("linked-consumer-%d", index), "", nil)).Code != http.StatusUnauthorized {
			t.Error("linked-active route accepted an HMAC consumer without a registered RSA device")
		}
		unsigned := signedRequest(t, g, item.method, item.path, nil, fmt.Sprintf("linked-unsigned-%d", index), requestor, key)
		unsigned.Header.Del("Authorization")
		if serve(g, unsigned).Code != http.StatusUnauthorized {
			t.Error("unsigned linked-active request was accepted")
		}
		if serve(g, signedRequest(t, g, item.method, item.path, nil, fmt.Sprintf("linked-forged-%d", index), "lilypad-"+strings.Repeat("b", 32), key)).Code != http.StatusUnauthorized {
			t.Error("unregistered XUID-shaped identity reached linked-active upstream")
		}
	}
	changed := signedRequest(t, g, "GET", "/v1.0/linked/active/info", nil, "linked-changed-method", requestor, key)
	changed.Method, changed.URL.Path = "POST", "/v1.0/linked/active/update"
	if serve(g, changed).Code != http.StatusUnauthorized {
		t.Error("linked-active route used a signature from another method/path")
	}
}

func TestLinkedActiveValidatesRootFieldsAndPreservesUnboundFailure(t *testing.T) {
	for index, item := range []struct {
		name, reply string
		status      int
	}{
		{"minimal-root", linkedActiveReply, http.StatusOK},
		{"no-server-identity-required", `{"result":"OK","model":"Android","activeTime":"2026-12-05T18:00:00+0900","identifier":null,"active":"ignored-by-pinned-constructor"}`, http.StatusOK},
		{"entry-is-not-root", `{"result":"OK","entry":{"model":"Android","activeTime":"2026-12-05T18:00:00+0900"}}`, http.StatusBadGateway},
		{"missing-model", `{"result":"OK","activeTime":"2026-12-05T18:00:00+0900"}`, http.StatusBadGateway},
		{"null-model", `{"result":"OK","model":null,"activeTime":"2026-12-05T18:00:00+0900"}`, http.StatusBadGateway},
		{"number-model", `{"result":"OK","model":123,"activeTime":"2026-12-05T18:00:00+0900"}`, http.StatusBadGateway},
		{"empty-model", `{"result":"OK","model":"","activeTime":"2026-12-05T18:00:00+0900"}`, http.StatusBadGateway},
		{"missing-time", `{"result":"OK","model":"Android"}`, http.StatusBadGateway},
		{"null-time", `{"result":"OK","model":"Android","activeTime":null}`, http.StatusBadGateway},
		{"number-time", `{"result":"OK","model":"Android","activeTime":123}`, http.StatusBadGateway},
		{"invalid-time", `{"result":"OK","model":"Android","activeTime":"2026-13-05T18:00:00+0900"}`, http.StatusBadGateway},
		{"missing-zone", `{"result":"OK","model":"Android","activeTime":"2026-12-05T18:00:00"}`, http.StatusBadGateway},
		{"unbound-NG", `{"result":"NG","code":17220,"message":"Client Internal Error"}`, http.StatusOK},
	} {
		t.Run(item.name, func(t *testing.T) {
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, item.reply) }, false, Options{})
			key := testKey(t)
			requestor := initializeDevice(t, g, "linked-root-device", fmt.Sprintf("linked-root-init-%d", index), key)
			before := g.registry.snapshot()
			for routeIndex, route := range []struct{ method, path string }{{"GET", "/v1.0/linked/active/info"}, {"POST", "/v1.0/linked/active/update"}} {
				r := signedRequest(t, g, route.method, route.path, nil, fmt.Sprintf("linked-root-%d-%d", index, routeIndex), requestor, key)
				w := serve(g, r)
				if w.Code != item.status {
					t.Fatalf("status=%d; expected=%d", w.Code, item.status)
				}
				if item.status == http.StatusOK {
					if w.Body.String() != item.reply {
						t.Fatal("linked-active response was rewritten or NG was promoted to success")
					}
					verifyResponse(t, g, r, w)
				}
			}
			if !reflect.DeepEqual(before.Devices, g.registry.state.Devices) {
				t.Fatal("linked-active reply changed account, device-key or migration bindings")
			}
		})
	}
}
