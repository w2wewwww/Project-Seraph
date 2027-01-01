package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"lilypad/internal/account"
	"lilypad/internal/config"
	"lilypad/internal/master"
	"lilypad/internal/sign"
)

func newExchangeTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]master.Row{
		"MasterShop": {
			{"id": 101, "label": "Shop.Ended", "name": "ended exchange", "releaseLabel": "release.ended"},
			{"id": 102, "label": "Shop.Current", "name": "current exchange", "releaseLabel": "release.default"},
		},
		"MasterLimitedExchangeShop": {{"id": 201, "label": "LimitedExchangeShop.Ended", "masterShopId": "Shop.Ended", "releaseLabel": "release.ended"}},
		"MasterSideEvent":           {{"id": 301, "label": "SideEvent.Ended", "name": "ended event", "releaseLabel": "release.ended", "limitedExchangeShopLabel": "LimitedExchangeShop.Ended"}},
		"MasterRelease":             {{"id": 401, "label": "release.ended", "openAt": "2000-01-01 00:00:00", "closeAt": "2000-01-02 00:00:00"}},
	}
	for name, rows := range files {
		raw, err := json.Marshal(map[string]any{"items": rows})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Constants.AdminToken = "fixture-token"
	cfg.Constants.ExchangeOverridesFile = filepath.Join(t.TempDir(), "exchanges.json")
	cfg.Constants.EventOverridesFile = filepath.Join(t.TempDir(), "events.json")
	return New(cfg, sign.NoopSigner{}, account.NewMemory(0), nil, md, nil), cfg.Constants.ExchangeOverridesFile
}

func exchangeAdminRequest(t *testing.T, s *Server, method, path, body string, authorized bool) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if authorized {
		req.Header.Set("X-Admin-Token", "fixture-token")
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	var response map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal("invalid admin JSON", err)
	}
	return w.Code, response
}

func TestExchangeAdminAuthenticationAndAvailability(t *testing.T) {
	s, _ := newExchangeTestServer(t)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		path := "/api/admin/exchange-shops"
		if method == http.MethodPost {
			path += "/override"
		}
		if status, _ := exchangeAdminRequest(t, s, method, path, `{}`, false); status != http.StatusUnauthorized {
			t.Fatal("unguarded exchange management", status)
		}
	}
	s.adminToken = ""
	if status, _ := exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/exchange-shops", "", false); status != http.StatusForbidden {
		t.Fatal(status)
	}
	s.adminToken = "fixture-token"
	s.master = nil
	if status, _ := exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/exchange-shops", "", true); status != http.StatusServiceUnavailable {
		t.Fatal(status)
	}
}

func TestExchangeAdminEditPersistenceAndLegacyOpeningRemoval(t *testing.T) {
	s, path := newExchangeTestServer(t)
	status, overview := exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/exchange-shops", "", true)
	if status != 200 || overview["schemaVersion"] != float64(1) || overview["open"] != float64(1) || len(overview["shops"].([]any)) != 2 {
		t.Fatal(status, overview)
	}
	status, response := exchangeAdminRequest(t, s, http.MethodPost, "/api/admin/exchange-shops/override", `{"label":"LimitedExchangeShop.Ended","mode":"open"}`, true)
	if status != 200 || response["label"] != "Shop.Ended" {
		t.Fatal(status, response)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var persisted struct {
		Overrides map[string]master.ExchangeOverride `json:"overrides"`
	}
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.Overrides["Shop.Ended"].Mode != "open" {
		t.Fatal("edit not persisted", err)
	}
	_, overview = exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/exchange-shops", "", true)
	if overview["open"] != float64(2) || overview["overridden"] != float64(1) {
		t.Fatal("new scope not exposed to plugin", overview)
	}
	if status, _ := exchangeAdminRequest(t, s, http.MethodPost, "/api/admin/exchange-shops/override", `{"label":"Shop.Ended","mode":"auto"}`, true); status != 200 {
		t.Fatal(status)
	}
	_, overview = exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/exchange-shops", "", true)
	if overview["open"] != float64(1) || overview["overridden"] != float64(0) {
		t.Fatal("auto did not restore official schedule", overview)
	}
	_, events := exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/events", "", true)
	for _, event := range events["events"].([]any) {
		if event.(map[string]any)["kind"] == "exchange" {
			t.Fatal("exchange still inherits activity scope")
		}
	}
	if status, _ := exchangeAdminRequest(t, s, http.MethodPost, "/api/admin/events/override", `{"label":"LimitedExchangeShop.Ended","mode":"open"}`, true); status != 400 {
		t.Fatal("legacy exchange force-open still accepted", status)
	}
	_, pools := exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/lottery-shops", "", true)
	if _, exists := pools["exchangeReleaseLabels"]; exists {
		t.Fatal("lottery scope still force-opens exchanges")
	}
}

func TestExchangeAdminInvalidEditsAreAtomic(t *testing.T) {
	s, _ := newExchangeTestServer(t)
	for _, body := range []string{
		`{"label":"Shop.Missing","mode":"open"}`,
		`{"label":"Shop.Ended","mode":"unknown"}`,
		`{"label":"Shop.Ended","mode":"window","openAt":"bad","closeAt":"2099-01-01 00:00:00"}`,
		`{"label":"Shop.Ended","mode":"window","openAt":"2099-01-01 00:00:00","closeAt":"2000-01-01 00:00:00"}`,
		`{"label":"Shop.Ended","mode":"open","extra":true}`,
		`{"label":"Shop.Ended","mode":"open"} {}`,
	} {
		if status, _ := exchangeAdminRequest(t, s, http.MethodPost, "/api/admin/exchange-shops/override", body, true); status != 400 {
			t.Fatal("invalid edit accepted", status)
		}
	}
	_, overview := exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/exchange-shops", "", true)
	if overview["open"] != float64(1) || overview["overridden"] != float64(0) {
		t.Fatal("rejected edit changed catalogue", overview)
	}
}

func TestExchangeAdminBrokenConfigurationDoesNotServeStaleOpening(t *testing.T) {
	s, path := newExchangeTestServer(t)
	if status, _ := exchangeAdminRequest(t, s, http.MethodPost, "/api/admin/exchange-shops/override", `{"label":"Shop.Ended","mode":"open"}`, true); status != 200 {
		t.Fatal(status)
	}
	if err := os.WriteFile(path, []byte(`{"version":9,"overrides":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	status, overview := exchangeAdminRequest(t, s, http.MethodGet, "/api/admin/exchange-shops", "", true)
	if status != 503 || overview["shops"] != nil {
		t.Fatal("stale opening served as current configuration", status, overview)
	}
}
