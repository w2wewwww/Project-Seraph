package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"lilypad/internal/store"
)

func (s *Server) handleAdminLotteryPaymentRepair(w http.ResponseWriter, r *http.Request) {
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
	ticketID, ticketCost, found := s.master.LotteryTicket(p.MasterLotteryID)
	if !found {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "lottery has no ticket payment"})
		return
	}
	responder, ok := s.store.(store.LotteryPaymentRepairStore)
	if !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "transactional lottery repair unavailable"})
		return
	}
	result, err := responder.RefundLotteryTicketPayments(r.Context(), p.UserID, p.MasterLotteryID, ticketID, ticketCost, p.Payments)
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result})
}
