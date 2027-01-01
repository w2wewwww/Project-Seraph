package master

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestProductListDefaultLadder(t *testing.T) {
	products := (*Data)(nil).ProductList(0)
	if len(products) != len(DefaultSteamGemSKUs) {
		t.Fatalf("default ladder %d want %d", len(products), len(DefaultSteamGemSKUs))
	}
	first := products[0]
	if first["product_id"] != "115093001" || first["charge_gem"] != "130" || first["formatted_price"] != "¥160" {
		t.Fatalf("first sku = %v", first)
	}
	if products[2]["formatted_price"] != "¥1,000" {
		t.Fatalf("comma yen = %v", products[2]["formatted_price"])
	}
}

func TestFormatYen(t *testing.T) {
	if got := formatYen(160); got != "¥160" {
		t.Fatal(got)
	}
	if got := formatYen(10000); got != "¥10,000" {
		t.Fatal(got)
	}
}

// TestProductListShopPacks covers the configured pack shelf: master describes
// the SKU (name, description, type 1) and supplies the paid quartz when the
// config leaves it out, an id master does not know is never served, and packs
// follow their official MasterRelease window (startdash-family products are
// account-relative and bypass the static window; a closed non-startdash
// window hides the pack).
func TestProductListShopPacks(t *testing.T) {
	d := &Data{files: map[string]*File{}}
	packRow := Row{"id": 115004001, "label": "com.heavenburnsred.startdash", "type": 1,
		"name":        "7日間限定！スタートダッシュパック",
		"description": "・有償クォーツ × 3000\n[オマケ]・バトルレポートⅠ × 100",
		"debugHC":     3000, "releaseLabel": "release.pack_limited07_old"}
	expiredRow := Row{"id": 115004356, "label": "com.heavenburnsred.pack211", "type": 1,
		"name": "ハロウィン プレミアムパックA", "debugHC": 10000,
		"releaseLabel": "release.pack_Halloween2026"}
	openRow := Row{"id": 115004357, "label": "com.heavenburnsred.pack212", "type": 1,
		"name": "ハロウィン プレミアムパックB", "debugHC": 4750,
		"releaseLabel": "release.pack_Halloween2026_02"}
	d.files["MasterGamelibProduct"] = &File{
		Items: []Row{packRow, expiredRow, openRow},
		ByID:  map[int64]Row{115004001: packRow, 115004356: expiredRow, 115004357: openRow},
	}
	d.files["MasterRelease"] = &File{
		Items: []Row{
			// pack211's own release is open-ended; the _home variant carries the
			// operations window and is already closed -> pack hidden.
			{"id": 1, "label": "release.pack_Halloween2026", "openAt": "", "closeAt": ""},
			{"id": 2, "label": "release.pack_Halloween2026_home", "openAt": "2026/10/16 02:00:00", "closeAt": "2026/10/28 01:59:59"},
			{"id": 3, "label": "release.pack_Halloween2026_02", "openAt": "", "closeAt": ""},
			{"id": 4, "label": "release.pack_Halloween2026_02_home", "openAt": "2026/10/30 02:00:00", "closeAt": "2026/11/13 01:59:59"},
		},
	}
	d.SetShopPacks([]ProductSKU{
		{ProductID: "115004001", Price: 4800, Consumable: 1},
		{ProductID: "115004356", Price: 10000, Consumable: 1},
		{ProductID: "115004357", Price: 4750, Consumable: 1},
		{ProductID: "115099999", Price: 100},
	})
	// 2026-11-01: inside pack212's _home window (10/30→11/13), outside pack211's.
	products := d.ProductList(1_793_600_000)
	// startdash bypasses the window; pack211's window closed; pack212's is open.
	if len(products) != len(DefaultSteamGemSKUs)+2 {
		t.Fatalf("products %d want %d", len(products), len(DefaultSteamGemSKUs)+2)
	}
	pack := products[len(DefaultSteamGemSKUs)]
	if pack["product_id"] != "115004001" || pack["price"] != "4800" || pack["formatted_price"] != "¥4,800" {
		t.Fatalf("pack = %v", pack)
	}
	if pack["charge_gem"] != "3000" || pack["total_gem"] != "3000" || pack["product_type"] != "1" {
		t.Fatalf("pack contents = %v", pack)
	}
	if pack["priority"] != strconv.Itoa(len(DefaultSteamGemSKUs)+1) || pack["consumable"] != "1" {
		t.Fatalf("pack shelf = %v", pack)
	}
	if name, _ := pack["name"].(string); name == "" {
		t.Fatalf("pack name not taken from master: %v", pack)
	}
	for _, p := range products[len(DefaultSteamGemSKUs)+1:] {
		if p["product_id"] != "115004357" {
			t.Fatalf("expired window pack served: %v", p)
		}
	}
}

// TestProductListAutoPacks covers master-data shelf discovery: production-
// namespace packs with a dated open window are auto-served (price parsed from
// the description), open-ended evergreen packs are not, dev1/qa1 namespace
// duplicates are not, and explicitly configured ids are never duplicated.
func TestProductListAutoPacks(t *testing.T) {
	d := &Data{files: map[string]*File{}}
	autoRow := Row{"id": 115004359, "label": "com.heavenburnsred.item39", "type": 1,
		"name":         "ハロウィン ピースセット",
		"description":  "・プラチナガチャ10連チケット × 1\n・[ピース] × 10",
		"releaseLabel": "release.pack_Halloween2026_02"}
	evergreen := Row{"id": 115004001, "label": "com.heavenburnsred.packMC03", "type": 1,
		"name": "プレミアムパック", "description": "・有償クォーツ × 10000",
		"releaseLabel": "release.pack_MC03"}
	devRow := Row{"id": 115001359, "label": "net.wrightflyer.lily.dev1.item39", "type": 1,
		"name": "dev ハロウィン ピースセット", "description": "", "releaseLabel": "release.pack_Halloween2026_02"}
	d.files["MasterGamelibProduct"] = &File{
		Items: []Row{autoRow, evergreen, devRow},
		ByID:  map[int64]Row{115004359: autoRow, 115004001: evergreen, 115001359: devRow},
	}
	d.files["MasterRelease"] = &File{
		Items: []Row{
			{"id": 1, "label": "release.pack_Halloween2026_02", "openAt": "", "closeAt": ""},
			{"id": 2, "label": "release.pack_Halloween2026_02_home", "openAt": "2026/10/30 02:00:00", "closeAt": "2026/11/11 01:59:59"},
			{"id": 3, "label": "release.pack_MC03", "openAt": "", "closeAt": ""},
		},
	}
	d.SetShopPacks([]ProductSKU{{ProductID: "115004359", Price: 4900, ChargeGem: 4750, Consumable: 1}})
	d.SetShopPacksAuto(true, 0)
	// 2026-11-01: inside the _home window.
	products := d.ProductList(1_793_600_000)
	if len(products) != len(DefaultSteamGemSKUs)+1 {
		t.Fatalf("products %d want %d", len(products), len(DefaultSteamGemSKUs)+1)
	}
	pack := products[len(DefaultSteamGemSKUs)]
	if pack["product_id"] != "115004359" || pack["price"] != "4900" || pack["charge_gem"] != "4750" {
		t.Fatalf("explicit pack must win over auto: %v", pack)
	}

	// Without the explicit entry the same pack is auto-served with the price
	// parsed from its description; no quartz named -> fallback price.
	d.SetShopPacks(nil)
	d.SetShopPacksAuto(true, 4900)
	products = d.ProductList(1_793_600_000)
	if len(products) != len(DefaultSteamGemSKUs)+1 {
		t.Fatalf("auto products %d want %d", len(products), len(DefaultSteamGemSKUs)+1)
	}
	pack = products[len(DefaultSteamGemSKUs)]
	if pack["product_id"] != "115004359" {
		t.Fatalf("auto pack = %v", pack)
	}
	if pack["price"] != "4900" || pack["consumable"] != "0" {
		t.Fatalf("auto pack shelf = %v", pack)
	}

	// Outside the window (2027) nothing auto-served.
	if got := d.ProductList(1_800_000_000); len(got) != len(DefaultSteamGemSKUs) {
		t.Fatalf("expired auto shelf = %d want %d", len(got), len(DefaultSteamGemSKUs))
	}

	// Disabled -> discovery off.
	d.SetShopPacksAuto(false, 0)
	if got := d.ProductList(1_793_600_000); len(got) != len(DefaultSteamGemSKUs) {
		t.Fatalf("disabled auto shelf = %d want %d", len(got), len(DefaultSteamGemSKUs))
	}
}

// TestPackOverrideSemantics covers the manual pack overrides: force open wins
// over an expired window, force closed wins over an open one, a custom window
// replaces the effective verdict, and "auto" reverts.
func TestPackOverrideSemantics(t *testing.T) {
	d := &Data{files: map[string]*File{}}
	packRow := Row{"id": 115004356, "label": "com.heavenburnsred.pack211", "type": 1,
		"name": "ハロウィン プレミアムパックA", "debugHC": 10000,
		"releaseLabel": "release.pack_Halloween2026"}
	d.files["MasterGamelibProduct"] = &File{Items: []Row{packRow}, ByID: map[int64]Row{115004356: packRow}}
	d.files["MasterRelease"] = &File{Items: []Row{
		{"id": 1, "label": "release.pack_Halloween2026", "openAt": "", "closeAt": ""},
		{"id": 2, "label": "release.pack_Halloween2026_home", "openAt": "2026/10/16 02:00:00", "closeAt": "2026/10/28 01:59:59"},
	}}
	d.SetShopPacks([]ProductSKU{{ProductID: "115004356", Price: 10000, Consumable: 1}})
	d.SetPackOverridesPath(filepath.Join(t.TempDir(), "shop-pack-overrides.json"))

	// 2026-11-07: the _home window (closed 10/28) makes the pack inactive.
	if d.ProductList(1_793_600_000) == nil {
		t.Fatal("sanity: productlist nil")
	}
	if states := d.ShopPackStates(1_793_600_000); len(states) != 1 || states[0].WindowOpen {
		t.Fatalf("pack should be inactive after the _home window: %+v", states)
	}

	// Force open: registered despite the expired window.
	if err := d.SetPackOverride(115004356, "open", "", ""); err != nil {
		t.Fatal(err)
	}
	if states := d.ShopPackStates(1_793_600_000); len(states) != 1 || !states[0].WindowOpen || states[0].Override != "open" {
		t.Fatalf("force open not applied: %+v", states)
	}
	if got := d.ProductList(1_793_600_000); len(got) != len(DefaultSteamGemSKUs)+1 {
		t.Fatalf("force-open pack not served: %d", len(got))
	}

	// Custom window: open again until 2027.
	if err := d.SetPackOverride(115004356, "window", "", "2027-01-01 00:00:00"); err != nil {
		t.Fatal(err)
	}
	if states := d.ShopPackStates(1_793_600_000); len(states) != 1 || !states[0].WindowOpen || states[0].Override != "window" {
		t.Fatalf("window override not applied: %+v", states)
	}

	// Force closed over an open override.
	if err := d.SetPackOverride(115004356, "closed", "", ""); err != nil {
		t.Fatal(err)
	}
	if states := d.ShopPackStates(1_793_600_000); len(states) != 1 || states[0].WindowOpen || states[0].Override != "closed" {
		t.Fatalf("force closed not applied: %+v", states)
	}

	// Auto reverts to the expired-window verdict.
	if err := d.SetPackOverride(115004356, "auto", "", ""); err != nil {
		t.Fatal(err)
	}
	if states := d.ShopPackStates(1_793_600_000); len(states) != 1 || states[0].WindowOpen || states[0].Override != "" {
		t.Fatalf("auto revert not applied: %+v", states)
	}

	// Invalid mode rejected.
	if err := d.SetPackOverride(115004356, "bogus", "", ""); err == nil {
		t.Fatal("invalid mode accepted")
	}
}

func seasonalQuartzTestData() *Data {
	row := Row{"id": 9001, "label": autoPackNamespace + "sale_fixture", "type": 0,
		"isSale": true, "name": "季節の石英特売", "description": "・有償クォーツ × 1350",
		"webShopTagList": []any{"期間限定", "1人5回まで"}, "releaseLabel": "release.sale.fixture"}
	copyRow := func(id int64, fields Row) Row {
		copy := Row{}
		for key, value := range row {
			copy[key] = value
		}
		copy["id"] = id
		for key, value := range fields {
			copy[key] = value
		}
		return copy
	}
	rows := []Row{row,
		copyRow(9002, Row{"isSale": false}),
		copyRow(9003, Row{"type": 2}),
		copyRow(9004, Row{"label": "synthetic.dev.sale"}),
		copyRow(9005, Row{"releaseLabel": "release.always"}),
		copyRow(9006, Row{"description": ""}),
		copyRow(115093008, Row{}),
	}
	byID := map[int64]Row{}
	for _, entry := range rows {
		id, _ := num(entry["id"])
		byID[id] = entry
	}
	d := &Data{files: map[string]*File{
		"MasterGamelibProduct": {Items: rows, ByID: byID},
		"MasterRelease": {Items: []Row{
			{"id": 1, "label": "release.sale.fixture", "openAt": "", "closeAt": ""},
			{"id": 2, "label": "release.sale.fixture_home", "openAt": "2026/01/01 02:00:00", "closeAt": "2026/01/03 01:59:59"},
			{"id": 3, "label": "release.always", "openAt": "", "closeAt": ""},
		}},
	}}
	d.SetShopPacksAuto(true, 4750)
	return d
}

func TestSeasonalQuartzSaleWindowAndCatalog(t *testing.T) {
	d := seasonalQuartzTestData()
	open := time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC).Unix()
	close := time.Date(2026, 1, 3, 1, 59, 59, 0, time.UTC).Unix()
	for _, test := range []struct {
		name string
		now  int64
		want bool
	}{
		{"before", open - 1, false}, {"open", open, true},
		{"inside", close - 1, true}, {"close", close, true}, {"after", close + 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			products := d.ProductList(test.now)
			var sale map[string]any
			ladderCount := 0
			for _, product := range products {
				switch product["product_id"] {
				case "9001":
					if sale != nil {
						t.Fatal("quartz sale duplicated")
					}
					sale = product
				case "115093008":
					ladderCount++
				}
			}
			if (sale != nil) != test.want || ladderCount != 1 {
				t.Fatalf("sale present=%v want=%v, fixed ladder copies=%d", sale != nil, test.want, ladderCount)
			}
			wantCount := len(DefaultSteamGemSKUs)
			if test.want {
				wantCount++
				for key, expected := range map[string]string{
					"product_type": "0", "consumable": "1", "limited_count": "5",
					"charge_gem": "1350", "total_gem": "1350", "price": "1350",
					"end_datetime": "2026/01/03 10:59:59",
				} {
					if sale[key] != expected {
						t.Fatalf("%s=%v want=%s", key, sale[key], expected)
					}
				}
			}
			if len(products) != wantCount {
				t.Fatalf("non-sale, non-production, undated or unknown-amount product leaked: %d want %d", len(products), wantCount)
			}
			found := false
			for _, state := range d.AllPackStates(test.now) {
				if state.ProductID == "9001" {
					found = true
					if state.LimitedCount != 5 || state.OnShelf != test.want {
						t.Fatalf("catalog disagrees with shelf: %+v", state)
					}
				}
			}
			if !found {
				t.Fatal("seasonal quartz sale missing from admin catalog")
			}
		})
	}
}

func TestSeasonalQuartzSaleConfigAndOverrides(t *testing.T) {
	d := seasonalQuartzTestData()
	now := time.Date(2026, 1, 2, 2, 0, 0, 0, time.UTC).Unix()
	d.SetPackOverridesPath(filepath.Join(t.TempDir(), "overrides.json"))
	d.SetShopPacks([]ProductSKU{{ProductID: "9001", Price: 600, ChargeGem: 1000, Consumable: 1, LimitedCount: 3}})
	check := func(price, charge string, count int) {
		t.Helper()
		found := 0
		for _, product := range d.ProductList(now) {
			if product["product_id"] == "9001" {
				found++
				if product["price"] != price || product["charge_gem"] != charge || product["limited_count"] != strconv.Itoa(count) {
					t.Fatalf("config/override precedence failed: %v", product)
				}
			}
		}
		if found != 1 {
			t.Fatalf("sale copies=%d want=1", found)
		}
		for _, state := range d.AllPackStates(now) {
			if state.ProductID == "9001" && (state.LimitedCount != count || state.CloseAt != "2026-01-03 10:59:59") {
				t.Fatalf("cap-only override changed master window or cap: %+v", state)
			}
		}
	}
	check("600", "1000", 3)
	if err := d.SetPackLimitedCount(9001, 4); err != nil {
		t.Fatal(err)
	}
	check("600", "1000", 4)
	if err := d.SetPackOverride(9001, PackOverrideClosed, "", ""); err != nil {
		t.Fatal(err)
	}
	for _, product := range d.ProductList(now) {
		if product["product_id"] == "9001" {
			t.Fatal("force-closed quartz sale served")
		}
	}
	if err := d.SetPackOverride(9001, PackOverrideAuto, "", ""); err != nil {
		t.Fatal(err)
	}
	check("600", "1000", 3)
	d.SetShopPacks(nil)
	d.SetShopPacksAuto(false, 0)
	if len(d.ProductList(now)) != len(DefaultSteamGemSKUs) {
		t.Fatal("automatic quartz sale served while discovery disabled")
	}
	if err := d.SetPackOverride(9001, PackOverrideOpen, "", ""); err != nil {
		t.Fatal(err)
	}
	for _, product := range d.ProductList(now) {
		if product["product_id"] == "9001" && product["limited_count"] == "5" {
			return
		}
	}
	t.Fatal("explicit open override did not inject seasonal quartz sale")
}

func TestMasterPurchaseLimitSources(t *testing.T) {
	for _, test := range []struct {
		row  Row
		want int
	}{
		{Row{"webShopTagList": []any{"期間限定", "1人5回まで"}}, 5},
		{Row{"webShopTagList": []string{"1人5回まで"}, "name": "9回まで！"}, 5},
		{Row{"name": "[3回限定] チケットセット"}, 3},
		{Row{"webShopTagList": []any{123, nil}, "name": "2回まで！"}, 2},
		{Row{"webShopTagList": []any{"999999999999999999999999999999回まで"}}, 1},
		{Row{"name": "通常の礼包"}, 1},
	} {
		if got := masterPurchaseLimit(test.row); got != test.want {
			t.Fatalf("masterPurchaseLimit(%v)=%d want=%d", test.row, got, test.want)
		}
	}
}
