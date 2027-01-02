package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"lilypad/internal/config"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

func shopPackSKUs(md *master.Data, entries []config.ShopPack) ([]master.ProductSKU, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if md == nil {
		return nil, errors.New("shopPacks needs master data to describe them")
	}
	out := make([]master.ProductSKU, 0, len(entries))
	for i, e := range entries {
		id := strconv.FormatInt(e.ProductID, 10)
		if _, ok := md.GamelibProduct(id); !ok {
			return nil, fmt.Errorf("shopPacks[%d]: no MasterGamelibProduct id %d", i, e.ProductID)
		}
		sku := master.ProductSKU{ProductID: id, Price: e.Price, ChargeGem: e.ChargeGem, Priority: e.Priority, Consumable: 1}
		if e.Consumable != nil {
			sku.Consumable = *e.Consumable
		}
		sku.LimitedCount = e.LimitedCount
		out = append(out, sku)
	}
	return out, nil
}

// startDashWindowSeconds is the official account-relative window of the
// startdash pack family: 7 days from account creation.
const startDashWindowSeconds int64 = 7 * 86400

// handleAdminShopPacks reports the configured shop-pack shelf with the
// release-window verdict each pack currently gets (official MasterRelease
// windows; startdash packs gated by the newest account's creation time), as
// plain JSON for the client plugin scope. Mirrors handleAdminLotteryShops'
// auth pattern.
func (s *Server) handleAdminShopPacks(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	now := s.gameNow(r.Context())
	// Official account-relative packs: the startdash family (7 days) and the
	// 72-hour one-coin SS gacha ticket set are visible for N hours after
	// account creation. The server has no per-request user context on this
	// surface, so the newest account decides; without a store the window
	// stays closed.
	acctOpen, acctFound := newestAccountAt(s.store, r.Context())
	// 购买台账按账号记；admin 面板无会话，取最新账号。
	targetUser := int64(0)
	if nr, ok := s.store.(userResolver); ok {
		if id, found := nr.NewestUserID(r.Context()); found {
			targetUser = id
		}
	}
	packs := []map[string]any{}
	active := []string{}
	quoted := map[string]map[string]any{}
	for _, product := range s.master.ProductList(now.Unix()) {
		if id, ok := product["product_id"].(string); ok {
			quoted[id] = product
		}
	}
	for _, st := range s.master.AllPackStates(now.Unix()) {
		acctOpenAt, acctCloseAt := int64(0), int64(0)
		if acctFound && st.AccountHours > 0 {
			acctOpenAt = acctOpen
			acctCloseAt = acctOpen + int64(st.AccountHours)*3600
		}
		isActive := packRowActive(st, acctCloseAt, now.Unix())
		purchased := s.purchases.count(targetUser, st.ProductID)
		// 限购次数用完 → 下架（购买端点同样拒单）。admin 面板调大
		// limitedCount 可重新上架。
		if st.LimitedCount > 0 && purchased >= st.LimitedCount {
			isActive = false
		}
		if isActive {
			active = append(active, st.ProductID)
		}
		productLabel := ""
		if row, ok := s.master.GamelibProduct(st.ProductID); ok {
			if lbl, ok := row["label"].(string); ok && lbl != "" {
				productLabel = lbl
			}
		}
		packs = append(packs, map[string]any{
			"productId":      st.ProductID,
			"name":           st.Name,
			"productLabel":   productLabel,
			"price":          quoted[st.ProductID]["price"],
			"formattedPrice": quoted[st.ProductID]["formatted_price"],
			"currency":       quoted[st.ProductID]["currency"],
			"releaseLabel":   st.ReleaseLabel,
			"windowLabel":    st.WindowLabel,
			"startdash":      st.StartDash,
			"tab":            st.Tab,
			"onShelf":        st.OnShelf,
			"windowOpen":     st.WindowOpen,
			"override":       st.Override,
			"status":         st.Status,
			"openAt":         st.OpenAt,
			"closeAt":        st.CloseAt,
			"accountHours":   st.AccountHours,
			"accountOpenAt":  acctOpenAt,
			"accountCloseAt": acctCloseAt,
			"trigger":        st.Trigger,
			"limitedCount":   st.LimitedCount,
			"countOverride":  st.CountOverridden,
			"purchased":      purchased,
			"active":         isActive,
		})
	}
	startdashActive := acctFound && now.Unix() < acctOpen+startDashWindowSeconds
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":               true,
		"nowUnix":          now.Unix(),
		"nowJst":           now.In(time.FixedZone("JST", 9*3600)).Format("2006-01-02 15:04:05"),
		"masterLoaded":     s.master != nil,
		"startdashActive":  startdashActive,
		"startdashOpenAt":  acctOpen,
		"startdashCloseAt": acctOpen + startDashWindowSeconds,
		"packs":            packs,
		"active":           active,
	})
}

// handleAdminPackOverride applies one pack override (force open/closed or a
// custom JST window; mode "auto" reverts) and persists it to the overrides
// file, mirroring /api/admin/lottery-shops/override.
func (s *Server) handleAdminPackOverride(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var p struct {
		ProductId    int64  `json:"productId"`
		Mode         string `json:"mode"`
		OpenAt       string `json:"openAt"`
		CloseAt      string `json:"closeAt"`
		LimitedCount *int   `json:"limitedCount"` // 显式携带才生效；0=恢复官方默认
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if err := json.Unmarshal(body, &p); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON: " + err.Error()})
		return
	}
	if p.ProductId == 0 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "productId required"})
		return
	}
	if s.master == nil {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "master data not loaded"})
		return
	}
	hasMode := p.Mode != ""
	hasCount := p.LimitedCount != nil
	if !hasMode && !hasCount {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "mode or limitedCount required"})
		return
	}
	if hasMode {
		if err := s.master.SetPackOverride(p.ProductId, p.Mode, p.OpenAt, p.CloseAt); err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	if hasCount {
		if err := s.master.SetPackLimitedCount(p.ProductId, *p.LimitedCount); err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	// Echo the refreshed shelf so the panel can re-render without a second GET.
	n := s.gameNow(r.Context())
	acctOpen, acctFound := newestAccountAt(s.store, context.Background())
	active := []string{}
	for _, st := range s.master.AllPackStates(n.Unix()) {
		acctCloseAt := int64(0)
		if acctFound && st.AccountHours > 0 {
			acctCloseAt = acctOpen + int64(st.AccountHours)*3600
		}
		if packRowActive(st, acctCloseAt, n.Unix()) {
			active = append(active, st.ProductID)
		}
	}
	resp := map[string]any{"ok": true, "productId": p.ProductId, "active": active}
	if hasMode {
		resp["mode"] = p.Mode
	}
	if hasCount {
		resp["limitedCount"] = *p.LimitedCount
	}
	writeAdminJSON(w, http.StatusOK, resp)
}

// newestAccountAt returns the newest account's creation unix time (0, false
// when the store does not track accounts or has none).
func newestAccountAt(st store.Store, ctx context.Context) (int64, bool) {
	nas, ok := st.(store.NewestAccountStore)
	if !ok {
		return 0, false
	}
	newest, found := nas.NewestAccountCreatedAt(ctx)
	if !found {
		return 0, false
	}
	return newest.Unix(), true
}

// packRowActive reports whether a pack row is served to the client: on the
// shelf, its effective window open, and — for account-relative packs — inside
// the account-age window. An active open/window override bypasses the
// account-age gate (explicit admin intent outranks the official rule).
// Trigger products follow native client logic (chapter-clear gated), except:
// empty-chapter triggers double as account-window packs via AccountHours, and
// an explicit admin override forces them active like any other pack.
func packRowActive(st master.ShopPackState, acctCloseAt, now int64) bool {
	if !st.OnShelf || !st.WindowOpen {
		return false
	}
	if st.Override == "open" || st.Override == "window" {
		return true
	}
	if st.AccountHours > 0 {
		return acctCloseAt > 0 && now < acctCloseAt
	}
	if st.Trigger {
		return false
	}
	return true
}

// ---- 外部购买确认（服务端拉起浏览器，确认结果由服务端承载）----
// 插件在 queryOrder 拦截点调用 confirm-request；服务端拉起默认浏览器展示
// 确认页，玩家在游戏外确认/取消；插件轮询 confirm-status 拿到结果后才继续
// 状态机。token 即页面秘密，10 分钟过期，首个决定生效。

type purchaseConfirm struct {
	Kind        string
	ProductID   string
	UserID      int64
	Name        string
	Description string
	Price       string // 插件传入的显示价（如 ¥160，来自游戏 wire 数据）
	Charge      string // 有償クォーツ数（如 130）
	Account     string // 最新账号 ID（Steam 风格账户行）
	Limited     int64
	Purchased   int64
	Decided     bool
	Decision    string
	Settled     bool   // decision=ok 时的同步结算结果（true=已入账完成）
	SettleErr   string // 结算失败原因（限购/未知商品/无账号）
	CreatedAt   time.Time
}

const purchaseConfirmTTL = 10 * time.Minute

var (
	confirmMu        sync.Mutex
	purchaseConfirms = map[string]*purchaseConfirm{}
)

// packConfirmInfo 组装确认页数据：礼包走 master 的名称/限购/台账；非礼包商品
// （如有償クォーツ等 gem 类）同样允许确认，仅显示商品 ID（v2.6.2 修正：
// 未知商品曾回 404 导致整条确认链被跳过）。
func (s *Server) packConfirmInfo(ctx context.Context, productID string) purchaseConfirm {
	// CreatedAt 必须在这里赋值——零值（公元 1 年）会让 TTL 检查永远过期，
	// 所有 token 读取方一律 404（v2.6.2 实证）。
	out := purchaseConfirm{ProductID: productID, CreatedAt: time.Now()}
	if s.master != nil {
		for _, st := range s.master.AllPackStates(s.gameNow(ctx).Unix()) {
			if st.ProductID == productID {
				out.Name = st.Name
				out.Limited = int64(st.LimitedCount)
				break
			}
		}
		// gem 类等非礼包商品：master 兜底名称/描述
		if out.Name == "" {
			if row, ok := s.master.GamelibProduct(productID); ok {
				if v, ok2 := row["name"].(string); ok2 {
					out.Name = v
				}
				if v, ok2 := row["description"].(string); ok2 {
					out.Description = v
				}
			}
		}
	}
	// 价格兜底：ProductList 的 SKU 表覆盖 gem（DefaultSteamGemSKUs）与礼包，
	// formatted_price 就是商品列表下发给客户端的同一价格
	if out.Price == "" {
		for _, row := range s.master.ProductList(s.gameNow(ctx).Unix()) {
			if id, _ := row["product_id"].(string); id == productID {
				if fp, _ := row["formatted_price"].(string); fp != "" {
					out.Price = fp
				}
				if cg, _ := row["charge_gem"].(string); cg != "" && out.Charge == "" {
					out.Charge = cg
				}
				if out.Name == "" {
					if n, _ := row["name"].(string); n != "" {
						out.Name = n
					}
				}
				if out.Description == "" {
					if dd, _ := row["description"].(string); dd != "" {
						out.Description = dd
					}
				}
				break
			}
		}
	}
	if nr, ok := s.store.(userResolver); ok {
		if id, found := nr.NewestUserID(ctx); found {
			out.Purchased = int64(s.purchases.count(id, productID))
			out.Account = strconv.FormatInt(id, 10)
		}
	}
	return out
}

// handleAdminPackConfirmRequest 创建一条挂起的购买确认并拉起默认浏览器。
func (s *Server) handleAdminPackConfirmRequest(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var req struct {
		ProductID   string `json:"productId"`
		Name        string `json:"name"`
		Price       string `json:"price"`
		Charge      string `json:"charge"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.ProductID == "" {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "productId required"})
		return
	}
	info := s.packConfirmInfo(r.Context(), req.ProductID)
	// 插件传来的游戏 wire 数据（名称/价格/有償石/描述）优先于 master 兜底
	if req.Name != "" {
		info.Name = req.Name
	}
	if req.Price != "" {
		info.Price = req.Price
	}
	if req.Charge != "" {
		info.Charge = req.Charge
	}
	if req.Description != "" {
		info.Description = req.Description
	}
	// 货币符号规范化：游戏 wire 的 mPriceString 不带 ¥（v2.7.2 实测"160"），
	// 服务端统一补前缀（本服货币恒 JPY）
	if info.Price != "" && !strings.Contains(info.Price, "¥") && !strings.Contains(info.Price, "円") {
		info.Price = "¥" + info.Price
	}
	now := time.Now()
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "token generation failed"})
		return
	}
	token := hex.EncodeToString(tokenBytes)
	confirmMu.Lock()
	for k, v := range purchaseConfirms {
		if now.Sub(v.CreatedAt) > purchaseConfirmTTL {
			delete(purchaseConfirms, k)
		}
	}
	purchaseConfirms[token] = &info
	confirmMu.Unlock()
	page := "http://" + r.Host + "/confirm/" + token
	decideURL := "http://" + r.Host + "/confirm/" + token + "/decide"
	// 临时小窗（PowerShell WinForms，Steam 购买页风格）而不是整个浏览器页面；
	// 弹窗进程点击后自行 POST decide，关闭窗口即完成。spawn 失败退回浏览器。
	limit := ""
	if info.Limited > 0 {
		limit = fmt.Sprintf("%d/%d", info.Purchased, info.Limited)
	}
	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass",
		"-Command", confirmPopupPS)
	cmd.Env = append(os.Environ(),
		"LILYPAD_CONFIRM_NAME="+info.Name,
		"LILYPAD_CONFIRM_PRICE="+info.Price,
		"LILYPAD_CONFIRM_CHARGE="+info.Charge,
		"LILYPAD_CONFIRM_DESC="+info.Description,
		"LILYPAD_CONFIRM_ID="+info.ProductID,
		"LILYPAD_CONFIRM_ACCOUNT="+info.Account,
		"LILYPAD_CONFIRM_LIMIT="+limit,
		"LILYPAD_CONFIRM_LOGO=http://"+r.Host+"/confirm/logo",
		"LILYPAD_CONFIRM_URL="+decideURL)
	if err := cmd.Start(); err != nil {
		s.log.Warn("confirm popup: powershell spawn failed", "err", err)
		if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", page).Start(); err != nil {
			s.log.Warn("confirm page: open browser failed", "err", err)
		}
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
}

func (s *Server) startPurchaseConfirm(w http.ResponseWriter, r *http.Request, info purchaseConfirm) {
	now := time.Now()
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "token generation failed"})
		return
	}
	token := hex.EncodeToString(tokenBytes)
	confirmMu.Lock()
	for k, v := range purchaseConfirms {
		if now.Sub(v.CreatedAt) > purchaseConfirmTTL {
			delete(purchaseConfirms, k)
		}
	}
	info.CreatedAt = now
	purchaseConfirms[token] = &info
	confirmMu.Unlock()
	if s.confirmLauncher != nil {
		s.confirmLauncher(r, info, token)
		writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
		return
	}
	page := "http://" + r.Host + "/confirm/" + token
	decideURL := "http://" + r.Host + "/confirm/" + token + "/decide"
	limit := ""
	if info.Limited > 0 {
		limit = fmt.Sprintf("%d/%d", info.Purchased, info.Limited)
	}
	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", confirmPopupPS)
	cmd.Env = append(os.Environ(),
		"LILYPAD_CONFIRM_NAME="+info.Name,
		"LILYPAD_CONFIRM_PRICE="+info.Price,
		"LILYPAD_CONFIRM_CHARGE="+info.Charge,
		"LILYPAD_CONFIRM_DESC="+info.Description,
		"LILYPAD_CONFIRM_ID="+info.ProductID,
		"LILYPAD_CONFIRM_ACCOUNT="+info.Account,
		"LILYPAD_CONFIRM_LIMIT="+limit,
		"LILYPAD_CONFIRM_LOGO=http://"+r.Host+"/confirm/logo",
		"LILYPAD_CONFIRM_URL="+decideURL)
	if err := cmd.Start(); err != nil {
		s.log.Warn("confirm popup: powershell spawn failed", "err", err)
		if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", page).Start(); err != nil {
			s.log.Warn("confirm page: open browser failed", "err", err)
		}
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "token": token})
}

func (s *Server) handleAdminSubscriptionConfirmRequest(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var req struct {
		ProductID string `json:"productId"`
		Price     string `json:"price"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil || req.ProductID == "" {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "productId required"})
		return
	}
	row := s.subscriptionValidRow(s.gameNow(r.Context()).Unix(), req.ProductID)
	if row == nil {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no active subscription row for productId"})
		return
	}
	userID := int64(0)
	if nr, ok := s.store.(userResolver); ok {
		if id, found := nr.NewestUserID(r.Context()); found {
			userID = id
		}
	}
	if userID == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no account found"})
		return
	}
	name, _ := row["title"].(string)
	if name == "" {
		name, _ = row["label"].(string)
	}
	price := req.Price
	if price == "" {
		price = fmt.Sprint(row["price"])
	}
	if price != "" && !strings.Contains(price, "¥") && !strings.Contains(price, "円") {
		price = "¥" + price
	}
	info := purchaseConfirm{
		Kind:        "subscription",
		ProductID:   req.ProductID,
		UserID:      userID,
		Name:        name,
		Description: "サーバー確認後、選択したプランを30日間有効にします。自動更新は行われません。",
		Price:       price + "/月",
		Account:     strconv.FormatInt(userID, 10),
		CreatedAt:   time.Now(),
	}
	s.startPurchaseConfirm(w, r, info)
}

// confirmText 组装确认文案（HTML 页面用；小窗走独立环境变量）。
func confirmText(c *purchaseConfirm) string {
	var b strings.Builder
	name := c.Name
	if name == "" {
		name = c.ProductID
	}
	b.WriteString(name + "\n")
	if c.Description != "" {
		b.WriteString(c.Description + "\n")
	}
	b.WriteString("商品ID: " + c.ProductID + "\n")
	if c.Price != "" {
		b.WriteString("価格: " + c.Price + "\n")
	}
	if c.Limited > 0 {
		b.WriteString(fmt.Sprintf("购买次数: %d/%d\n", c.Purchased, c.Limited))
	} else if c.Purchased > 0 {
		b.WriteString(fmt.Sprintf("已购次数: %d\n", c.Purchased))
	}
	if c.Account != "" {
		b.WriteString("アカウント: " + c.Account + "\n")
	}
	b.WriteString("上記内容で購入しますか？")
	return b.String()
}

// confirmPopupPS：临时确认小窗（WinForms，Steam 购买页风格）。数据经环境变量
// 传入（NAME/PRICE/CHARGE/ID/ACCOUNT/LIMIT/URL），避免引号/换行转义问题。
const confirmPopupPS = `Add-Type -AssemblyName System.Windows.Forms | Out-Null
Add-Type -AssemblyName System.Drawing | Out-Null
$dark = [System.Drawing.ColorTranslator]::FromHtml('#171a21')
$panel = [System.Drawing.ColorTranslator]::FromHtml('#1b2838')
$thumbBg = [System.Drawing.ColorTranslator]::FromHtml('#2a475e')
$blue = [System.Drawing.ColorTranslator]::FromHtml('#66c0f4')
$green = [System.Drawing.ColorTranslator]::FromHtml('#a4d007')
$btnGreen = [System.Drawing.ColorTranslator]::FromHtml('#75b022')
$gray = [System.Drawing.ColorTranslator]::FromHtml('#8f98a0')
$form = New-Object System.Windows.Forms.Form
$form.Text = '購入確認'
$form.Size = New-Object System.Drawing.Size(560,540)
$form.StartPosition = 'CenterScreen'
$form.FormBorderStyle = 'FixedDialog'
$form.MaximizeBox = $false
$form.TopMost = $true
$form.BackColor = $dark
$form.Font = New-Object System.Drawing.Font('Meiryo',9)
# ---- 商品行（缩略图占位 + 名称 + 价格）----
$top = New-Object System.Windows.Forms.Panel
$top.Location = New-Object System.Drawing.Point(12,12)
$top.Size = New-Object System.Drawing.Size(520,84)
$top.BackColor = $panel
$form.Controls.Add($top)
$thumb = New-Object System.Windows.Forms.PictureBox
$thumb.Location = New-Object System.Drawing.Point(10,12)
$thumb.Size = New-Object System.Drawing.Size(120,60)
$thumb.SizeMode = 'Zoom'
$thumb.BackColor = $thumbBg
$thumb.LoadAsync($env:LILYPAD_CONFIRM_LOGO)
$top.Controls.Add($thumb)
$name = New-Object System.Windows.Forms.Label
$name.Text = $env:LILYPAD_CONFIRM_NAME
$name.Location = New-Object System.Drawing.Point(140,12)
$name.Size = New-Object System.Drawing.Size(240,60)
$name.ForeColor = [System.Drawing.Color]::White
$name.TextAlign = 'MiddleLeft'
$top.Controls.Add($name)
$price = New-Object System.Windows.Forms.Label
$price.Text = $env:LILYPAD_CONFIRM_PRICE
$price.Location = New-Object System.Drawing.Point(390,12)
$price.Size = New-Object System.Drawing.Size(120,60)
$price.ForeColor = [System.Drawing.Color]::White
$price.Font = New-Object System.Drawing.Font('Meiryo',12,[System.Drawing.FontStyle]::Bold)
$price.TextAlign = 'MiddleRight'
$top.Controls.Add($price)
# ---- 金额小计（小計/預計稅額/合計）----
$sum = New-Object System.Windows.Forms.Panel
$sum.Location = New-Object System.Drawing.Point(212,106)
$sum.Size = New-Object System.Drawing.Size(320,96)
$sum.BackColor = $panel
$form.Controls.Add($sum)
function Add-SumRow([string]$text, [int]$y, [System.Drawing.Color]$color, [bool]$bold) {
	$l = New-Object System.Windows.Forms.Label
	$l.Text = $text
	$l.Location = New-Object System.Drawing.Point(10,$y)
	$l.Size = New-Object System.Drawing.Size(300,20)
	$l.ForeColor = $color
	$l.TextAlign = 'MiddleRight'
	if ($bold) { $l.Font = New-Object System.Drawing.Font('Meiryo',9,[System.Drawing.FontStyle]::Bold) }
	$sum.Controls.Add($l)
}
Add-SumRow ("小計:   " + $env:LILYPAD_CONFIRM_PRICE) 8 ([System.Drawing.Color]::White) $false
Add-SumRow "預計稅額:   ¥0" 32 ([System.Drawing.Color]::White) $false
Add-SumRow ("合計:   " + $env:LILYPAD_CONFIRM_PRICE) 62 $green $true
# ---- 明细行（商品内容多行/次数/账户）----
$desc = New-Object System.Windows.Forms.Label
$desc.Text = "商品内容:" + [Environment]::NewLine + $env:LILYPAD_CONFIRM_DESC
$desc.Location = New-Object System.Drawing.Point(16,214)
$desc.Size = New-Object System.Drawing.Size(516,92)
$desc.ForeColor = $gray
$form.Controls.Add($desc)
$limY = 310
if ($env:LILYPAD_CONFIRM_LIMIT) {
	$lim = New-Object System.Windows.Forms.Label
	$lim.Text = "購入回数:   " + $env:LILYPAD_CONFIRM_LIMIT
	$lim.Location = New-Object System.Drawing.Point(16,$limY)
	$lim.Size = New-Object System.Drawing.Size(516,22)
	$lim.ForeColor = $gray
	$form.Controls.Add($lim)
	$limY = 334
}
$acct = New-Object System.Windows.Forms.Label
$acct.Text = "アカウント:   " + $env:LILYPAD_CONFIRM_ACCOUNT
$acct.Location = New-Object System.Drawing.Point(16,$limY)
$acct.Size = New-Object System.Drawing.Size(516,22)
$acct.ForeColor = $gray
$form.Controls.Add($acct)
# ---- 条款勾选（勾选后才亮购买钮）----
$agree = New-Object System.Windows.Forms.CheckBox
$agree.Text = '私は利用規約に同意します'
$agree.Location = New-Object System.Drawing.Point(16,364)
$agree.Size = New-Object System.Drawing.Size(516,24)
$agree.ForeColor = $gray
$form.Controls.Add($agree)
# ---- 按钮 ----
$buy = New-Object System.Windows.Forms.Button
$buy.Text = '購入'
$buy.Location = New-Object System.Drawing.Point(408,440)
$buy.Size = New-Object System.Drawing.Size(124,40)
$buy.BackColor = $btnGreen
$buy.ForeColor = [System.Drawing.Color]::White
$buy.FlatStyle = 'Flat'
$buy.Enabled = $false
$form.Controls.Add($buy)
$cancel = New-Object System.Windows.Forms.Button
$cancel.Text = 'キャンセル'
$cancel.Location = New-Object System.Drawing.Point(272,440)
$cancel.Size = New-Object System.Drawing.Size(124,40)
$cancel.BackColor = $panel
$cancel.ForeColor = [System.Drawing.Color]::White
$cancel.FlatStyle = 'Flat'
$form.Controls.Add($cancel)
$agree.Add_CheckedChanged({ $buy.Enabled = $agree.Checked })
# 直接关窗（X/Alt+F4）也走取消路径：未发过决定时补发 cancel。
# 按钮路径先置 $form.Tag='sent'，FormClosing 里据此跳过防重复。
$form.Add_FormClosing({
	if ($form.Tag -ne 'sent') {
		try { Invoke-RestMethod -Method Post -Uri $env:LILYPAD_CONFIRM_URL -ContentType 'application/json' -Body '{"decision":"cancel"}' | Out-Null } catch {}
	}
})
# 購入：decide=ok 时服务端同步结算，响应含真实结果（settled/settleError）——
# 弹窗直接显示成功或失败原因（限购拒单等），不再乐观显示"已接受"。
$buy.Add_Click({
	$buy.Enabled = $false; $cancel.Enabled = $false
	$form.Tag = 'sent'
	try {
		$resp = Invoke-RestMethod -Method Post -Uri $env:LILYPAD_CONFIRM_URL -ContentType 'application/json' -Body '{"decision":"ok"}'
		if ($resp.decision -eq 'ok' -and $resp.settled) {
			[System.Windows.Forms.MessageBox]::Show('購入が完了しました。ゲームに戻ってください。','完了') | Out-Null
		} else {
			$reason = $resp.settleError
			if (-not $reason) { $reason = '不明なエラー' }
			[System.Windows.Forms.MessageBox]::Show('購入に失敗しました：' + $reason,'エラー') | Out-Null
		}
	} catch {
		[System.Windows.Forms.MessageBox]::Show('通信エラー：' + $_.Exception.Message,'エラー') | Out-Null
	}
	$form.Close()
})
$cancel.Add_Click({
	try { Invoke-RestMethod -Method Post -Uri $env:LILYPAD_CONFIRM_URL -ContentType 'application/json' -Body '{"decision":"cancel"}' | Out-Null } catch {}
	$form.Tag = 'sent'
	$buy.Enabled = $false; $cancel.Enabled = $false
	$form.Close()
})
[System.Windows.Forms.Application]::Run($form)`

const confirmPageHTML = `<!doctype html><html lang="ja"><head><meta charset="utf-8">
<title>購入確認 - lilypad</title>
<style>
body{font-family:system-ui,'Meiryo',sans-serif;background:#1c1c24;color:#eee;display:flex;justify-content:center;padding-top:10vh;margin:0}
.card{background:#2a2a36;border-radius:12px;padding:32px 40px;max-width:480px;width:90%%;box-shadow:0 8px 30px rgba(0,0,0,.5)}
h1{font-size:20px;margin:0 0 16px;color:#ffd479}
.pre{background:#1c1c24;border-radius:8px;padding:14px 18px;font-size:15px;line-height:1.7;white-space:pre-wrap}
.btns{display:flex;gap:16px;margin-top:24px}
button{flex:1;padding:12px 0;font-size:16px;border:0;border-radius:8px;cursor:pointer;color:#fff}
.ok{background:#d0555f}.cancel{background:#4a4a5a}
button:disabled{opacity:.4;cursor:default}
.msg{margin-top:16px;font-size:14px;color:#9fd89f;min-height:20px}
</style></head>
<body><div class="card"><h1>購入確認</h1><div class="pre">%s</div>
<div class="btns"><button class="ok" id="ok">購入する</button><button class="cancel" id="cancel">キャンセル</button></div>
<div class="msg" id="msg"></div></div>
<script>const t=%q;
async function decide(d){document.querySelectorAll('button').forEach(b=>b.disabled=true);
const r=await fetch('/confirm/'+t+'/decide',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({decision:d})});
const j=await r.json();
const m=document.getElementById('msg');
if(j.ok&&j.decided){m.textContent=j.decision==='ok'?'購入を受け付けました。ゲームに戻ってください。':'キャンセルしました。ゲームに戻ってください。';}
else{m.textContent='処理に失敗しました。';m.style.color='#e08585';document.querySelectorAll('button').forEach(b=>b.disabled=false);}}
document.getElementById('ok').onclick=()=>decide('ok');
document.getElementById('cancel').onclick=()=>decide('cancel');
</script></body></html>`

// handlePurchaseConfirmPage 渲染玩家可见的确认页。
func (s *Server) handlePurchaseConfirmPage(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	// 特例：/confirm/logo 提供小窗缩略图（HBR logo，免鉴权非敏感）
	if token == "logo" {
		if data, err := os.ReadFile("confirm-logo.jpg"); err == nil {
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(data)
			return
		}
		http.NotFound(w, r)
		return
	}
	confirmMu.Lock()
	c := purchaseConfirms[token]
	valid := c != nil && time.Since(c.CreatedAt) <= purchaseConfirmTTL
	confirmMu.Unlock()
	if !valid {
		http.Error(w, "確認リクエストが無効か期限切れです。", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, confirmPageHTML, html.EscapeString(confirmText(c)), token)
}

// handlePurchaseConfirmDecide 玩家在确认页点确认/取消；首个决定生效。
func (s *Server) handlePurchaseConfirmDecide(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	var req struct {
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil ||
		(req.Decision != "ok" && req.Decision != "cancel") {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "decision must be ok|cancel"})
		return
	}
	confirmMu.Lock()
	c := purchaseConfirms[token]
	if c == nil || time.Since(c.CreatedAt) > purchaseConfirmTTL {
		confirmMu.Unlock()
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not found or expired"})
		return
	}
	if !c.Decided {
		c.Decided = true
		c.Decision = req.Decision
		// v2.7.3：decide=ok 时同步结算（限购检查在结算内）——弹窗立即显示
		// 真实结果（成功/限购拒单），插件轮询到 settled 后只派发状态机回调。
		if req.Decision == "ok" && !c.Settled {
			if c.Kind == "subscription" {
				res, _ := s.settleSubscription(r.Context(), c.UserID, c.ProductID)
				if okb, _ := res["ok"].(bool); okb {
					c.Settled = true
				} else if e, _ := res["error"].(string); e != "" {
					c.SettleErr = e
				} else {
					c.SettleErr = "settlement failed"
				}
			} else {
				userID := int64(0)
				if nr, ok := s.store.(userResolver); ok {
					if id, found := nr.NewestUserID(r.Context()); found {
						userID = id
					}
				}
				if userID == 0 {
					c.SettleErr = "no account found"
				} else {
					res := s.settlePurchase(r.Context(), userID, c.ProductID, 1)
					if okb, _ := res["ok"].(bool); okb {
						c.Settled = true
					} else if e, _ := res["error"].(string); e != "" {
						c.SettleErr = e
					} else {
						c.SettleErr = "settlement failed"
					}
				}
			}
		}
	}
	decision := c.Decision
	settled := c.Settled
	settleErr := c.SettleErr
	confirmMu.Unlock()
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "decided": true, "decision": decision,
		"settled": settled, "settleError": settleErr})
}

// handleAdminPackConfirmStatus 供插件轮询确认结果。
func (s *Server) handleAdminPackConfirmStatus(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	token := r.URL.Query().Get("token")
	confirmMu.Lock()
	c := purchaseConfirms[token]
	valid := c != nil && time.Since(c.CreatedAt) <= purchaseConfirmTTL
	var decided bool
	var decision string
	var settled bool
	var settleErr string
	if valid {
		decided = c.Decided
		decision = c.Decision
		settled = c.Settled
		settleErr = c.SettleErr
	}
	confirmMu.Unlock()
	if !valid {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not found or expired"})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "decided": decided, "decision": decision,
		"settled": settled, "settleError": settleErr})
}
