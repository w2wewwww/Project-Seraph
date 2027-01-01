package adminbridge

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestModerationUsesOptInSdkAuthenticationAndExactPath(t *testing.T) {
	upstream := func(http.ResponseWriter, *http.Request) { t.Fatal("moderation entered the admin proxy") }
	off, _ := newTestBridge(t, upstream, Options{})
	for _, path := range []string{"/moderate/keywordlist", "/v1.0/moderate/keywordlist"} {
		if w := request(off, "GET", path, "", ""); w.Code != http.StatusNotFound {
			t.Fatal("SDK-off bridge exposed moderation")
		}
	}
	calls := 0
	on, _ := newTestBridge(t, upstream, Options{SDKHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/moderate/keywordlist" && r.URL.Path != "/v1.0/moderate/keywordlist" || r.URL.RawQuery != "timestamp=0" {
			t.Fatal("bridge changed moderation request context")
		}
		w.WriteHeader(http.StatusUnauthorized)
	})})
	if w := request(on, "GET", "/moderate/keywordlist?timestamp=0", "", ""); w.Code != http.StatusUnauthorized || calls != 1 {
		t.Fatal("moderation bypassed SDK authentication")
	}
	if w := request(on, "GET", "/moderate/keywordlist/extra", "", ""); w.Code != http.StatusNotFound || calls != 1 {
		t.Fatal("moderation dispatch expanded beyond its fixed path")
	}
	if w := request(on, "GET", "/v1.0/moderate/keywordlist?timestamp=0", "", ""); w.Code != http.StatusUnauthorized || calls != 2 {
		t.Fatal("Android moderation bypassed SDK authentication or changed its versioned path")
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:18767/moderate/keywordlist?timestamp=0", nil)
	r.Header.Set("Origin", "https://outside.test")
	w := httptest.NewRecorder()
	on.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden || calls != 2 {
		t.Fatal("moderation weakened the local origin boundary")
	}
}
