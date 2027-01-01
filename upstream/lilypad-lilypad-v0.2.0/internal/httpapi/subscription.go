package httpapi

// 月费订阅（月額ライトパス/プレミアムパス）的私服结算：
// 客户端保留原生流程（方案选择 → 契约确认 → queryOrder），
// queryOrder 被 ShopFix 拦截后到本端点完成"结算校验"：
//   - 按 productId 选当前 release 窗口开放的 MasterSubscription 行
//   - 写 user_subscription_second（官方 fbschema 字段，键 _subscriptionLabel）
//   - rewardGroupLabel → MasterReward → 礼物盒 mint（加入/续订奖励）
// 订阅状态本身由存档同步下发，客户端域按 IsValidTerm 自动判定 isJoined。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

func subNum(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	}
	return 0, false
}

// subscriptionIdentity describes the two subscription keys shared by the
// Android and Steam clients. The Android master keeps its Play SKU in
// MasterSubscription.productId, while Steam's local save and payment routes
// use the synthetic numeric product ID.
func subscriptionIdentity(productID string) (canonicalID, androidSKU string, subscriptionType int64, ok bool) {
	switch productID {
	case "115094001", "com.heavenburnsred.subscription.lite1":
		return "115094001", "com.heavenburnsred.subscription.lite1", 1, true
	case "115094002", "com.heavenburnsred.subscription.premium1":
		return "115094002", "com.heavenburnsred.subscription.premium1", 2, true
	default:
		return productID, "", 0, false
	}
}

func subscriptionRowMatchesProductID(row map[string]any, productID string) bool {
	masterProductID, _ := row["productId"].(string)
	canonicalID, androidSKU, subscriptionType, known := subscriptionIdentity(productID)
	if !known {
		return masterProductID == productID
	}
	rowType, validType := subNum(row["subscriptionType"])
	if !validType || rowType != subscriptionType {
		return false
	}
	return masterProductID == canonicalID || masterProductID == androidSKU
}

// subscriptionValidRow picks the newest MasterSubscription row for productId
// whose releaseLabel window is currently open (mirrors the client's
// DomainSubscription.GetValidMaster). nil when nothing is open.
func (s *Server) subscriptionValidRow(now int64, productId string) map[string]any {
	if s.master == nil {
		return nil
	}
	mf, ok := s.master.File("MasterSubscription")
	if !ok {
		return nil
	}
	var best map[string]any
	var bestID int64
	for _, r := range mf.Items {
		if !subscriptionRowMatchesProductID(r, productId) {
			continue
		}
		rel, _ := r["releaseLabel"].(string)
		if !s.master.IsOpened(rel, now) {
			continue
		}
		if id, ok := subNum(r["id"]); ok && id > bestID {
			best, bestID = r, id
		}
	}
	return best
}

// handleAdminSubscriptionProducts lists each productId's currently-valid
// MasterSubscription row — the plugin seeds the native plan dialog from this.
func (s *Server) handleAdminSubscriptionProducts(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	now := s.gameNow(r.Context()).Unix()
	if s.master == nil {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "master data not loaded"})
		return
	}
	mf, ok := s.master.File("MasterSubscription")
	if !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "MasterSubscription missing"})
		return
	}
	seen := map[string]bool{}
	products := []map[string]any{}
	for _, r := range mf.Items {
		pid, _ := r["productId"].(string)
		if pid == "" || seen[pid] {
			continue
		}
		row := s.subscriptionValidRow(now, pid)
		if row == nil {
			continue
		}
		seen[pid] = true
		products = append(products, map[string]any{
			"productId":        pid,
			"label":            row["label"],
			"title":            row["title"],
			"subscriptionType": row["subscriptionType"],
			"price":            row["price"],
			"rewardGroupLabel": row["rewardGroupLabel"],
		})
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "products": products})
}

// missionBonusWindow returns the next monthly mission window. The official
// client starts continuation bonus on the next monthly reset, not immediately
// in the month in which the renewal is made.
func nextMissionReset(now time.Time) time.Time {
	loc := now.In(time.FixedZone("JST", 9*3600))
	return time.Date(loc.Year(), loc.Month()+1, 1, 4, 0, 0, 0, loc.Location())
}

func missionBonusWindow(now time.Time) (int64, int64) {
	start := nextMissionReset(now)
	return start.Unix(), start.AddDate(0, 1, 0).Unix()
}

func renewedMissionBonusWindow(now time.Time, oldStart, oldEnd int64) (int64, int64) {
	jst := time.FixedZone("JST", 9*3600)
	if oldStart <= now.Unix() && now.Unix() < oldEnd {
		end := time.Unix(oldEnd, 0).In(jst).AddDate(0, 1, 0)
		return oldStart, end.Unix()
	}
	start := nextMissionReset(now)
	return start.Unix(), start.AddDate(0, 1, 0).Unix()
}

// handleAdminSubscriptionPurchase settles one subscription join/renewal.
func (s *Server) handleAdminSubscriptionPurchase(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var p struct {
		ProductId string `json:"productId"`
		UserId    int64  `json:"userId"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if json.Unmarshal(body, &p) != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON"})
		return
	}
	if p.ProductId == "" || s.master == nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "productId required"})
		return
	}
	resp, status := s.settleSubscription(r.Context(), p.UserId, p.ProductId)
	writeAdminJSON(w, status, resp)
}

func (s *Server) settleSubscription(ctx context.Context, requestedUserID int64, productID string) (map[string]any, int) {
	if s.master == nil {
		return map[string]any{"ok": false, "error": "master data not loaded"}, http.StatusServiceUnavailable
	}
	now := s.gameNow(ctx).Unix()
	row := s.subscriptionValidRow(now, productID)
	if row == nil {
		return map[string]any{"ok": false, "error": "no active subscription row for productId"}, http.StatusNotFound
	}
	label, _ := row["label"].(string)
	group, _ := row["rewardGroupLabel"].(string)
	userID := requestedUserID
	if userID == 0 {
		if nr, ok := s.store.(userResolver); ok {
			if id, found := nr.NewestUserID(ctx); found {
				userID = id
			}
		}
	}
	if userID == 0 {
		return map[string]any{"ok": false, "error": "no account found"}, http.StatusNotFound
	}

	readTables := []string{"user_subscription_second"}
	var newEnd int64
	var freeTerm bool
	var purchaseID string
	_, hashErr := s.store.MutateUnderLock(ctx, userID, readTables, func(current map[string][]deltacomm.Row) (deltacomm.Deltas, error) {
		rows := current["user_subscription_second"]
		var end, countPurchased, countFreePurchased int64
		var bonusStart, bonusEnd int64
		var hadJoined, receivedFreeReward bool
		masters, _ := s.master.File("MasterSubscription")
		for _, ex := range rows {
			key, _ := ex["_subscriptionLabel"].(string)
			if key != productID {
				for _, m := range masters.Items {
					if m["productId"] == productID && m["label"] == key {
						return deltacomm.Deltas{}, fmt.Errorf("subscription save key %q requires repair before purchase", key)
					}
				}
				continue
			}
			hadJoined = true
			end, _ = subNum(ex["_endTimestamp"])
			countPurchased, _ = subNum(ex["_countPurchased"])
			countFreePurchased, _ = subNum(ex["_countFreePurchased"])
			bonusStart, _ = subNum(ex["_missionBonusStartTimestamp"])
			bonusEnd, _ = subNum(ex["_missionBonusEndTimestamp"])
			receivedFreeReward, _ = ex["_isReceivedFreePeriodReward"].(bool)
		}
		base := now
		if end > base {
			base = end
		}
		newEnd = base + 30*24*3600
		freeTerm = !hadJoined
		if freeTerm {
			countFreePurchased++
			group, _ = row["freeRewardGroupLabel"].(string)
		}
		countPurchased++
		var mbStart, mbEnd int64
		if !freeTerm && end > now {
			mbStart, mbEnd = renewedMissionBonusWindow(time.Unix(now, 0), bonusStart, bonusEnd)
		}
		purchaseID = fmt.Sprintf("local-sub-%s-%d-%d", productID, now, countPurchased)
		newRow := deltacomm.Row{
			"_subscriptionLabel":           productID,
			"_startTimestamp":              now,
			"_endTimestamp":                newEnd,
			"_isAutoRenew":                 false,
			"_isEnabled":                   true,
			"_provider":                    "lilypad",
			"_isFreeTerm":                  freeTerm,
			"_isGracePeriod":               false,
			"_countPurchased":              countPurchased,
			"_purchaseId":                  purchaseID,
			"_missionBonusStartTimestamp":  mbStart,
			"_missionBonusEndTimestamp":    mbEnd,
			"_isReceivedFreePeriodReward":  receivedFreeReward,
			"_countFreePurchased":          countFreePurchased,
			"_currentPeriodStartTimestamp": now,
		}
		return deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{"user_subscription_second": {newRow}}}, nil
	})
	if hashErr != nil {
		return map[string]any{"ok": false, "error": hashErr.Error()}, http.StatusInternalServerError
	}

	minted, giftErr := s.mintSubscriptionRewards(ctx, userID, group, purchaseID)
	resp := map[string]any{
		"ok": true, "productId": productID, "label": label, "userId": userID,
		"validUntil": newEnd, "isFreeTerm": freeTerm, "rewardGroup": group, "giftsMinted": minted,
		"purchaseId": purchaseID,
	}
	if giftErr != nil {
		resp["giftError"] = giftErr.Error()
	}
	return resp, http.StatusOK
}

// SettleAndroidSubscriptionPurchase maps one of the Android subscription SKUs
// to the corresponding synthetic Steam master product id, then settles it for
// the already-resolved game user. The caller must use a Gateway-verified
// requestor binding to obtain userID.
func (s *Server) SettleAndroidSubscriptionPurchase(ctx context.Context, userID int64, androidProductID string) (string, error) {
	if userID <= 0 || s.master == nil {
		return "", errors.New("subscription purchase is unavailable")
	}
	canonicalID, _, _, supported := subscriptionIdentity(androidProductID)
	if !supported || canonicalID == androidProductID {
		return "", errors.New("subscription product is not supported")
	}
	if _, ok := s.master.File("MasterSubscription"); !ok {
		return "", errors.New("subscription master data is unavailable")
	}
	if s.subscriptionValidRow(s.gameNow(ctx).Unix(), androidProductID) == nil {
		return "", errors.New("no active subscription row for Android productId")
	}
	// Keep the canonical numeric key in user_subscription_second, matching the
	// Steam settlement and mission-bonus paths. subscriptionValidRow resolves it
	// back to the active Android SKU row so rewards follow the installed master.
	settled, status := s.settleSubscription(ctx, userID, canonicalID)
	if status != http.StatusOK || settled["ok"] != true {
		if message, ok := settled["error"].(string); ok && message != "" {
			return "", errors.New(message)
		}
		return "", errors.New("subscription settlement failed")
	}
	purchaseID, _ := settled["purchaseId"].(string)
	if purchaseID == "" {
		return "", errors.New("subscription order could not be created")
	}
	return purchaseID, nil
}

// AndroidSubscriptionStatus returns GameLib's platform subscription rows from
// the player's authoritative save. Product identifiers remain the numeric
// MasterSubscription keys written by settleSubscription.
func (s *Server) AndroidSubscriptionStatus(ctx context.Context, userID int64) ([]map[string]any, error) {
	if userID <= 0 || s.store == nil {
		return nil, errors.New("subscription status is unavailable")
	}
	tables, err := s.store.GetTables(ctx, userID, []string{"user_subscription_second"})
	if err != nil {
		return nil, err
	}
	rows := tables["user_subscription_second"]
	result := make([]map[string]any, 0, len(rows))
	now := s.gameNow(ctx).Unix()
	for _, row := range rows {
		productID, _ := row["_subscriptionLabel"].(string)
		if !validSubscriptionProductID(productID) {
			continue
		}
		start, startOK := subNum(row["_startTimestamp"])
		end, endOK := subNum(row["_endTimestamp"])
		count, _ := subNum(row["_countPurchased"])
		if !startOK || !endOK || start <= 0 || end <= 0 || count < 0 {
			continue
		}
		autoRenew, _ := row["_isAutoRenew"].(bool)
		freeTerm, _ := row["_isFreeTerm"].(bool)
		grace, _ := row["_isGracePeriod"].(bool)
		status := 0
		if !endAfterNow(end, now) || row["_isEnabled"] == false {
			status = 1
		}
		provider, _ := row["_provider"].(string)
		if provider == "" {
			provider = "lilypad"
		}
		result = append(result, map[string]any{
			"subscription_label": productID,
			"start_datetime":     platformSubscriptionDate(start),
			"end_datetime":       platformSubscriptionDate(end),
			"auto_renew":         boolWire(!autoRenew),
			"status":             status,
			"provider":           provider,
			"term_type":          boolWire(freeTerm),
			"grace_period_type":  boolWire(grace),
			"count_purchase":     count,
		})
	}
	return result, nil
}

func validSubscriptionProductID(productID string) bool {
	if !strings.HasPrefix(productID, "115094") || len(productID) != 9 {
		return false
	}
	for _, r := range productID {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func platformSubscriptionDate(timestamp int64) string {
	return time.Unix(timestamp, 0).In(time.FixedZone("JST", 9*60*60)).Format("2006-01-02T15:04:05-0700")
}

func boolWire(value bool) int {
	if value {
		return 1
	}
	return 0
}

func endAfterNow(end, now int64) bool { return end > now }

// mintSubscriptionRewards expands a rewardGroupLabel into server-gift rows
// (same pipeline as pack settlement, keyed by the reward group directly).
func (s *Server) mintSubscriptionRewards(ctx context.Context, userID int64, group, seq string) (int, error) {
	if group == "" {
		return 0, nil
	}
	rewards := s.master.LoginBonusRewards(group)
	if len(rewards) == 0 {
		return 0, nil
	}
	gifts := make([]store.RegistrationGift, 0, len(rewards))
	for _, rw := range rewards {
		g := regGiftRow{category: rw.Category, itemID: rw.ItemID, num: rw.Num, reasonID: rw.ReasonID, rewardID: rw.ID}
		if g.num <= 0 {
			continue
		}
		if g.reasonID == 0 {
			g.reasonID, _ = s.master.ReasonID(defaultRegGiftReason)
		}
		switch g.category {
		case rewardCategoryItem:
			if g.itemID == 0 {
				continue
			}
		case rewardCategoryTermStock:
			id, _, ok := s.master.TermStockItemByLabel(rw.MasterLabel)
			if !ok {
				continue
			}
			g.itemID = id
		case master.RewardCategoryHardCurrency:
			continue
		default:
			continue
		}
		now := s.gameNow(ctx).Unix()
		gifts = append(gifts, store.RegistrationGift{
			Key: fmt.Sprint(g.key()) + "#" + seq,
			Row: g.row(now, now+30*24*3600),
		})
	}
	if len(gifts) == 0 {
		return 0, nil
	}
	return s.store.MintAdminGifts(ctx, userID, 30*24*3600, gifts)
}
