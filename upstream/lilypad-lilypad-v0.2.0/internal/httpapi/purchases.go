package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"lilypad/internal/gem"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

// 购买台账：模拟购买记录（每账号每礼包的购买次数），JSON 文件持久化
// （mtime 热加载，与 overrides 同模式）。客户端内的限购显示由 payload
// limited_count 静态表达；服务端限购以此台账为准。
type purchaseLedger struct {
	mu   sync.Mutex
	path string
	mt   time.Time
	data map[int64]map[string]int // userID -> productId -> count
}

func (l *purchaseLedger) ensure() {
	if l.data == nil {
		l.data = map[int64]map[string]int{}
	}
	if l.path == "" {
		return
	}
	fi, err := os.Stat(l.path)
	if err != nil {
		return
	}
	if !l.mt.IsZero() && fi.ModTime().Equal(l.mt) && l.data != nil {
		return
	}
	raw, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	var doc map[int64]map[string]int
	if json.Unmarshal(raw, &doc) != nil {
		return
	}
	l.data = doc
	l.mt = fi.ModTime()
}

func (l *purchaseLedger) count(userID int64, productID string) int {
	if l == nil || userID == 0 {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensure()
	return l.data[userID][productID]
}

// PaidPurchaseCount exposes one account's completed-purchase count for a
// product — the portal shim's productlist sold-out filtering reads it.
func (s *Server) PaidPurchaseCount(ctx context.Context, userID int64, productID string) int {
	return s.purchases.count(userID, productID)
}

// bump increments the purchase count and persists the ledger.
func (l *purchaseLedger) bump(userID int64, productID string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensure()
	if l.data == nil {
		l.data = map[int64]map[string]int{}
	}
	if l.data[userID] == nil {
		l.data[userID] = map[string]int{}
	}
	l.data[userID][productID]++
	out := l.data[userID][productID]
	if l.path == "" {
		return out, errors.New("purchaseLedgerFile not configured")
	}
	raw, err := json.MarshalIndent(l.data, "", "  ")
	if err != nil {
		return out, err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		return out, err
	}
	tmp := l.path + "." + strconv.FormatInt(time.Now().UnixNano(), 10) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return out, err
	}
	if err := os.Rename(tmp, l.path); err != nil {
		return out, err
	}
	l.mt = time.Time{}
	return out, nil
}

// paidCreditor is the simulated-purchase settlement surface: postgres.Store
// implements it, the in-memory dev store does not.
type paidCreditor interface {
	AddPaid(ctx context.Context, userID int64, paid int64, reason gem.Reason) (gem.Balance, error)
}

// userResolver resolves the newest account for admin surfaces without a
// session (implemented by postgres.Store).
type userResolver interface {
	NewestUserID(ctx context.Context) (int64, bool)
}

// handleAdminPackPurchase settles a simulated pack purchase: credits the
// product's paid gems (有償クォーツ) through the wallet settlement path,
// bumps the per-account purchase ledger against the effective limited_count,
// and reports the new balance.
func (s *Server) handleAdminPackPurchase(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var p struct {
		ProductId int64 `json:"productId"`
		UserId    int64 `json:"userId"`
		Times     int   `json:"times"`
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
	if p.ProductId == 0 || s.master == nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "productId required"})
		return
	}
	if _, ok := s.gems.(paidCreditor); !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "wallet does not support paid credit"})
		return
	}
	times := p.Times
	if times <= 0 {
		times = 1
	}

	// 目标账号：显式 userId > 最新账号（admin 无会话）。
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

	writeAdminJSON(w, http.StatusOK, s.settlePurchase(r.Context(), userID, strconv.FormatInt(p.ProductId, 10), times))
}

// settlePurchase executes one paid purchase end-to-end: limit check → paid
// quartz credit → ledger bump → gift mint. Shared by the admin purchase
// endpoint and the external confirm popup's decide=ok path, so the popup can
// show the real settle result (success / limit rejected) immediately. Returns
// the admin-JSON payload: ok=true … / ok=false with error.
func (s *Server) settlePurchase(ctx context.Context, userID int64, productID string, times int) map[string]any {
	charge := s.master.PackCharge(productID)
	var limited int
	var name string
	for _, st := range s.master.AllPackStates(s.gameNow(ctx).Unix()) {
		if st.ProductID == productID {
			name = st.Name
			limited = st.LimitedCount
			break
		}
	}
	// 普通贩售（gem 等 SKU）限购兜底：礼包表查不到时用 ProductList 行——
	// limited_count>0 按其值；consumable=0（非消耗型，如 [セール]クォーツ）
	// 官方语义为仅可购 1 次（v2.7.3：此前 limited=0 永不拒单，限购失效实证）。
	if limited == 0 {
		for _, row := range s.master.ProductList(s.gameNow(ctx).Unix()) {
			if id, _ := row["product_id"].(string); id == productID {
				if lc, _ := row["limited_count"].(string); lc != "" {
					if n, err := strconv.ParseInt(lc, 10, 64); err == nil && n > 0 {
						limited = int(n)
					}
				}
				if limited == 0 {
					if cc, _ := row["consumable"].(string); cc == "0" {
						limited = 1
					}
				}
				break
			}
		}
	}
	purchased := s.purchases.count(userID, productID)
	if limited > 0 && purchased+times > limited {
		return map[string]any{"ok": false,
			"error": "purchase limit reached", "purchased": purchased, "limited": limited}
	}
	creditor, ok := s.gems.(paidCreditor)
	if !ok {
		return map[string]any{"ok": false, "error": "wallet does not support paid credit"}
	}
	// 发放：有償石走模拟购买结算路径（事务内写 quartz 历史）。
	var balance gem.Balance
	for i := 0; i < times; i++ {
		// 用途（石英收支記録）に表示する購入理由：masterReason 114000009
		// （reason.HCShop＝「購入獲得アイテム」）。空 Reason だと用途列が空白に
		// なっていた（v2.7.3 実測）。
		b, err := creditor.AddPaid(ctx, userID, charge, gem.Reason{
			Type:           gem.ReasonServerGift,
			MasterReasonID: 114000009,
		})
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		balance = b
	}
	for i := 0; i < times; i++ {
		purchased, _ = s.purchases.bump(userID, productID)
	}
	remaining := -1
	if limited > 0 {
		remaining = limited - purchased
	}
	// 物品内容：rewardGroupLabel → MasterReward 行 → 礼物盒 mint（石英类跳过，
	// 已由钱包结算入账）。Key 带购买批次序号，重复购买每次都会重新 mint。
	minted, giftErr := s.mintPackItems(ctx, userID, productID, productID+"-"+strconv.Itoa(purchased))
	resp := map[string]any{
		"ok": true, "productId": productID, "name": name, "userId": userID,
		"times": times, "charge": charge, "purchased": purchased,
		"remaining": remaining, "balance": balance, "giftsMinted": minted,
		"purchaseId": fmt.Sprintf("local-%d-%s-%d-%d", userID, productID, purchased, time.Now().UnixNano()),
	}
	if giftErr != nil {
		resp["giftError"] = giftErr.Error()
	}
	return resp
}

// SettleAndroidProductPurchase maps a GameLib Android SKU through the loaded
// MasterGamelibProduct label and settles it for the already-resolved game user.
// The caller must derive userID from a Gateway-verified requestor binding.
func (s *Server) SettleAndroidProductPurchase(ctx context.Context, userID int64, androidProductID string) (string, error) {
	if userID <= 0 || !strings.HasPrefix(androidProductID, "com.heavenburnsred.") || s.master == nil {
		return "", errors.New("purchase is unavailable")
	}
	products, ok := s.master.File("MasterGamelibProduct")
	if !ok {
		return "", errors.New("product master data is unavailable")
	}
	productID := ""
	for _, row := range products.Items {
		label, _ := row["label"].(string)
		if label != androidProductID {
			continue
		}
		id, valid := subNum(row["id"])
		if !valid || id <= 0 || productID != "" && productID != strconv.FormatInt(id, 10) {
			return "", errors.New("product identity is ambiguous")
		}
		productID = strconv.FormatInt(id, 10)
	}
	if productID == "" {
		return "", errors.New("product is not in the master catalog")
	}
	listed := false
	for _, row := range s.master.ProductList(s.gameNow(ctx).Unix()) {
		if id, _ := row["product_id"].(string); id == productID {
			listed = true
			break
		}
	}
	if !listed {
		return "", errors.New("product is not currently available")
	}
	settled := s.settlePurchase(ctx, userID, productID, 1)
	if settled["ok"] != true {
		if message, ok := settled["error"].(string); ok && message != "" {
			return "", errors.New(message)
		}
		return "", errors.New("purchase settlement failed")
	}
	purchaseID, _ := settled["purchaseId"].(string)
	if purchaseID == "" {
		return "", errors.New("purchase order could not be created")
	}
	return purchaseID, nil
}

// mintPackItems expands one pack's rewardGroupLabel (MasterReward rows) into
// server-gift rows and mints them into the account's gift inbox. Their lifetime
// starts at purchase time and is independent of account age. Category 99
// (hard currency) rows are skipped — the wallet settlement already credits
// them. seq suffixes the mint dedup key so repeat purchases of the same pack
// mint again (unlike the registration gift's once-only keys).
func (s *Server) mintPackItems(ctx context.Context, userID int64, productID, seq string) (int, error) {
	group, ok := s.master.PackRewardGroup(productID)
	if !ok {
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
