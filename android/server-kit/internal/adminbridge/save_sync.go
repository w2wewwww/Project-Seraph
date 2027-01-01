package adminbridge

import (
	"io"
	"net/http"
	"strings"
)

// Sync UI shares the bridge's short-lived administrator login. The peer token
// is handled only by the local game server; redirects and arbitrary routes are
// never proxied from a browser request.
func (b *Bridge) serveSaveSync(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/save-sync" || r.URL.Path == "/save-sync/" {
		if !requireMethod(w, r, "GET") {
			return true
		}
		u := *b.base
		u.Path = "/save-sync/"
		u.RawQuery = ""
		req, err := http.NewRequestWithContext(r.Context(), "GET", u.String(), nil)
		if err != nil {
			upstreamError(w)
			return true
		}
		resp, err := b.client.Do(req)
		if err != nil {
			upstreamError(w)
			return true
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024+1))
		if err != nil || len(raw) > 256*1024 || resp.StatusCode != 200 || !strings.Contains(string(raw), `data-savesync-bridge="false"`) {
			upstreamError(w)
			return true
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		_, _ = w.Write([]byte(strings.Replace(string(raw), `data-savesync-bridge="false"`, `data-savesync-bridge="true"`, 1)))
		return true
	}
	if !strings.HasPrefix(r.URL.Path, "/api/save-sync/") {
		return false
	}
	if !b.authorized(r.Header.Get("X-Tool-Token")) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "not logged in"})
		return true
	}
	part := strings.TrimPrefix(r.URL.Path, "/api/save-sync/")
	method := "POST"
	switch part {
	case "status":
		method = "GET"
	case "configure", "run", "resolve":
	default:
		writeJSON(w, 404, map[string]any{"ok": false, "error": "unsupported save sync route"})
		return true
	}
	if !requireMethod(w, r, method) {
		return true
	}
	uid, ok := editorUID(r, false)
	if !ok {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "invalid selected account"})
		return true
	}
	b.editorProxy(w, r, "/api/admin/save-sync/"+part, uid, false)
	return true
}
