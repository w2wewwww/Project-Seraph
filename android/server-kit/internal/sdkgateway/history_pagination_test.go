package sdkgateway

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
)

func requestWithOAuthFields(t *testing.T, g *Gateway, path, nonce, requestor string, fields map[string]string) *http.Request {
	t.Helper()
	key := testKey(t)
	r := signedRequest(t, g, http.MethodGet, path, nil, nonce, requestor, key)
	values, err := parseOAuth(r.Header.Get("Authorization"))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range fields {
		values[name] = value
	}
	context, err := baseString(r.Method, g.contextURL(r), values)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha1.Sum([]byte(context))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	values["oauth_signature"] = base64.StdEncoding.EncodeToString(sig)
	header, err := oauthHeader(values)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", header)
	return r
}

func TestHistoryOAuthPaginationCompatibilityIsConfined(t *testing.T) {
	calls := 0
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		values, err := parseOAuth(r.Header.Get("Authorization"))
		if err != nil || len(values) != 1 || values["xoauth_requestor_id"] == "" {
			t.Error("upstream received more than the verified requestor")
		}
		_, _ = io.WriteString(w, `{"result":"OK","entry":{"transactions":[]}}`)
	}, false, Options{})
	uuid := initializeDevice(t, g, "synthetic-history-install", "initialize-history", testKey(t))
	cases := []struct {
		name, path string
		fields     map[string]string
		status     int
	}{
		{"Android pair", "/v1.0/payment/history?offset=0&limit=20", map[string]string{"offset": "0", "limit": "20"}, 200},
		{"query only", "/v1.0/payment/history?offset=20&limit=20", nil, 200},
		{"offset mismatch", "/v1.0/payment/history?offset=0&limit=20", map[string]string{"offset": "1", "limit": "20"}, 401},
		{"limit mismatch", "/v1.0/payment/history?offset=0&limit=20", map[string]string{"offset": "0", "limit": "21"}, 401},
		{"missing limit", "/v1.0/payment/history?offset=0&limit=20", map[string]string{"offset": "0"}, 401},
		{"missing query", "/v1.0/payment/history", map[string]string{"offset": "0", "limit": "20"}, 401},
		{"zero limit", "/v1.0/payment/history?offset=0&limit=0", map[string]string{"offset": "0", "limit": "0"}, 401},
		{"excessive limit", "/v1.0/payment/history?offset=0&limit=101", map[string]string{"offset": "0", "limit": "101"}, 401},
		{"offset overflow", "/v1.0/payment/history?offset=2147483648&limit=20", map[string]string{"offset": "2147483648", "limit": "20"}, 401},
		{"extra query", "/v1.0/payment/history?offset=0&limit=20&other=1", map[string]string{"offset": "0", "limit": "20"}, 401},
		{"extra header", "/v1.0/payment/history?offset=0&limit=20", map[string]string{"offset": "0", "limit": "20", "other": "1"}, 401},
		{"other route", "/v1.0/payment/balance?offset=0&limit=20", map[string]string{"offset": "0", "limit": "20"}, 401},
		{"duplicate query", "/v1.0/payment/history?offset=0&offset=0&limit=20", map[string]string{"offset": "0", "limit": "20"}, 400},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := calls
			r := requestWithOAuthFields(t, g, c.path, strings.ReplaceAll(c.name, " ", "-"), uuid, c.fields)
			w := serve(g, r)
			if w.Code != c.status {
				t.Fatalf("status %d, want %d", w.Code, c.status)
			}
			if c.status == 200 {
				verifyResponse(t, g, r, w)
				if calls != before+1 || serve(g, r).Code != 409 || calls != before+1 {
					t.Fatal("accepted request lost durable replay protection")
				}
			} else if calls != before {
				t.Fatal("rejected request reached upstream")
			}
		})
	}
	r := requestWithOAuthFields(t, g, "/v1.0/payment/history?offset=0&limit=20", "changed-url", uuid, map[string]string{"offset": "0", "limit": "20"})
	r.URL.RawQuery = "offset=20&limit=20"
	if serve(g, r).Code != 401 {
		t.Fatal("changed signed URL accepted")
	}
	hmac := signedRequest(t, g, http.MethodGet, "/v1.0/payment/history?offset=0&limit=20", nil, "hmac-history", "", nil)
	if serve(g, hmac).Code != 401 {
		t.Fatal("history accepted consumer authentication")
	}
}
