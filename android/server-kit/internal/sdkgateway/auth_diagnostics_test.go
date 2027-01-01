package sdkgateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestAuthenticationFailureDiagnosticsPreserveHTTPAndRegistry(t *testing.T) {
	var events []Event
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {
		t.Error("rejected authentication reached upstream")
	}, false, Options{Observer: func(event Event) { events = append(events, event) }})
	key := testKey(t)
	uuid := initializeDevice(t, g, "diagnostic-synthetic-device", "diagnostic-initialize", key)
	before, err := json.Marshal(g.registry.state)
	if err != nil {
		t.Fatal(err)
	}
	const unsupportedAlgorithm = "UNTRUSTED-ALGORITHM-DIAGNOSTIC-VALUE"
	const unexpectedInput = "synthetic-input-never-log"
	canonicalWrongSignature := base64.StdEncoding.EncodeToString(make([]byte, 256))
	tests := []struct {
		name      string
		consumer  bool
		code      authFailureCode
		algorithm string
		mutate    func(*http.Request, map[string]string)
	}{
		{"missing header", false, authHeaderCountInvalid, "", func(r *http.Request, _ map[string]string) { r.Header.Del("Authorization") }},
		{"duplicate header", false, authHeaderCountInvalid, "", func(r *http.Request, _ map[string]string) { r.Header.Add("Authorization", unexpectedInput) }},
		{"wrong scheme", false, authOAuthHeaderInvalid, "", func(r *http.Request, _ map[string]string) { r.Header.Set("Authorization", "Bearer "+unexpectedInput) }},
		{"oversized header", false, authOAuthHeaderInvalid, "", func(r *http.Request, _ map[string]string) {
			r.Header.Set("Authorization", "OAuth "+strings.Repeat("x", maxOAuthHeader))
		}},
		{"too many parsed fields", false, authOAuthParameterCountInvalid, "", func(r *http.Request, _ map[string]string) {
			r.Header.Set("Authorization", "OAuth "+strings.Repeat(`oauth_nonce="n",`, 12)+`last="n"`)
		}},
		{"unquoted value", false, authOAuthQuotedParameterInvalid, "", func(r *http.Request, _ map[string]string) {
			r.Header.Set("Authorization", "OAuth oauth_nonce="+unexpectedInput)
		}},
		{"duplicate parsed field", false, authOAuthDuplicateParameter, "", func(r *http.Request, _ map[string]string) {
			r.Header.Set("Authorization", `OAuth oauth_nonce="n",oauth_nonce="n"`)
		}},
		{"raw backslash", false, authOAuthEncodingInvalid, "", func(r *http.Request, _ map[string]string) {
			r.Header.Set("Authorization", `OAuth oauth_nonce="bad\value"`)
		}},
		{"invalid percent escape", false, authOAuthValueInvalid, "", func(r *http.Request, _ map[string]string) { r.Header.Set("Authorization", `OAuth oauth_nonce="%ZZ"`) }},
		{"decoded control character", false, authOAuthValueInvalid, "", func(r *http.Request, _ map[string]string) { r.Header.Set("Authorization", `OAuth oauth_nonce="%0A"`) }},
		{"extra parameter", false, authParameterSetInvalid, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["unexpected"] = unexpectedInput }},
		{"missing required parameter", false, authRequiredParameterMissing, "RSA-SHA1", func(_ *http.Request, values map[string]string) {
			delete(values, "oauth_nonce")
			values["unexpected"] = unexpectedInput
		}},
		{"wrong version", false, authVersionInvalid, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_version"] = unexpectedInput }},
		{"wrong consumer", false, authConsumerMismatch, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_consumer_key"] = unexpectedInput }},
		{"long nonce", false, authNonceInvalid, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_nonce"] = strings.Repeat("n", 129) }},
		{"wrong body hash", false, authBodyHashMismatch, "RSA-SHA1", func(_ *http.Request, values map[string]string) {
			values["oauth_body_hash"] = bodyHash([]byte(unexpectedInput))
		}},
		{"timestamp syntax", false, authTimestampInvalid, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_timestamp"] = unexpectedInput }},
		{"timestamp noncanonical", false, authTimestampInvalid, "RSA-SHA1", func(_ *http.Request, values map[string]string) {
			values["oauth_timestamp"] = "0" + values["oauth_timestamp"]
		}},
		{"timestamp old", false, authTimestampOutsideWindow, "RSA-SHA1", func(_ *http.Request, values map[string]string) {
			values["oauth_timestamp"] = strconv.FormatInt(g.now().Unix()-timestampWindow-1, 10)
		}},
		{"timestamp future", false, authTimestampOutsideWindow, "RSA-SHA1", func(_ *http.Request, values map[string]string) {
			values["oauth_timestamp"] = strconv.FormatInt(g.now().Unix()+timestampWindow+1, 10)
		}},
		{"signature encoding", false, authSignatureEncodingInvalid, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_signature"] = "!!!!" }},
		{"unknown algorithm", false, authAlgorithmRejected, "", func(_ *http.Request, values map[string]string) {
			values["oauth_signature_method"] = unsupportedAlgorithm
		}},
		{"HMAC on account route", false, authAlgorithmRejected, "HMAC-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_signature_method"] = "HMAC-SHA1" }},
		{"requestor unknown", false, authRequestorUnknown, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["xoauth_requestor_id"] = unexpectedInput }},
		{"AS encoding", false, authASHashEncodingInvalid, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["xoauth_as_hash"] = "!!!!" }},
		{"AS verification", false, authASHashMismatch, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["xoauth_as_hash"] = canonicalWrongSignature }},
		{"RSA request signature", false, authRSASignatureMismatch, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_signature"] = canonicalWrongSignature }},
		{"HMAC request signature", true, authHMACSignatureMismatch, "HMAC-SHA1", func(_ *http.Request, values map[string]string) {
			values["oauth_signature"] = base64.StdEncoding.EncodeToString(make([]byte, 20))
		}},
		{"RSA on consumer route", true, authAlgorithmRejected, "RSA-SHA1", func(_ *http.Request, values map[string]string) { values["oauth_signature_method"] = "RSA-SHA1" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := signedRequest(t, g, http.MethodPost, "/v1.0/auth/authorize", nil, "diagnostic-authorize", uuid, key)
			if test.consumer {
				r = signedRequest(t, g, http.MethodGet, "/v1.0/client/app/config?platform=android", nil, "diagnostic-config", "", nil)
			}
			originalHeader := r.Header.Get("Authorization")
			values, err := parseOAuth(originalHeader)
			if err != nil {
				t.Fatal("cannot parse synthetic fixture")
			}
			test.mutate(r, values)
			if r.Header.Get("Authorization") == originalHeader && len(r.Header.Values("Authorization")) == 1 {
				header, err := oauthHeader(values)
				if err != nil {
					t.Fatal("cannot encode altered synthetic fixture")
				}
				r.Header.Set("Authorization", header)
			}
			events = nil
			response := serve(g, r)
			if response.Code != http.StatusUnauthorized || response.Body.String() != "{\"result\":\"NG\",\"code\":17220,\"message\":\"Client Internal Error\"}\n" || len(response.Header()["X-GREE-Authorization"]) != 0 {
				t.Fatal("authentication diagnostics changed the HTTP rejection policy")
			}
			if len(events) != 1 || events[0].Accepted || events[0].Reason != string(test.code) || events[0].Algorithm != test.algorithm {
				t.Fatalf("wrong fixed diagnostic: %#v", events)
			}
			encoded, _ := json.Marshal(events[0])
			for _, sensitive := range []string{fixtureSecret, fixtureConsumer, "diagnostic-synthetic-device", uuid, unexpectedInput, unsupportedAlgorithm, values["oauth_signature"], values["xoauth_as_hash"]} {
				if sensitive != "" && bytes.Contains(encoded, []byte(sensitive)) {
					t.Fatal("authentication diagnostic included an input value")
				}
			}
			after, err := json.Marshal(g.registry.state)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed authentication changed registry state")
			}
		})
	}
}

func TestAuthenticationFailureMetadataRejectsUnknownValues(t *testing.T) {
	const untrusted = "synthetic-private-error-value"
	for _, err := range []error{errors.New(untrusted), &authenticationRejection{code: authFailureCode(untrusted), algorithm: untrusted}} {
		reason, algorithm := authenticationFailureMetadata(err)
		if reason != "signature-or-identity-rejected" || algorithm != "" {
			t.Fatal("unknown error escaped the finite diagnostic vocabulary")
		}
	}
	err := rejectAuthentication(authAlgorithmRejected, untrusted)
	reason, algorithm := authenticationFailureMetadata(err)
	if reason != string(authAlgorithmRejected) || algorithm != "" || strings.Contains(err.Error(), untrusted) {
		t.Fatal("authentication error exposed an unvalidated algorithm")
	}
	var events []Event
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, false, Options{Observer: func(event Event) { events = append(events, event) }})
	r := signedRequest(t, g, http.MethodGet, "/v1.0/client/app/config?platform=android", nil, "diagnostic-observer", "", nil)
	g.observe(r, untrusted, false, "fixed-test-reason")
	if len(events) != 1 || events[0].Algorithm != "" {
		t.Fatal("observer exposed an unvalidated algorithm")
	}
}

func TestAuthenticationDiagnosesInvalidRegistryKeyAndContext(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, false, Options{})
	key := testKey(t)
	uuid := initializeDevice(t, g, "diagnostic-key-device", "diagnostic-key-initialize", key)
	r := signedRequest(t, g, http.MethodPost, "/v1.0/auth/authorize", nil, "diagnostic-key-authorize", uuid, key)
	originalKey := g.registry.state.Devices[0].PublicKeyDER
	g.registry.state.Devices[0].PublicKeyDER = "synthetic-invalid-key"
	_, err := g.authenticate(r, nil, deviceAuthentication)
	g.registry.state.Devices[0].PublicKeyDER = originalKey
	if reason, algorithm := authenticationFailureMetadata(err); reason != string(authRegistryKeyInvalid) || algorithm != "RSA-SHA1" {
		t.Fatal("invalid pinned key did not produce its fixed diagnostic")
	}
	// Valid settings and route checks make this branch unreachable through HTTP;
	// test it directly so a future context failure never leaks the parser error.
	g.settings.ServerURL = "http://user@127.0.0.1:18767"
	_, err = g.authenticate(r, nil, deviceAuthentication)
	if reason, algorithm := authenticationFailureMetadata(err); reason != string(authSignatureContextInvalid) || algorithm != "RSA-SHA1" {
		t.Fatal("invalid context did not produce its fixed diagnostic")
	}
}
