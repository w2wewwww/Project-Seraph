package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"time"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

var errGiftNotFound = errors.New("gift not found")

// handleAdminGiftGrant mints items into an account's gift inbox
// (user_server_gift). The game's receive flow (/api/gift/receive) handles the
// same reward categories as pack gifts: items (1), term-stock (12) and hard
// currency (99, credited to the paid-quartz wallet at receive time).
// POST /api/admin/gift/grant
// {userId?:int, items?:[{category,itemId,num}], rewardGroup?:string, lifetimeDays?:int}
func (s *Server) handleAdminGiftGrant(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	if s.master == nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "master data not loaded"})
		return
	}
	var p struct {
		UserId       int64  `json:"userId"`
		LifetimeDays int64  `json:"lifetimeDays"`
		RewardGroup  string `json:"rewardGroup"`
		// 顶层单条容错字段（items 为空时视为单条发放）
		Category int64 `json:"category"`
		ItemID   int64 `json:"itemId"`
		Num      int64 `json:"num"`
		Items    []struct {
			Category int64 `json:"category"`
			ItemID   int64 `json:"itemId"`
			Num      int64 `json:"num"`
		} `json:"items"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&p); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON: " + err.Error()})
		return
	}
	// 目标账号：显式 userId > 最新账号（admin 无会话）。
	// 容错：items 为空但顶层给了 category/num 时，视为单条道具发放。
	userID := p.UserId
	if userID == 0 {
		if nr, ok := s.store.(userResolver); ok {
			if id, found := nr.NewestUserID(r.Context()); found {
				userID = id
			}
		}
	}
	if userID == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no account found"})
		return
	}
	if len(p.Items) == 0 && (p.Category > 0 || p.Num > 0) {
		p.Items = append(p.Items, struct {
			Category int64 `json:"category"`
			ItemID   int64 `json:"itemId"`
			Num      int64 `json:"num"`
		}{p.Category, p.ItemID, p.Num})
	}
	lifetime := p.LifetimeDays
	if lifetime <= 0 {
		lifetime = 30
	}
	giftReason, _ := s.master.ReasonID(defaultRegGiftReason) // reason.RewardGift 運営からのギフト
	hcReason, _ := s.master.ReasonID("reason.HCShop")        // reason.HCShop 購入獲得アイテム

	seq := time.Now().UnixNano()
	gifts := make([]store.RegistrationGift, 0, len(p.Items)+8)
	add := func(g regGiftRow) {
		if g.num <= 0 {
			return
		}
		if g.reasonID == 0 {
			if g.category == master.RewardCategoryHardCurrency {
				g.reasonID = hcReason
			} else {
				g.reasonID = giftReason
			}
		}
		key := fmt.Sprintf("admin-%d-%d-%d-%d", seq, len(gifts), g.category, g.itemID)
		now := s.gameNow(r.Context()).Unix()
		gifts = append(gifts, store.RegistrationGift{Key: key, Row: g.row(now, now+lifetime*3600)})
	}
	for _, it := range p.Items {
		switch it.Category {
		case rewardCategoryItem, rewardCategoryTermStock:
			add(regGiftRow{category: it.Category, itemID: it.ItemID, num: it.Num})
		case master.RewardCategoryHardCurrency:
			add(regGiftRow{category: master.RewardCategoryHardCurrency, num: it.Num})
		default:
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
				"error": fmt.Sprintf("unsupported category %d (1=item 12=term-stock 99=quartz)", it.Category)})
			return
		}
	}
	if p.RewardGroup != "" {
		rewards := s.master.LoginBonusRewards(p.RewardGroup)
		if len(rewards) == 0 {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
				"error": fmt.Sprintf("unknown reward group %q", p.RewardGroup)})
			return
		}
		for _, rw := range rewards {
			add(regGiftRow{category: rw.Category, itemID: rw.ItemID, num: rw.Num, reasonID: rw.ReasonID, rewardID: rw.ID})
		}
	}
	if len(gifts) == 0 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "nothing to grant"})
		return
	}
	minted, err := s.store.MintAdminGifts(r.Context(), userID, lifetime*3600, gifts)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok": true, "userId": userID, "minted": minted,
		"requested": len(gifts), "lifetimeDays": lifetime,
	})
}

// handleAdminGiftCatalog serves the full master item catalog (id+name) —
// the panel's item search/select picker data source.
// GET /api/admin/gift/catalog
func (s *Server) handleAdminGiftCatalog(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	if s.master == nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "master data not loaded"})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "items": s.master.ItemCatalog()})
}

// handleAdminGiftList lists an account's gift-inbox rows (newest first).
// GET /api/admin/gift/list?userId=<optional, default newest>
func (s *Server) handleAdminGiftList(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	userID, _ := strconv.ParseInt(r.URL.Query().Get("userId"), 10, 64)
	if userID == 0 {
		if nr, ok := s.store.(userResolver); ok {
			if id, found := nr.NewestUserID(r.Context()); found {
				userID = id
			}
		}
	}
	if userID == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no account found"})
		return
	}
	tables, err := s.store.GetTables(r.Context(), userID, []string{"user_server_gift"})
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	rows := tables["user_server_gift"]
	gifts := make([]map[string]any, 0, len(rows))
	pending := 0
	for _, g := range rows {
		received := asInt(g["_isReceived"]) != 0
		if !received {
			pending++
		}
		gifts = append(gifts, map[string]any{
			"giftId":         asInt(g["_giftId"]),
			"category":       asInt(g["_rewardCategory"]),
			"itemId":         asInt(g["_itemId"]),
			"num":            asInt(g["_itemNum"]),
			"masterReasonId": asInt(g["_masterReasonId"]),
			"received":       received,
			"registeredAt":   asInt(g["_registeredAt"]),
			"expiredAt":      asInt(g["_expiredAt"]),
		})
	}
	sort.Slice(gifts, func(i, j int) bool {
		return gifts[i]["registeredAt"].(int64) > gifts[j]["registeredAt"].(int64)
	})
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok": true, "userId": userID, "pending": pending, "gifts": gifts,
	})
}

// handleAdminGiftDelete removes gift rows from an account's inbox
// (user_server_gift) by giftId. Deletion is a server-authoritative
// DeleteItems delta under the per-player lock — the same merge path the
// client's own inbox cleanup uses — so the bumped table version makes the
// next confirm/pull shorten the client's inbox as well.
// POST /api/admin/gift/delete  {userId?:int, giftId:int} | {giftIds:[int]}
func (s *Server) handleAdminGiftDelete(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var p struct {
		UserId  int64   `json:"userId"`
		GiftId  int64   `json:"giftId"`
		GiftIds []int64 `json:"giftIds"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&p); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON: " + err.Error()})
		return
	}
	want := map[int64]bool{}
	for _, id := range p.GiftIds {
		if id > 0 {
			want[id] = true
		}
	}
	if p.GiftId > 0 {
		want[p.GiftId] = true
	}
	if len(want) == 0 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "no giftId given"})
		return
	}
	userID := p.UserId
	if userID == 0 {
		if nr, ok := s.store.(userResolver); ok {
			if id, found := nr.NewestUserID(r.Context()); found {
				userID = id
			}
		}
	}
	if userID == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no account found"})
		return
	}
	hashes, err := s.store.MutateUnderLock(r.Context(), userID, []string{"user_server_gift"}, func(cur map[string][]deltacomm.Row) (deltacomm.Deltas, error) {
		del := make([]deltacomm.Row, 0, len(want))
		for _, g := range cur["user_server_gift"] {
			id := asInt(g["_giftId"])
			if want[id] {
				del = append(del, deltacomm.Row{"_giftId": id})
			}
		}
		if len(del) == 0 {
			return deltacomm.Deltas{}, errGiftNotFound
		}
		return deltacomm.Deltas{DeleteItems: map[string][]deltacomm.Row{"user_server_gift": del}}, nil
	})
	if err != nil {
		if errors.Is(err, errGiftNotFound) {
			writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no matching gift rows"})
			return
		}
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "userId": userID, "deleted": len(want), "hashes": hashes})
}
