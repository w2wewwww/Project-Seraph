package adminbridge

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testAdminToken = "synthetic-admin-token-for-tests"

func newTestBridge(t *testing.T, upstream http.HandlerFunc, options Options) (*Bridge, *httptest.Server) {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	options.AdminToken = testAdminToken
	options.LilypadBase = server.URL
	bridge, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	return bridge, server
}

func request(bridge *Bridge, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:18767"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("X-Tool-Token", token)
	}
	w := httptest.NewRecorder()
	bridge.ServeHTTP(w, r)
	return w
}

func TestLoginValidatesUpstreamAndIssuesIndependentSession(t *testing.T) {
	bridge, _ := newTestBridge(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/admin/lottery-shops" || r.Header.Get("X-Admin-Token") != testAdminToken {
			t.Error("wrong upstream probe")
		}
		_, _ = io.WriteString(w, `{"ok":true,"shops":[]}`)
	}, Options{})
	if got := request(bridge, "POST", "/api/login", "", `{"token":"wrong"}`); got.Code != 401 {
		t.Fatalf("wrong token: %d", got.Code)
	}
	if got := request(bridge, "GET", "/api/pools", testAdminToken, ""); got.Code != 401 {
		t.Fatalf("raw admin token authorized browser session: %d", got.Code)
	}
	result := request(bridge, "POST", "/api/login", "", `{"token":"`+testAdminToken+`"}`)
	var response struct {
		Token string `json:"token"`
	}
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &response) != nil || len(response.Token) != 64 || response.Token == testAdminToken {
		t.Fatalf("invalid session response: %d", result.Code)
	}
	if got := request(bridge, "GET", "/api/pools", response.Token, ""); got.Code != 200 {
		t.Fatalf("session rejected: %d", got.Code)
	}
	request(bridge, "POST", "/api/logout", response.Token, "")
	if got := request(bridge, "GET", "/api/pools", response.Token, ""); got.Code != 401 {
		t.Fatalf("logged-out session accepted: %d", got.Code)
	}
}

func TestLoginFailsClosedWhenUpstreamRejectsCredential(t *testing.T) {
	bridge, _ := newTestBridge(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(401) }, Options{})
	result := request(bridge, "POST", "/api/login", "", `{"token":"`+testAdminToken+`"}`)
	if result.Code != 502 || len(bridge.sessions) != 0 {
		t.Fatalf("upstream failure minted session: %d", result.Code)
	}
}

func TestRouteMappingsPreserveQueryAndBodyAndDoNotForwardBrowserSecrets(t *testing.T) {
	for _, candidate := range routes {
		t.Run(candidate.method+candidate.path, func(t *testing.T) {
			bridge, _ := newTestBridge(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != candidate.method || r.URL.Path != candidate.upstream || r.URL.RawQuery != "userId=42&label=a%2Fb" {
					t.Errorf("mapping lost: %s %s", r.Method, r.URL.String())
				}
				if r.Header.Get("X-Admin-Token") != testAdminToken || r.Header.Get("X-Tool-Token") != "" || r.Header.Get("Cookie") != "" {
					t.Error("credential boundary failed")
				}
				body, _ := io.ReadAll(r.Body)
				if string(body) != `{"mode":"open"}` {
					t.Errorf("body lost: %q", body)
				}
				w.WriteHeader(409)
				_, _ = io.WriteString(w, `{"error":"synthetic conflict"}`)
			}, Options{})
			token, err := bridge.issueSession()
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(candidate.method, "http://127.0.0.1:18767"+candidate.path+"?userId=42&label=a%2Fb", strings.NewReader(`{"mode":"open"}`))
			r.Header.Set("X-Tool-Token", token)
			r.Header.Set("Cookie", "synthetic=browser-only")
			w := httptest.NewRecorder()
			bridge.ServeHTTP(w, r)
			if w.Code != 409 || !strings.Contains(w.Body.String(), "synthetic conflict") || w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("upstream status/body lost: %d", w.Code)
			}
		})
	}
}

func TestSessionsExpireAndConcurrentUseIsSafe(t *testing.T) {
	now := time.Unix(1700000000, 0)
	bridge, _ := newTestBridge(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) }, Options{Now: func() time.Time { return now }, SessionTTL: time.Minute})
	token, err := bridge.issueSession()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if !bridge.authorized(token) {
				t.Error("active session rejected")
			}
		}()
	}
	wg.Wait()
	now = now.Add(time.Minute)
	if bridge.authorized(token) || len(bridge.sessions) != 0 {
		t.Error("expired session retained")
	}
}

func TestClientClockIsReadOnlySanitizedAndUsesDistinctRealTime(t *testing.T) {
	bridge, _ := newTestBridge(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/admin/server-clock" || r.Header.Get("X-Admin-Token") != testAdminToken {
			t.Error("invalid clock forwarding")
		}
		_, _ = io.WriteString(w, `{"ok":true,"schemaVersion":1,"mode":"adjusted","nowUnixMs":1700000090123,"realUnixMs":1700000000123,"offsetSeconds":90,"revision":4,"adminToken":"must-never-reach-client","persistent":true}`)
	}, Options{})
	result := request(bridge, "GET", "/api/client/server-clock", "", "")
	var clock ClientClock
	if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &clock) != nil || clock.RealUnixMs != 1700000000123 || clock.NowUnixMs != 1700000090123 || clock.RealUnix != 1700000000 || clock.Revision != 4 {
		t.Fatalf("invalid client clock: %s", result.Body.String())
	}
	if strings.Contains(result.Body.String(), "adminToken") || strings.Contains(result.Body.String(), "persistent") || result.Header().Get("Cache-Control") != "no-store" {
		t.Error("clock leaked unrelated server fields or was cached")
	}
	if request(bridge, "POST", "/api/client/server-clock", "", `{"mode":"realtime"}`).Code != 405 {
		t.Error("client clock accepted edit")
	}
	if request(bridge, "POST", "/api/server-clock", "", `{"mode":"realtime"}`).Code != 401 {
		t.Error("admin clock accepted anonymous edit")
	}
}

func TestInvalidClockDoesNotReturnAUsableSample(t *testing.T) {
	for _, body := range []string{`{`, `{"ok":true,"schemaVersion":2}`, `{"ok":true,"schemaVersion":1,"mode":"realtime","realUnixMs":0,"nowUnixMs":1}`} {
		bridge, _ := newTestBridge(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }, Options{})
		if request(bridge, "GET", "/api/client/server-clock", "", "").Code != 502 {
			t.Errorf("bad clock accepted: %q", body)
		}
	}
}

func TestHealthChecksDependencyReadiness(t *testing.T) {
	for _, status := range []int{200, 503} {
		bridge, _ := newTestBridge(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/readyz" || r.Header.Get("X-Admin-Token") != "" {
				t.Error("invalid health probe")
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "ok")
		}, Options{})
		expected := 200
		if status != 200 {
			expected = 503
		}
		if got := request(bridge, "GET", "/api/health", "", ""); got.Code != expected {
			t.Errorf("health status = %d, want %d", got.Code, expected)
		}
	}
}

func TestRefusesCrossOriginHostRebindingAndOversizedWrites(t *testing.T) {
	bridge, _ := newTestBridge(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) }, Options{MaxBodyBytes: 8})
	token, _ := bridge.issueSession()
	if request(bridge, "POST", "/api/exchange-override", token, "123456789").Code != 413 {
		t.Error("oversized request accepted")
	}
	for _, pair := range [][2]string{{"evil.example", ""}, {"127.0.0.1:18767", "http://evil.example"}, {"127.0.0.1:18767", "null"}} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:18767/api/health", nil)
		r.Host = pair[0]
		r.Header.Set("Origin", pair[1])
		w := httptest.NewRecorder()
		bridge.ServeHTTP(w, r)
		if w.Code != 403 {
			t.Errorf("untrusted origin accepted: %v", pair)
		}
	}
}

func TestNeverFollowsAnUpstreamRedirectWithAdminCredential(t *testing.T) {
	redirected := false
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { redirected = true; w.WriteHeader(200) }))
	defer other.Close()
	bridge, _ := newTestBridge(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, 302) }, Options{})
	if request(bridge, "GET", "/api/client/server-clock", "", "").Code != 502 || redirected {
		t.Error("redirect followed")
	}
}

func TestOptionalSDKNamespaceKeepsAdminAuthenticationIndependent(t *testing.T) {
	called := 0
	sdk := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { called++; w.WriteHeader(418) })
	bridge, _ := newTestBridge(t, func(http.ResponseWriter, *http.Request) { t.Error("SDK request used admin upstream") }, Options{SDKHandler: sdk})
	if got := request(bridge, "POST", "/v1.0/auth/initialize", "", `{}`); got.Code != 418 || called != 1 {
		t.Error("explicit optional SDK handler was not isolated to /v1.0/")
	}
	if got := request(bridge, "GET", "/api/pools", "", ""); got.Code != 401 || called != 1 {
		t.Error("SDK mode bypassed management authentication")
	}
	disabled, _ := newTestBridge(t, func(http.ResponseWriter, *http.Request) { t.Error("disabled SDK forwarded") }, Options{})
	if got := request(disabled, "POST", "/v1.0/auth/initialize", "", `{}`); got.Code != 404 {
		t.Error("SDK protocol was enabled by default")
	}
	r := httptest.NewRequest("POST", "http://127.0.0.1:18767/v1.0/auth/initialize", strings.NewReader(`{}`))
	r.Header.Set("Origin", "http://evil.example")
	w := httptest.NewRecorder()
	bridge.ServeHTTP(w, r)
	if w.Code != 403 || called != 1 {
		t.Error("optional SDK route weakened the bridge origin check")
	}
}
