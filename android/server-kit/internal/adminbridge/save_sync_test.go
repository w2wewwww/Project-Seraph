package adminbridge

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSaveSyncPageAndAuthenticatedRestrictedProxy(t *testing.T) {
	b, token, _, _ := editorFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/save-sync/" {
			_, _ = io.WriteString(w, `<html data-savesync-bridge="false">sync</html>`)
			return
		}
		if r.Header.Get("X-Admin-Token") != "synthetic-admin-token-only" || r.Header.Get("X-Tool-Token") != "" {
			t.Error("sync upstream credential boundary")
		}
		if r.URL.Path != "/api/admin/save-sync/status" && r.URL.Path != "/api/admin/save-sync/run" {
			t.Error("unexpected sync route", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"ok":true,"last":{"phase":"equal"}}`)
	})
	w := editorRequest(b, "", "GET", "/save-sync/", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `data-savesync-bridge="true"`) {
		t.Fatal("phone sync UI did not select local-session mode", w.Code)
	}
	w = editorRequest(b, "", "GET", "/api/save-sync/status", nil)
	if w.Code != 401 {
		t.Fatal("unauthenticated sync status allowed", w.Code)
	}
	for _, path := range []string{"/api/save-sync/status", "/api/save-sync/run"} {
		method := "GET"
		if strings.HasSuffix(path, "run") {
			method = "POST"
		}
		w = editorRequest(b, token, method, path, []byte(`{}`))
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	w = editorRequest(b, token, "POST", "/api/save-sync/commit", []byte(`{}`))
	if w.Code != 404 {
		t.Fatal("browser could access peer lease transport", w.Code)
	}
	w = editorRequest(b, token, "POST", "/api/save-sync/status", nil)
	if w.Code != 405 {
		t.Fatal("sync method restriction missing", w.Code)
	}
}
