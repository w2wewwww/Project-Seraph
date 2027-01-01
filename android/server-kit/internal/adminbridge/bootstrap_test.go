package adminbridge

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicMaintenanceIsSdkOptInAndMatchesAndroidWire(t *testing.T) {
	upstream := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Fatal("bootstrap request reached game/admin upstream")
		}
		_, _ = w.Write([]byte("ok"))
	}
	off, _ := newTestBridge(t, upstream, Options{})
	if result := request(off, "GET", maintenancePath, "", ""); result.Code != http.StatusNotFound {
		t.Fatal("SDK-off profile exposed bootstrap response")
	}
	sdk := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("bootstrap entered SDK authentication") })
	on, _ := newTestBridge(t, upstream, Options{SDKHandler: sdk})
	response := request(on, "GET", maintenancePath+"?t=public-fixture", "", "")
	const golden = "7a144ad28c70d7dd7d0cbd92e4e6e0151d04ac587c701f0a732e1b46d01427c25b26a3be3f977cf11660c5eec748df72f2674a7f18c0f153f4d2b5347429d0e2fbadb2508fa21a0baab131d137393a5f9f95bdd6869f07ca7dbf8543104e5cd04db73b3a62c0b62b1bf4fcc9d8"
	if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "application/octet-stream" ||
		hex.EncodeToString(response.Body.Bytes()) != golden {
		t.Fatal("public bootstrap wire differs from pinned ARM64 codec fixture")
	}
	var decoded struct {
		Enabled   bool     `json:"enabled"`
		Pass      []string `json:"pass"`
		Platforms []string `json:"target_platforms"`
	}
	if json.Unmarshal(encodeMaintenance(response.Body.Bytes()), &decoded) != nil || decoded.Enabled || decoded.Pass == nil || decoded.Platforms == nil {
		t.Fatal("decoded response did not contain the independent empty maintenance state")
	}
	if result := request(on, "POST", maintenancePath, "", "private fixture body"); result.Code != http.StatusMethodNotAllowed {
		t.Fatal("public bootstrap accepted a mutation request")
	}
	health := request(on, "GET", "/api/health", "", "")
	var status struct {
		Requests uint64 `json:"androidBootstrapMaintenanceRequests"`
	}
	if json.Unmarshal(health.Body.Bytes(), &status) != nil || status.Requests != 1 {
		t.Fatal("public request count is inaccurate")
	}
}

func TestPublicMaintenanceKeepsOriginAndExactPathBoundary(t *testing.T) {
	bridge, _ := newTestBridge(t, func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected upstream request") },
		Options{SDKHandler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("unexpected SDK request") })})
	for _, path := range []string{maintenancePath + "/extra", "/api/android/bootstrap/other"} {
		if response := request(bridge, "GET", path, "", ""); response.Code != http.StatusNotFound {
			t.Fatal("non-fixed bootstrap path was served")
		}
	}
	for _, source := range []string{"http://outside.test:18767", "http://127.0.0.1:18767"} {
		r := httptest.NewRequest("GET", source+maintenancePath, strings.NewReader(""))
		if strings.Contains(source, "127.0.0.1") {
			r.Header.Set("Origin", "https://outside.test")
		}
		w := httptest.NewRecorder()
		bridge.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal("public bootstrap relaxed the existing local origin guard")
		}
	}
}
