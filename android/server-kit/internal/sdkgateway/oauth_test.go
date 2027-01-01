package sdkgateway

import (
	"strings"
	"testing"
)

func TestIndependentPythonHMACVector(t *testing.T) {
	values := map[string]string{"oauth_body_hash": "LiCyqkxwe5wmnt3oKBrnNkClt+c=", "oauth_nonce": "synthetic-nonce", "oauth_signature_method": "HMAC-SHA1", "oauth_timestamp": "1806441600"}
	const target = "http://127.0.0.1:18767/v1.0/client/app/config?platform=android"
	const expectedBase = "GET&http%3A%2F%2F127.0.0.1%3A18767%2Fv1.0%2Fclient%2Fapp%2Fconfig&oauth_body_hash%3DLiCyqkxwe5wmnt3oKBrnNkClt%252Bc%253D%26oauth_nonce%3Dsynthetic-nonce%26oauth_signature_method%3DHMAC-SHA1%26oauth_timestamp%3D1806441600%26platform%3Dandroid"
	context, err := baseString("GET", target, values)
	if err != nil || context != expectedBase {
		t.Fatalf("SDK context differs from independently generated Python vector: %s", context)
	}
	signature, err := hmacSignature("GET", target, values, "seraph-synthetic-only-do-not-deploy")
	if err != nil || signature != "M/AABby5WmCPSjZBF6mKXhZ27Zw=" {
		t.Fatal("HMAC differs from the public disposable independent vector")
	}
	for _, altered := range [][3]string{{"POST", target, "seraph-synthetic-only-do-not-deploy"}, {"GET", strings.Replace(target, ":18767", ":18443", 1), "seraph-synthetic-only-do-not-deploy"}, {"GET", target + "x", "seraph-synthetic-only-do-not-deploy"}, {"GET", target, "different-public-synthetic-secret"}} {
		got, _ := hmacSignature(altered[0], altered[1], values, altered[2])
		if got == signature {
			t.Error("changed context or key retained a signature")
		}
	}
}

func TestSDKRawQueryAndDefaultPortSemantics(t *testing.T) {
	values := map[string]string{"oauth_nonce": "n", "oauth_signature": "excluded"}
	for _, pair := range [][2]string{{"http://127.0.0.1:80/path", "http://127.0.0.1/path"}, {"https://127.0.0.1:443/path", "https://127.0.0.1/path"}, {"http://127.0.0.1:18767/path?a=first&a=a%2Fb&&", "http://127.0.0.1:18767/path?a=a%2Fb"}} {
		a, aerr := baseString("GET", pair[0], values)
		b, berr := baseString("GET", pair[1], values)
		if aerr != nil || berr != nil || a != b {
			t.Errorf("SDK canonicalization differs for %q / %q", pair[0], pair[1])
		}
	}
	context, err := baseString("get", "http://127.0.0.1:18767/a%2Fb?a=a%2Fb&flag&oauth_nonce=query", values)
	if err != nil || !strings.HasPrefix(context, "get&") || !strings.Contains(context, "a%252Fb") || !strings.Contains(context, "a%3Da%25252Fb") || !strings.Contains(context, "flag%3Dnull") || !strings.Contains(context, "oauth_nonce%3Dquery") {
		t.Errorf("raw query or method preservation lost: %s", context)
	}
	for _, target := range []string{"http://user@127.0.0.1/a", "http://127.0.0.1/a#fragment", "/relative"} {
		if _, err := baseString("GET", target, values); err == nil {
			t.Errorf("invalid context accepted: %q", target)
		}
	}
	if _, err := baseString("GET", "http://127.0.0.1/a", map[string]string{"oauth_signature": "only"}); err == nil {
		t.Error("signature-only context accepted")
	}
	if _, err := percent("\U0001f680"); err == nil {
		t.Error("unverified non-BMP behavior accepted")
	}
}

func TestOAuthParsingRejectsAmbiguityAndPreservesPlus(t *testing.T) {
	values, err := parseOAuth(`OAuth oauth_nonce="a+b", oauth_signature="a%2Bb%3D"`)
	if err != nil || values["oauth_nonce"] != "a+b" || values["oauth_signature"] != "a+b=" {
		t.Fatal("OAuth decoding used form-space semantics")
	}
	for _, header := range []string{"", "OAuth ", "Bearer token", `OAuth oauth_nonce="a", oauth_nonce="b"`, `OAuth oauth_nonce="%ZZ"`, `OAuth oauth_nonce="%0A"`, `OAuth oauth_nonce="bad\escape"`, "OAuth oauth_nonce=\"a\"\r\nInjected: yes", `OAuth oauth_nonce=unquoted`, `OAuth oauth_nonce=""`, `OAuth oauth_nonce="a",`} {
		if _, err := parseOAuth(header); err == nil {
			t.Errorf("malformed header accepted: %q", header)
		}
	}
}

func TestHTTPQueryBoundaryRejectsOAuthOverridesAndDuplicates(t *testing.T) {
	for _, query := range []string{"oauth_nonce=overwrite", "%6fauth_nonce=overwrite", "xoauth_requestor_id=other", "platform=a&platform=b", "platform=a&%70latform=b", "platform=%0D", "platform=%ZZ", "flag", "platform=a&", "=empty"} {
		if validateQuery(query) == nil {
			t.Errorf("ambiguous or reserved query accepted: %q", query)
		}
	}
	if validateQuery("platform=android&label=a%2Fb%2Bspace") != nil {
		t.Error("ordinary encoded query rejected")
	}
}

func TestSignedJSONHasOneInterpretation(t *testing.T) {
	for _, document := range []string{`{"device_id":"a","device_id":"b"}`, `{"p":{"x":1,"x":2}}`, `{}` + `{}`, `{"a":1,}`, string([]byte{'{', '"', 'x', '"', ':', '"', 0xff, '"', '}'})} {
		var output any
		if strictJSON([]byte(document), &output, false) == nil {
			t.Errorf("ambiguous signed JSON accepted")
		}
	}
	var valid map[string]any
	if strictJSON([]byte(`{"p":{"x":1},"a":[true,null]}`), &valid, false) != nil {
		t.Error("valid nested document rejected")
	}
}
