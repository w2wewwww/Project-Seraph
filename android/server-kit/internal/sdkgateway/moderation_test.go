package sdkgateway

import (
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"reflect"
	"testing"
)

func TestAndroidModerationKeepsRsaClientContextAndMountedUpstreamPath(t *testing.T) {
	var requestor string
	var events []Event
	calls := 0
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		identity, err := parseOAuth(r.Header.Get("Authorization"))
		if err != nil || len(identity) != 1 || identity["xoauth_requestor_id"] != requestor ||
			r.Method != http.MethodGet || r.URL.Path != "/v1.0/moderate/keywordlist" || r.URL.RawQuery != "timestamp=0" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("X-Admin-Token") != "" {
			t.Error("Android keyword request did not preserve the fixed upstream route and authenticated identity")
		}
		_, _ = io.WriteString(w, `{"result":"OK","entry":{"timestamp":"0","keywords":[]}}`)
	}, false, Options{Observer: func(event Event) { events = append(events, event) }})
	key := testKey(t)
	requestor = initializeDevice(t, g, "android-keyword-device", "android-keyword-initialize", key)
	before := g.registry.snapshot()
	r := signedRequest(t, g, "GET", "/v1.0/moderate/keywordlist?timestamp=0", nil, "android-keyword-read", requestor, key)
	r.Header.Set("Cookie", "untrusted-cookie")
	r.Header.Set("X-Admin-Token", "untrusted-admin-value")
	w := serve(g, r)
	if w.Code != http.StatusOK || calls != 1 || r.URL.Path != "/v1.0/moderate/keywordlist" {
		t.Fatal("versioned Android keyword route failed or changed its client signing context")
	}
	verifyResponse(t, g, r, w)
	if !reflect.DeepEqual(before.Devices, g.registry.state.Devices) {
		t.Fatal("keyword read changed device keys, aliases or migration state")
	}
	last := events[len(events)-1]
	if !last.Accepted || last.Path != "/v1.0/moderate/keywordlist" || last.Algorithm != "RSA-SHA1" {
		t.Fatal("Android keyword event lost the client route or original signature method")
	}
	if serve(g, r).Code != http.StatusConflict || calls != 1 {
		t.Fatal("replayed Android keyword request reached the isolated service")
	}
}

func TestAndroidModerationRejectsCrossPolicyAndChangedSignedContexts(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("rejected Android keyword request reached upstream") }, false, Options{})
	key := testKey(t)
	requestor := initializeDevice(t, g, "android-keyword-boundary-device", "android-keyword-boundary-initialize", key)
	if serve(g, signedRequest(t, g, "GET", "/v1.0/moderate/keywordlist", nil, "keyword-consumer-on-device-route", "", nil)).Code != http.StatusUnauthorized {
		t.Error("Android keyword route accepted a consumer identity instead of the registered RSA device")
	}
	if serve(g, signedRequest(t, g, "GET", "/moderate/keywordlist", nil, "keyword-device-on-consumer-route", requestor, key)).Code != http.StatusUnauthorized {
		t.Error("legacy keyword route expanded its consumer-only signature policy")
	}
	changedPath := signedRequest(t, g, "GET", "/moderate/keywordlist?timestamp=0", nil, "keyword-path-context-change", requestor, key)
	changedPath.URL.Path = "/v1.0/moderate/keywordlist"
	if serve(g, changedPath).Code != http.StatusUnauthorized {
		t.Error("upstream path mapping happened before client signature verification")
	}
	changedQuery := signedRequest(t, g, "GET", "/v1.0/moderate/keywordlist?timestamp=0", nil, "keyword-query-context-change", requestor, key)
	changedQuery.URL.RawQuery = "timestamp=1"
	if serve(g, changedQuery).Code != http.StatusUnauthorized {
		t.Error("changed signed Android keyword query was accepted")
	}
	unsigned := signedRequest(t, g, "GET", "/v1.0/moderate/keywordlist", nil, "keyword-unsigned-device-route", requestor, key)
	unsigned.Header.Del("Authorization")
	if serve(g, unsigned).Code != http.StatusUnauthorized {
		t.Error("unsigned Android keyword request was accepted")
	}
	for _, target := range []struct{ method, path string }{
		{"POST", "/v1.0/moderate/keywordlist"},
		{"GET", "/v1.0/moderate/keywordlist/extra"},
	} {
		if serve(g, signedRequest(t, g, target.method, target.path, nil, "keyword-disabled-route-or-method", requestor, key)).Code != http.StatusNotFound {
			t.Error("Android keyword route expanded beyond its fixed GET endpoint")
		}
	}
}

func TestModerationRespectsTheShimRouterVersionMount(t *testing.T) {
	calls := 0
	mounted := http.NewServeMux()
	mounted.HandleFunc("GET /v1.0/moderate/keywordlist", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.RawQuery != "timestamp=0" {
			t.Error("mounted keyword shim lost the signed query")
		}
		_, _ = io.WriteString(w, `{"result":"OK","entry":{"timestamp":"0","keywords":[]}}`)
	})
	g, _ := fixtureGateway(t, mounted.ServeHTTP, false, Options{})
	key := testKey(t)
	requestor := initializeDevice(t, g, "mounted-keyword-device", "mounted-keyword-initialize", key)
	for _, item := range []struct {
		path      string
		nonce     string
		requestor string
		key       *rsa.PrivateKey
	}{
		{"/v1.0/moderate/keywordlist?timestamp=0", "mounted-keyword-device-read", requestor, key},
		{"/moderate/keywordlist?timestamp=0", "mounted-keyword-consumer-read", "", nil},
	} {
		r := signedRequest(t, g, "GET", item.path, nil, item.nonce, item.requestor, item.key)
		w := serve(g, r)
		if w.Code != http.StatusOK {
			t.Fatal("keyword gateway reached the shim outside its version mount")
		}
		verifyResponse(t, g, r, w)
	}
	if calls != 2 {
		t.Fatal("both authenticated keyword routes must reach the mounted shim")
	}
}

func TestModerationForwardsAuthenticatedConsumerAndSignsResponse(t *testing.T) {
	var events []Event
	calls := 0
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodGet || r.URL.Path != "/v1.0/moderate/keywordlist" || r.URL.RawQuery != "timestamp=0" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Admin-Token") != "" {
			t.Error("keyword request changed route/query or forwarded credentials")
		}
		_, _ = io.WriteString(w, `{"result":"OK","entry":{"timestamp":"0","keywords":[]}}`)
	}, false, Options{Observer: func(event Event) { events = append(events, event) }})
	r := signedRequest(t, g, "GET", "/moderate/keywordlist?timestamp=0", nil, "moderation-read", "", nil)
	r.Header.Set("Cookie", "untrusted-cookie")
	r.Header.Set("X-Admin-Token", "untrusted-admin-value")
	w := serve(g, r)
	if w.Code != http.StatusOK || calls != 1 || len(g.registry.state.Devices) != 0 {
		t.Fatal("consumer keyword request did not remain a read without a device identity")
	}
	verifyResponse(t, g, r, w)
	if len(events) != 1 || events[0].Path != "/moderate/keywordlist" || !events[0].Accepted || events[0].Algorithm != "HMAC-SHA1" {
		t.Fatal("keyword outcome was not recorded as an authenticated fixed route")
	}
	if repeated := serve(g, r); repeated.Code != http.StatusConflict || calls != 1 {
		t.Fatal("keyword request replay reached the isolated service")
	}
}

func TestModerationKeepsSignatureMethodAndRouteBoundaries(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("rejected request reached upstream") }, false, Options{})
	for _, path := range []string{"/v1.0/auth/x_uid", "/v1.0/payment/balance", "/v1.0/payment/productlist"} {
		if w := serve(g, signedRequest(t, g, "GET", path, nil, "moderation-cannot-authorize-account", "", nil)); w.Code != http.StatusUnauthorized {
			t.Error("keyword consumer policy expanded to an account route")
		}
	}
	unsigned := signedRequest(t, g, "GET", "/moderate/keywordlist", nil, "moderation-unsigned", "", nil)
	unsigned.Header.Del("Authorization")
	if serve(g, unsigned).Code != http.StatusUnauthorized {
		t.Error("unsigned keyword request accepted")
	}
	changed := signedRequest(t, g, "GET", "/moderate/keywordlist?timestamp=0", nil, "moderation-query-change", "", nil)
	changed.URL.RawQuery = "timestamp=1"
	if serve(g, changed).Code != http.StatusUnauthorized {
		t.Error("changed signed keyword query accepted")
	}
	if serve(g, signedRequest(t, g, "POST", "/moderate/keywordlist", nil, "moderation-wrong-method", "", nil)).Code != http.StatusNotFound {
		t.Error("keyword route accepted a mutation method")
	}
	if serve(g, signedRequest(t, g, "GET", "/moderate/keywordlist/extra", nil, "moderation-wrong-path", "", nil)).Code != http.StatusNotFound {
		t.Error("keyword route expanded to a prefix match")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	requestor := initializeDevice(t, g, "moderation-fixture-device", "moderation-initialize", key)
	if serve(g, signedRequest(t, g, "GET", "/moderate/keywordlist", nil, "moderation-device-policy", requestor, key)).Code != http.StatusUnauthorized {
		t.Error("device identity replaced the required keyword consumer signature")
	}
}

func TestModerationRejectsMalformedTypedKeywordResponses(t *testing.T) {
	for name, body := range map[string]string{
		"missing entry":       `{"result":"OK"}`,
		"null keywords":       `{"result":"OK","entry":{"timestamp":"0","keywords":null}}`,
		"numeric timestamp":   `{"result":"OK","entry":{"timestamp":0,"keywords":[]}}`,
		"negative timestamp":  `{"result":"OK","entry":{"timestamp":"-1","keywords":[]}}`,
		"overflow timestamp":  `{"result":"OK","entry":{"timestamp":"9223372036854775808","keywords":[]}}`,
		"duplicate timestamp": `{"result":"OK","entry":{"timestamp":"0","timestamp":"1","keywords":[]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, body) }, false, Options{})
			if w := serve(g, signedRequest(t, g, "GET", "/moderate/keywordlist", nil, "malformed-keyword-response", "", nil)); w.Code != http.StatusBadGateway {
				t.Error("malformed isolated keyword response accepted")
			}
		})
	}
}
