package httpapi

import (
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

func TestHealthReportsMasterLoadedInMemory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "MasterReward.json")
	if err := os.WriteFile(path, []byte(`{"items":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{DataDir: dir}, sign.NoopSigner{}, account.NewMemory(0), nil, md, nil)
	if err = os.WriteFile(path, []byte(`{"items":[{"id":2}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"/healthz", "/readyz"} {
		w := httptest.NewRecorder()
		s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, route, nil))
		if w.Code != 200 || w.Body.String() != "ok" || w.Header().Get("X-Lilypad-Master-SHA256") != md.Fingerprint() || w.Header().Get("X-Lilypad-Master-Files") != "1" {
			t.Fatal("health did not report exact running master identity")
		}
		if w.Header().Get("X-Lilypad-Master-Data-SHA256") != md.Compatibility().DataSHA256 ||
			w.Header().Get("X-Lilypad-Master-Types-SHA256") != md.Compatibility().TypesSHA256 || w.Header().Get("X-Lilypad-Master-Game-Tables") != "1" {
			t.Fatal("health did not report the immutable game-data compatibility snapshot")
		}
	}
}
