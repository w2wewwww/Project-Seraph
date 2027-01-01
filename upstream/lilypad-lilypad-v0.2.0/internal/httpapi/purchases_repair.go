package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"

	"lilypad/internal/store"
)

// handleAdminPackItemRepair issues missing item gifts for explicit, recorded
// purchase numbers. It reuses the original issuance keys without crediting
// quartz or changing purchase counts. The whole repair batch is transactional.
func (s *Server) handleAdminPackItemRepair(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var p struct {
		ProductID       int64 `json:"productId"`
		UserID          int64 `json:"userId"`
		PurchaseNumbers []int `json:"purchaseNumbers"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || json.Unmarshal(body, &p) != nil || p.ProductID <= 0 || p.UserID <= 0 || len(p.PurchaseNumbers) == 0 || len(p.PurchaseNumbers) > 100 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "explicit productId, userId and purchaseNumbers required"})
		return
	}
	productID := strconv.FormatInt(p.ProductID, 10)
	group, found := s.master.PackRewardGroup(productID)
	if !found || len(s.master.LoginBonusRewards(group)) == 0 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "product has no item reward group"})
		return
	}
	purchased := s.purchases.count(p.UserID, productID)
	seen := make(map[int]bool, len(p.PurchaseNumbers))
	numbers := make([]int, 0, len(p.PurchaseNumbers))
	for _, n := range p.PurchaseNumbers {
		if n <= 0 || n > purchased {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "purchase number is not recorded"})
			return
		}
		if !seen[n] {
			seen[n] = true
			numbers = append(numbers, n)
		}
	}
	sort.Ints(numbers)
	transactions, ok := s.store.(store.PlayerTransactionStore)
	if !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "transactional repair unavailable"})
		return
	}
	minted := 0
	err = transactions.RunPlayerTransaction(r.Context(), p.UserID, func(ctx context.Context) error {
		for _, n := range numbers {
			count, err := s.mintPackItems(ctx, p.UserID, productID, productID+"-"+strconv.Itoa(n))
			if err != nil {
				return err
			}
			minted += count
		}
		return nil
	})
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok": true, "productId": productID, "userId": p.UserID,
		"purchaseNumbers": numbers, "giftsMinted": minted,
	})
}
