package sdkgateway

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSDKResponseHeaderPreservesJavaWireParsing(t *testing.T) {
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {
		t.Error("device initialization reached upstream")
	}, false, Options{})
	server := httptest.NewServer(g)
	defer server.Close()
	connection, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal("cannot open disposable SDK wire fixture")
	}
	defer connection.Close()
	_ = connection.SetDeadline(time.Now().Add(3 * time.Second))
	body, _ := json.Marshal(map[string]string{"device_id": "wire-fixture", "token": publicToken(t, testKey(t))})
	request := signedRequest(t, g, "POST", "/v1.0/auth/initialize", body, "wire-header-nonce", "", nil)
	if request.Write(connection) != nil {
		t.Fatal("cannot send disposable SDK wire fixture")
	}
	reader := bufio.NewReader(connection)
	status, err := reader.ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 200 ") {
		t.Fatal("SDK wire initialization was rejected")
	}
	fields := 0
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal("truncated SDK wire header")
		}
		if line == "\r\n" {
			break
		}
		name, value, present := strings.Cut(line, ":")
		if !present || !strings.EqualFold(name, "X-GREE-Authorization") {
			continue
		}
		fields++
		if name != "X-GREE-Authorization" {
			t.Error("SDK case-sensitive response lookup cannot find the wire field")
		}
		value = strings.TrimSpace(value)
		parts := strings.Split(value, " ") // The assessed SignedRequest requires exactly two parts.
		if len(parts) != 2 || parts[0] != "OAuth" {
			t.Error("SDK single-space parser cannot read the complete OAuth parameters")
		}
		parameters, err := parseOAuth(value)
		if err != nil || parameters["oauth_signature"] == "" || parameters["oauth_nonce"] == "" {
			t.Fatal("SDK wire response lost its signature or replay context")
		}
		expected, err := hmacSignature("POST", fixtureOrigin+"/v1.0/auth/initialize", parameters, fixtureSecret)
		if err != nil || expected != parameters["oauth_signature"] {
			t.Error("SDK wire response signature does not match the client-facing context")
		}
	}
	if fields != 1 {
		t.Error("SDK response must contain one unambiguous signature field")
	}
}
