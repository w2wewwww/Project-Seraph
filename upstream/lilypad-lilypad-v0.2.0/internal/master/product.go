package master

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PlatformSteam is MasterRelease.platform for the Steam / PC client.
const PlatformSteam = 4

// ProductSKU is one Gree payment/productlist entry. Numeric fields are strings
// because that is the official JSON shape.
type ProductSKU struct {
	ProductID      string
	Name           string
	Description    string
	ChargeGem      int64
	FreeGem        int64
	BonusGem       int64
	IncreaseGem    int64
	CampaignType   int
	CampaignMode   int
	Priority       int
	Consumable     int
	LimitedCount   int
	ProductType    int
	Price          int64
	FormattedPrice string
	Currency       string
	// EndDatetime is the effective sale-window close in the official master
	// format ("2026/11/28 01:59:59", JST wall clock). The shop card only
	// renders its countdown banner when this (or limited_datetime) is
	// non-empty; the countdown value itself comes from DomainGamelibProduct.
	// GetCloseAt, which the client plugin forces to the real window.
	EndDatetime string
}

// DefaultSteamGemSKUs is the evergreen Steam quartz ladder (JPY), taken from
// official productlist traffic. MasterGamelibProduct has the ids/names but not
// the store price, so the yen amounts live here.
var DefaultSteamGemSKUs = []ProductSKU{
	{ProductID: "115093001", ChargeGem: 130, Price: 160, Priority: 1, Consumable: 1},
	{ProductID: "115093002", ChargeGem: 410, Price: 480, Priority: 2, Consumable: 1},
	{ProductID: "115093003", ChargeGem: 870, Price: 1000, Priority: 3, Consumable: 1},
	{ProductID: "115093004", ChargeGem: 1370, Price: 1500, Priority: 4, Consumable: 1},
	{ProductID: "115093005", ChargeGem: 2720, Price: 2900, Priority: 5, Consumable: 1},
	{ProductID: "115093006", ChargeGem: 4750, Price: 4900, Priority: 6, Consumable: 1},
	{ProductID: "115093007", ChargeGem: 10000, Price: 10000, Priority: 7, Consumable: 1},
	{ProductID: "115093008", ChargeGem: 3000, Price: 2900, Priority: 8, Consumable: 0},
	{ProductID: "115093009", ChargeGem: 6000, Price: 4900, Priority: 9, Consumable: 0},
	{ProductID: "115093010", ChargeGem: 15000, Price: 10000, Priority: 10, Consumable: 0},
	// Subscription passes (2026-11-15): the client's subscription UI
	// (DomainSubscriptionRepository.GenerateDummyProductList) picks its plan
	// entries from this product list by productId against MasterSubscription.
	// Without them the plan dialog renders empty (transparent input blocker).
	// NOTE: Steam build's productlist parser rejects non-numeric product_id
	// ("failed to call callback", whole list dead) — use numeric ids here AND
	// in MasterSubscription.json (masterdata), kept in sync.
	{ProductID: "115094001", Name: "月額ライトパス", Price: 600, Priority: 90, Consumable: 0, ProductType: 2},
	{ProductID: "115094002", Name: "月額プレミアムパス", Price: 2900, Priority: 91, Consumable: 0, ProductType: 2},
}

// Configured packs follow their official MasterRelease window like the pools
// do (auto on/off); the quartz ladder still follows master. startdash-family
// products are the exception: their official window is account-relative
// (7 days from creation), which the static master snapshot cannot express, so
// they bypass the window here and the admin scope filters them by account age.
func (d *Data) ProductList(now int64) []map[string]any {
	packs := d.packList(now)
	out := make([]map[string]any, 0, len(DefaultSteamGemSKUs)+len(packs))
	for _, sku := range DefaultSteamGemSKUs {
		if d != nil {
			if row, ok := d.GamelibProduct(sku.ProductID); ok {
				rel, _ := row["releaseLabel"].(string)
				if !d.IsOpenedFor(rel, now, PlatformSteam, 0) {
					continue
				}
				if name, _ := row["name"].(string); name != "" {
					sku.Name = name
				}
				if desc, _ := row["description"].(string); desc != "" {
					sku.Description = strings.TrimPrefix(desc, "・")
				}
			}
		}
		if sku.Name == "" {
			sku.Name = fmt.Sprintf("クォーツ × %d", sku.ChargeGem)
		}
		if sku.Description == "" {
			sku.Description = sku.Name
		}
		sku.FormattedPrice = formatYen(sku.Price)
		sku.Currency = "JPY"
		sku.FreeGem, sku.BonusGem, sku.IncreaseGem = 0, 0, 0
		out = append(out, sku.Map())
	}
	return append(out, packs...)
}

// SetShopPacks must be called before requests can read ProductList.
func (d *Data) SetShopPacks(packs []ProductSKU) {
	if d == nil {
		return
	}
	d.shopPacks = packs
}

// SetShopPacksAuto discovers production packs and sale quartz products whose
// effective release window is dated and open. fallback prices products whose
// description does not name a paid-quartz amount.
func (d *Data) SetShopPacksAuto(auto bool, fallback int64) {
	if d == nil {
		return
	}
	d.shopPacksAuto = auto
	if fallback > 0 {
		d.shopPacksAutoPrice = fallback
	}
}

// defaultAutoPackPrice is the fallback yen price for auto-discovered packs
// with no parseable paid-quartz amount in the description.
const defaultAutoPackPrice int64 = 4750

// autoPackNamespace is the production label prefix; dev1/qa1 namespaces are
// duplicated catalog rows the production client does not sell.
const autoPackNamespace = "com.heavenburnsred."

// isAutoShelfProduct includes item packs and seasonal quartz sales. The fixed
// Steam quartz ladder already supplies its own SKUs and must not be duplicated.
func isAutoShelfProduct(row Row) bool {
	typ, ok := num(row["type"])
	if !ok {
		return false
	}
	if typ == 1 {
		return true
	}
	sale, _ := row["isSale"].(bool)
	if typ != 0 || !sale {
		return false
	}
	id, ok := num(row["id"])
	if !ok {
		return false
	}
	for _, sku := range DefaultSteamGemSKUs {
		if sku.ProductID == strconv.FormatInt(id, 10) {
			return false
		}
	}
	return true
}

var shopPurchaseLimitPattern = regexp.MustCompile(`([1-9][0-9]*)回(?:まで|限定)`)

// masterPurchaseLimit reads official per-person sale tags or the product name.
// A product without an explicit cap retains the existing one-purchase default.
func masterPurchaseLimit(row Row) int {
	fromText := func(text string) int {
		match := shopPurchaseLimitPattern.FindStringSubmatch(text)
		if len(match) != 2 {
			return 0
		}
		count, err := strconv.Atoi(match[1])
		if err != nil {
			return 0
		}
		return count
	}
	switch tags := row["webShopTagList"].(type) {
	case []any:
		for _, tag := range tags {
			if text, ok := tag.(string); ok {
				if count := fromText(text); count > 0 {
					return count
				}
			}
		}
	case []string:
		for _, tag := range tags {
			if count := fromText(tag); count > 0 {
				return count
			}
		}
	}
	name, _ := row["name"].(string)
	if count := fromText(name); count > 0 {
		return count
	}
	return 1
}

// discoveredSKU uses the existing automatic pricing rule. Quartz sales must
// have a known paid amount rather than crediting the fallback price as quartz.
func discoveredSKU(row Row, fallback int64) (ProductSKU, bool) {
	id, ok := num(row["id"])
	if !ok {
		return ProductSKU{}, false
	}
	desc, _ := row["description"].(string)
	price := packPriceFromDesc(desc)
	charge := price
	consumable := 0
	if typ, _ := num(row["type"]); typ == 0 {
		consumable = 1
		if hc, ok := num(row["debugHC"]); ok && hc > 0 {
			charge = hc
		}
		if charge <= 0 {
			return ProductSKU{}, false
		}
	}
	if price == 0 {
		price = fallback
		if consumable == 0 {
			charge = price
		}
	}
	return ProductSKU{
		ProductID:  strconv.FormatInt(id, 10),
		Price:      price,
		ChargeGem:  charge,
		Consumable: consumable,
	}, true
}

// hasDatedWindow reports whether any MasterRelease row of the label carries a
// real date bound. Open-ended rows are operations-managed evergreens and are
// never auto-discovered.
func (d *Data) hasDatedWindow(label string) bool {
	if label == "" || label == "release.default" {
		return false
	}
	for _, r := range d.releaseRows(label) {
		if o, _ := r["openAt"].(string); o != "" {
			return true
		}
		if c, _ := r["closeAt"].(string); c != "" {
			return true
		}
	}
	return false
}

// effectiveWindowLabel returns the release label whose window governs the
// pack: the sibling "_home" variant when one exists, else the pack's own.
func (d *Data) effectiveWindowLabel(row Row) string {
	rel, _ := row["releaseLabel"].(string)
	if rel == "" || rel == "release.default" {
		return rel
	}
	home := strings.TrimSuffix(rel, "_home") + "_home"
	if len(d.releaseRows(home)) > 0 {
		return home
	}
	return rel
}

// packPriceFromDesc parses the paid-quartz amount from the product
// description ("・有償クォーツ × 3000"); 0 when absent.
func packPriceFromDesc(desc string) int64 {
	m := regexp.MustCompile(`有償クォーツ\s*[×x]\s*(\d+)`).FindStringSubmatch(desc)
	if m == nil {
		return 0
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// autoPackSKUs discovers packs and quartz sales in the production namespace,
// with their effective window dated and open (startdash family is
// account-relative and always included; the client plugin scope gates it).
// Explicitly configured packs are not duplicated here.
func (d *Data) autoPackSKUs(now int64) []ProductSKU {
	if d == nil || !d.shopPacksAuto {
		return nil
	}
	f, ok := d.File("MasterGamelibProduct")
	if !ok {
		return nil
	}
	configured := map[int64]bool{}
	for _, sku := range d.shopPacks {
		if n, err := strconv.ParseInt(sku.ProductID, 10, 64); err == nil {
			configured[n] = true
		}
	}
	fallback := d.shopPacksAutoPrice
	if fallback == 0 {
		fallback = defaultAutoPackPrice
	}
	out := make([]ProductSKU, 0)
	for _, row := range f.Items {
		id, ok := num(row["id"])
		if !ok || configured[id] {
			continue
		}
		if !isAutoShelfProduct(row) {
			continue
		}
		lbl, _ := row["label"].(string)
		if !strings.HasPrefix(lbl, autoPackNamespace) {
			continue
		}
		startdash := isStartDashPack(row)
		if !startdash {
			win := d.effectiveWindowLabel(row)
			if !d.hasDatedWindow(win) || !d.IsOpenedFor(win, now, PlatformSteam, 0) {
				continue
			}
		}
		sku, ok := discoveredSKU(row, fallback)
		if !ok {
			continue
		}
		out = append(out, sku)
	}
	return out
}

// allPackSKUs is the effective shelf: explicit config first, then discovery.
func (d *Data) allPackSKUs(now int64) []ProductSKU {
	if d == nil {
		return nil
	}
	out := make([]ProductSKU, 0, len(d.shopPacks))
	out = append(out, d.shopPacks...)
	return append(out, d.autoPackSKUs(now)...)
}

func (d *Data) packList(now int64) []map[string]any {
	if d == nil {
		return nil
	}
	skus := d.allPackSKUs(now)
	// Force-opened / custom-window packs from outside the normal shelf (old
	// delisted catalog items) join the shelf for as long as their override is
	// active; force-closed overrides are naturally skipped by packWindowOpen.
	existing := make(map[int64]bool, len(skus))
	for _, s := range skus {
		if id, err := strconv.ParseInt(s.ProductID, 10, 64); err == nil {
			existing[id] = true
		}
	}
	fallback := d.shopPacksAutoPrice
	if fallback == 0 {
		fallback = defaultAutoPackPrice
	}
	for _, id := range d.activeOverrideShelfIds(now) {
		if existing[id] {
			continue
		}
		row, ok := d.GamelibProduct(strconv.FormatInt(id, 10))
		if !ok {
			continue
		}
		lbl, _ := row["label"].(string)
		if !strings.HasPrefix(lbl, autoPackNamespace) {
			continue
		}
		if !isAutoShelfProduct(row) {
			continue
		}
		sku, ok := discoveredSKU(row, fallback)
		if !ok {
			continue
		}
		skus = append(skus, sku)
		existing[id] = true
	}
	// Account-relative packs (startdash, 72h one-coin set) always ride the
	// shelf; the account-age gate in httpapi decides whether they are active.
	if f, ok := d.File("MasterGamelibProduct"); ok {
		for _, row := range f.Items {
			id, ok := num(row["id"])
			if !ok || existing[id] {
				continue
			}
			if accountWindowHours(row) == 0 {
				continue
			}
			lbl, _ := row["label"].(string)
			if !strings.HasPrefix(lbl, autoPackNamespace) {
				continue
			}
			if typ, ok := num(row["type"]); !ok || typ != 1 {
				continue
			}
			desc, _ := row["description"].(string)
			price := packPriceFromDesc(desc)
			if price == 0 {
				price = fallback
			}
			skus = append(skus, ProductSKU{
				ProductID:  strconv.FormatInt(id, 10),
				Price:      price,
				ChargeGem:  price,
				Consumable: 0,
			})
			existing[id] = true
		}
	}
	if len(skus) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(skus))
	for i, sku := range skus {
		row, ok := d.GamelibProduct(sku.ProductID)
		if !ok {
			continue
		}
		if !d.packWindowOpen(row, now) {
			continue
		}
		if typ, ok := num(row["type"]); ok {
			sku.ProductType = int(typ)
		}
		if name, _ := row["name"].(string); name != "" {
			sku.Name = name
		}
		if desc, _ := row["description"].(string); desc != "" {
			sku.Description = strings.TrimPrefix(desc, "・")
		}
		if sku.ChargeGem == 0 {
			if hc, ok := num(row["debugHC"]); ok {
				sku.ChargeGem = hc
			}
		}
		if sku.Priority == 0 {
			sku.Priority = len(DefaultSteamGemSKUs) + i + 1
		}
		// The catalog's original JPY quote is independent of its grant quantity.
		sku.Price = d.displayProductPrice(sku.ProductID, sku.Price)
		sku.FormattedPrice = formatYen(sku.Price)
		sku.Currency = "JPY"
		// Purchase-cap precedence: override, explicit config, official master text.
		if id, ok := num(row["id"]); ok {
			if ov := d.packOverrideFor(id); ov != nil && ov.LimitedCount > 0 {
				sku.LimitedCount = ov.LimitedCount
			}
		}
		if sku.LimitedCount == 0 {
			sku.LimitedCount = masterPurchaseLimit(row)
		}
		// 倒计时横幅门控：有效窗口截止（override 自定义窗口优先，其次
		// _home/master 日期窗）。账号相对包（startdash/ワンコイン）与章节
		// 触发包保持空——前者客户端已能渲染其横幅，截止值由客户端插件的
		// GetCloseAt 提供；后者的横幅由客户端 trigger 分支独立渲染。
		// end_datetime 转成 JST 墙钟下发：master 字符串是 UTC0（已实证），
		// 客户端按机器本地时区解析——本机=JST 时需 +9h 才得到真实截止。
		if accountWindowHours(row) == 0 && !isTriggerProductRow(row) {
			rel, _ := row["releaseLabel"].(string)
			win := rel
			if home := strings.TrimSuffix(rel, "_home") + "_home"; len(d.releaseRows(home)) > 0 {
				win = home
			}
			if id, ok := num(row["id"]); ok {
				if ov := d.packOverrideFor(id); ov != nil && ov.Mode == PackOverrideWindow && ov.CloseAt != "" {
					sku.EndDatetime = ov.CloseAt
				}
			}
			if sku.EndDatetime == "" {
				for _, r := range d.releaseRows(win) {
					if c, _ := r["closeAt"].(string); c != "" {
						if t, ok := parseReleaseTime(c); ok {
							sku.EndDatetime = t.In(overrideZone).Format("2006/01/02 15:04:05")
						}
					}
				}
			}
		}
		out = append(out, sku.Map())
	}
	return out
}

// GamelibProduct resolves one MasterGamelibProduct row by its numeric id.
func (d *Data) GamelibProduct(id string) (Row, bool) {
	if d == nil {
		return nil, false
	}
	f, ok := d.File("MasterGamelibProduct")
	if !ok {
		return nil, false
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, false
	}
	row, ok := f.ByID[n]
	return row, ok
}

// packWindowOpen reports whether a MasterGamelibProduct row's sale window
// covers now. A manual pack override (force open/closed/custom window)
// outranks everything. startdash-family products (7日間限定, account-relative
// window) bypass the static master window here. Other packs follow the
// sibling "_home" release variant when one exists (the pack's own release
// label is typically open-ended while operations delist via the home
// schedule), and fall back to the pack's own release window otherwise.
func (d *Data) packWindowOpen(row Row, now int64) bool {
	id, _ := num(row["id"])
	if ov := d.packOverrideFor(id); ov != nil {
		switch ov.Mode {
		case PackOverrideOpen:
			return true
		case PackOverrideClosed:
			return false
		case PackOverrideWindow:
			return packOverrideWindowOpen(ov, time.Unix(now, 0))
		}
	}
	rel, _ := row["releaseLabel"].(string)
	if accountWindowHours(row) > 0 {
		// Account-relative packs (startdash, 72h one-coin set) bypass the
		// static master window; the account-age gate lives in httpapi where
		// the account creation time is known.
		return true
	}
	if rel != "" && rel != "release.default" {
		home := strings.TrimSuffix(rel, "_home") + "_home"
		if len(d.releaseRows(home)) > 0 {
			return d.IsOpenedFor(home, now, PlatformSteam, 0)
		}
	}
	return d.IsOpenedFor(rel, now, PlatformSteam, 0)
}

// isStartDashPack matches the startdash product family by the master product
// label (com.heavenburnsred.startdash / startdashselectticket01), not the
// releaseLabel — the release label of the current starter pack
// (release.pack_limited07_old) carries no startdash marker.
func isStartDashPack(row Row) bool {
	lbl, _ := row["label"].(string)
	return strings.Contains(strings.ToLower(lbl), "startdash")
}

// isTriggerProductRow matches chapter-clear trigger products (official logic:
// hidden until the player clears the chapter in triggerChapterLabel, then
// purchasable for triggerSaleDuration from the trigger moment — all handled
// client-side via user_gamelib_product.triggeredAt). The server must not
// force these onto the regular shelf.
func isTriggerProductRow(row Row) bool {
	v, _ := row["isTriggerSales"].(bool)
	return v
}

// accountWindowHours returns the account-relative sale window in hours for
// packs the official server ties to account creation: the startdash family
// (7 days), the 72-hour one-coin SS gacha ticket set, and chapter-trigger
// products with an empty chapter label (their client trigger fires the moment
// the release is opened — i.e. account creation — for triggerSaleDuration).
// 0 = static window.
func accountWindowHours(row Row) int {
	if isStartDashPack(row) {
		return 168
	}
	name, _ := row["name"].(string)
	lbl, _ := row["label"].(string)
	if strings.Contains(name, "72時間限定！ワンコイン") || strings.Contains(strings.ToLower(lbl), "72hoursssgachaticket") {
		return 72
	}
	if isTriggerProductRow(row) {
		if ch, _ := row["triggerChapterLabel"].(string); ch == "" {
			if dur, ok := num(row["triggerSaleDuration"]); ok && dur > 0 {
				return int(dur / 3600)
			}
		}
	}
	return 0
}

// ShopPackState describes one configured pack for the admin scope surface.
type ShopPackState struct {
	ProductID       string
	Name            string
	ReleaseLabel    string
	WindowLabel     string // the release label the verdict came from (may be the _home variant)
	StartDash       bool   // official window is account-relative (7 days from creation)
	WindowOpen      bool   // effective sale window open at now (startdash reports true)
	Override        string // "", open, closed, window
	Status          string // effective verdict: open/upcoming/ended/always/off
	OpenAt          string // effective open bound (display, dash form)
	CloseAt         string // effective close bound (display, dash form)
	Tab             int    // 0=礼包 tab, 1=套组 tab
	OnShelf         bool   // on the served shelf (explicit config, auto-discovery, or override-injected)
	AccountHours    int    // >0: official window is account-relative (168=startdash, 72=one-coin set)
	Trigger         bool   // chapter-clear trigger product (client-side official logic)
	LimitedCount    int    // effective purchase cap (override > config > official default 1)
	CountOverridden bool   // purchase cap comes from the admin override, not config/default
}

// packRowState computes the admin state for one MasterGamelibProduct row.
func (d *Data) packRowState(row Row, now int64, onShelf bool) ShopPackState {
	t := time.Unix(now, 0)
	name, _ := row["name"].(string)
	rel, _ := row["releaseLabel"].(string)
	id, _ := num(row["id"])
	tab, _ := num(row["tab"])
	ov := d.packOverrideFor(id)
	window := rel
	st := ShopStatusOpen
	openAt, closeAt := "", ""
	hours := accountWindowHours(row)
	if hours == 0 {
		home := strings.TrimSuffix(rel, "_home") + "_home"
		if len(d.releaseRows(home)) > 0 {
			window = home
		}
		if ov == nil || ov.Mode == "" {
			// Effective bounds mirror the row the verdict came from.
			// JST 墙钟化下发：master 字符串是 UTC0，+9h 对齐官服游戏内时间
			// （GET 行、插件换算、面板显示三层统一）。
			for _, r := range d.releaseRows(window) {
				if o, _ := r["openAt"].(string); o != "" {
					if t, ok := parseReleaseTime(o); ok {
						openAt = t.In(overrideZone).Format(releaseTimeLayout)
					}
				}
				if c, _ := r["closeAt"].(string); c != "" {
					if t, ok := parseReleaseTime(c); ok {
						closeAt = t.In(overrideZone).Format(releaseTimeLayout)
					}
				}
			}
			if openAt == "" && closeAt == "" {
				st = ShopStatusAlways
			}
		}
	} else {
		st = ShopStatusAlways
	}
	override := ""
	if ov != nil {
		override = ov.Mode
		switch ov.Mode {
		case PackOverrideOpen:
			st = ShopStatusOpen
			openAt, closeAt = "", ""
		case PackOverrideClosed:
			st = ShopStatusEnded
			openAt, closeAt = "", ""
		case PackOverrideWindow:
			st = normalizeOverrideStatus(ov, t)
			openAt, closeAt = ov.OpenAt, ov.CloseAt
		}
	}
	// Off-shelf catalog items without an override are delisted stock: their
	// open-ended release labels are historical, not a sale verdict. The admin
	// table shows "off" for them; force-open/window moves them on-shelf and
	// the window verdict takes over.
	if !onShelf && override == "" {
		st = PackStatusOff
	}
	// Purchase-cap precedence matches the productlist payload.
	lc := 0
	if ov != nil && ov.LimitedCount > 0 {
		lc = ov.LimitedCount
	} else {
		for _, s := range d.shopPacks {
			if s.ProductID == strconv.FormatInt(id, 10) {
				lc = s.LimitedCount
				break
			}
		}
	}
	if lc == 0 {
		lc = masterPurchaseLimit(row)
	}
	return ShopPackState{
		ProductID:       strconv.FormatInt(id, 10),
		Name:            name,
		ReleaseLabel:    rel,
		WindowLabel:     window,
		StartDash:       hours > 0,
		WindowOpen:      d.packWindowOpen(row, now),
		Override:        override,
		Status:          st,
		OpenAt:          openAt,
		CloseAt:         closeAt,
		Tab:             int(tab),
		OnShelf:         onShelf,
		AccountHours:    hours,
		Trigger:         isTriggerProductRow(row),
		LimitedCount:    lc,
		CountOverridden: ov != nil && ov.LimitedCount > 0,
	}
}

// PackCharge returns the credited paid-gem (有償クォーツ) amount for one pack
// product — the same value the productlist charge_gem carries. Explicit
// config wins, then the master row's debugHC, then the parsed description
// price, then the auto-discovery fallback.
func (d *Data) PackCharge(productID string) int64 {
	if d == nil {
		return 0
	}
	for _, s := range d.shopPacks {
		if s.ProductID == productID && s.ChargeGem > 0 {
			return s.ChargeGem
		}
	}
	row, ok := d.GamelibProduct(productID)
	if !ok {
		return 0
	}
	if hc, ok := num(row["debugHC"]); ok && hc > 0 {
		return hc
	}
	desc, _ := row["description"].(string)
	if p := packPriceFromDesc(desc); p > 0 {
		return p
	}
	fb := d.shopPacksAutoPrice
	if fb == 0 {
		fb = defaultAutoPackPrice
	}
	return fb
}

// PackRewardGroup returns one pack product's rewardGroupLabel — the
// MasterReward group holding its non-gem contents.
func (d *Data) PackRewardGroup(productID string) (string, bool) {
	if d == nil {
		return "", false
	}
	row, ok := d.GamelibProduct(productID)
	if !ok {
		return "", false
	}
	g, _ := row["rewardGroupLabel"].(string)
	return g, g != ""
}

// ShopPackStates evaluates the effective pack shelf (explicit config plus
// auto-discovery) against the effective sale windows at now, without the
// account-age filter startdash needs.
func (d *Data) ShopPackStates(now int64) []ShopPackState {
	if d == nil {
		return nil
	}
	out := make([]ShopPackState, 0)
	for _, sku := range d.allPackSKUs(now) {
		row, ok := d.GamelibProduct(sku.ProductID)
		if !ok {
			continue
		}
		out = append(out, d.packRowState(row, now, true))
	}
	return out
}

// AllPackStates lists production packs and seasonal quartz sales, including
// delisted catalog products, for the admin panel. Shelf
// entries come first; the rest are library items that only appear on the
// shelf when force-opened or given an active custom window. Packs whose
// active override injects them into the served shelf count as on-shelf.
func (d *Data) AllPackStates(now int64) []ShopPackState {
	states := d.ShopPackStates(now)
	seen := map[string]bool{}
	for _, st := range states {
		seen[st.ProductID] = true
	}
	injected := map[int64]bool{}
	for _, id := range d.activeOverrideShelfIds(now) {
		injected[id] = true
	}
	// Account-relative packs always ride the shelf (age-gated by httpapi).
	if f, ok := d.File("MasterGamelibProduct"); ok {
		for _, row := range f.Items {
			if id, ok := num(row["id"]); ok && accountWindowHours(row) > 0 {
				lbl, _ := row["label"].(string)
				if strings.HasPrefix(lbl, autoPackNamespace) {
					injected[id] = true
				}
			}
		}
	}
	f, ok := d.File("MasterGamelibProduct")
	if !ok {
		return states
	}
	for _, row := range f.Items {
		id, ok := num(row["id"])
		if !ok {
			continue
		}
		if !isAutoShelfProduct(row) {
			continue
		}
		lbl, _ := row["label"].(string)
		if !strings.HasPrefix(lbl, autoPackNamespace) {
			continue
		}
		pid := strconv.FormatInt(id, 10)
		if seen[pid] {
			continue
		}
		st := d.packRowState(row, now, injected[id])
		states = append(states, st)
	}
	return states
}

func (s ProductSKU) Map() map[string]any {
	return map[string]any{
		"product_id":      s.ProductID,
		"name":            s.Name,
		"description":     s.Description,
		"thumbnail_url":   "",
		"charge_gem":      itoa(s.ChargeGem),
		"free_gem":        itoa(s.FreeGem),
		"increase_gem":    itoa(s.IncreaseGem),
		"bonus_gem":       itoa(s.BonusGem),
		"total_gem":       itoa(s.ChargeGem + s.FreeGem + s.BonusGem),
		"campaign_type":   itoa(int64(s.CampaignType)),
		"campaign_mode":   itoa(int64(s.CampaignMode)),
		"priority":        itoa(int64(s.Priority)),
		"consumable":      itoa(int64(s.Consumable)),
		"limited_count":   itoa(int64(s.LimitedCount)),
		"product_type":    itoa(int64(s.ProductType)),
		"price":           itoa(s.Price),
		"formatted_price": s.FormattedPrice,
		"currency":        s.Currency,
		// 客户端商店卡片倒计时横幅的渲染门控（反汇编
		// UIHcShopWithSubscriptionPresenter::CreatePackProductEntity）：
		// end_datetime / limited_datetime 至少一个非空才走 GetCloseAt 倒计时
		// 路径，两者全空则永不渲染横幅。有真实窗口的包必须下发。
		"end_datetime":     s.EndDatetime,
		"limited_datetime": "",
	}
}

func formatYen(n int64) string {
	s := strconv.FormatInt(n, 10)
	if n < 1000 {
		return "¥" + s
	}
	var b strings.Builder
	b.WriteString("¥")
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
