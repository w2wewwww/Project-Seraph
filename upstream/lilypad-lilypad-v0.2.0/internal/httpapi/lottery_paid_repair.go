package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"lilypad/internal/master"
	"lilypad/internal/store"
)

func (s *Server) handleAdminLotteryPaidRepair(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var p struct {
		UserID          int64                           `json:"userId"`
		MasterLotteryID int64                           `json:"masterLotteryId"`
		Payments        []store.LotteryPaymentReference `json:"payments"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || json.Unmarshal(body, &p) != nil || p.UserID <= 0 || p.MasterLotteryID <= 0 || len(p.Payments) == 0 || len(p.Payments) > 100 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "explicit userId, masterLotteryId and payment evidence required"})
		return
	}
	if s.master == nil {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "master data unavailable"})
		return
	}
	consumeType, _, found := s.master.LotteryConsume(p.MasterLotteryID, 0)
	if !found || consumeType != master.LotteryConsumeChargeGem {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "lottery does not require paid quartz"})
		return
	}
	responder, ok := s.store.(store.LotteryPaidCorrectionStore)
	if !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "transactional paid lottery correction unavailable"})
		return
	}
	result, err := responder.CorrectLotteryPaidPayments(r.Context(), p.UserID, p.MasterLotteryID, p.Payments)
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}
