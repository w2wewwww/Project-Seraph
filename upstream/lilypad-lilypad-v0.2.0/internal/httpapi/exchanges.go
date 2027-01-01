package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
)

func (s *Server) exchangeAdminReady(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled"})
		return false
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return false
	}
	if s.master == nil {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "master data not loaded"})
		return false
	}
	return true
}

func (s *Server) handleAdminExchangeShops(w http.ResponseWriter, r *http.Request) {
	if !s.exchangeAdminReady(w, r) {
		return
	}
	now := s.gameNow(r.Context()).Unix()
	shops, releases, err := s.master.ExchangeShops(now)
	if err != nil {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	open, overridden := 0, 0
	for _, shop := range shops {
		if shop.EffectiveOpen {
			open++
		}
		if shop.Override != nil {
			overridden++
		}
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok": true, "schemaVersion": 1, "nowUnix": now,
		"open": open, "overridden": overridden, "shops": shops,
		"releaseOverrides": releases,
	})
}

func (s *Server) handleAdminExchangeOverride(w http.ResponseWriter, r *http.Request) {
	if !s.exchangeAdminReady(w, r) {
		return
	}
	var payload struct {
		Label   string `json:"label"`
		Mode    string `json:"mode"`
		OpenAt  string `json:"openAt"`
		CloseAt string `json:"closeAt"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid exchange override JSON"})
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "expected one JSON document"})
		return
	}
	label, known := s.master.ExchangeShopLabel(payload.Label)
	if !known {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "unknown exchange shop"})
		return
	}
	if err := s.master.SetExchangeOverride(label, payload.Mode, payload.OpenAt, payload.CloseAt); err != nil {
		status := http.StatusBadRequest
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			status = http.StatusInternalServerError
		}
		writeAdminJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "label": label})
}
