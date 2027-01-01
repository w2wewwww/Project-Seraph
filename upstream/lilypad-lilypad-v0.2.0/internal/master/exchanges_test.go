package master

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func exchangeFixture(t *testing.T) *Data {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]Row{
		"MasterShop": {
			{"id": 1, "label": "Shop.Event", "name": "event shop", "releaseLabel": "release.default", "consumeMasterCurrencyLabel": "token", "exchangeShopUIType": 0},
			{"id": 2, "label": "Shop.Regular", "name": "regular", "releaseLabel": "release.current", "exchangeShopUIType": 3},
			{"id": 3, "label": "Shop.SharedA", "name": "shared A", "releaseLabel": "release.shared"},
			{"id": 4, "label": "Shop.SharedB", "name": "shared B", "releaseLabel": "release.shared"},
			{"id": 5, "label": "Shop.Lottery", "name": "lottery points", "releaseLabel": "release.exchange.old"},
			{"id": 6, "label": "Shop.NPC", "name": "NPC", "isSatsukiShop": true, "releaseLabel": "release.current"},
		},
		"MasterLimitedExchangeShop": {{"id": 11, "label": "LimitedExchangeShop.Old", "masterShopId": "Shop.Event", "releaseLabel": "release.old", "shopPeriod": "release.grace"}},
		"MasterSideEvent":           {{"id": 12, "label": "SideEvent.Old", "name": "old collaboration", "releaseLabel": "release.current", "limitedExchangeShopLabel": "LimitedExchangeShop.Old"}},
		"MasterLotteryShop":         {{"id": 13, "label": "Lottery.Example", "name": "lottery banner", "masterShopId": 5, "releaseLabel": "release.current"}},
		"MasterCurrency":            {{"id": 14, "label": "token", "name": "event token"}},
		"MasterShopItem": {
			{"id": 15, "label": "Goods.Event", "masterShopLabelList": []string{"Shop.Event"}, "releaseLabel": "release.goods.old", "visibleCondition": "HasToken"},
			{"id": 16, "label": "Goods.Shared", "masterShopLabelList": []string{"Shop.SharedA", "Shop.SharedB"}, "releaseLabel": "release.goods.shared"},
		},
		"MasterStory": {{"id": 17, "label": "Story.Example", "releaseLabel": "release.shared"}},
		"MasterRelease": {
			{"id": 21, "label": "release.current", "openAt": "2000-01-01 00:00:00", "closeAt": "2099-01-01 00:00:00"},
			{"id": 22, "label": "release.old", "openAt": "2020-01-01 00:00:00", "closeAt": "2020-01-10 00:00:00"},
			{"id": 23, "label": "release.grace", "openAt": "2020-01-01 00:00:00", "closeAt": "2020-01-13 00:00:00"},
			{"id": 24, "label": "release.exchange.old", "openAt": "2020-01-01 00:00:00", "closeAt": "2020-01-13 00:00:00"},
			{"id": 25, "label": "release.goods.old", "closeAt": "2020-01-13 00:00:00"},
			{"id": 26, "label": "release.shared"},
			{"id": 27, "label": "release.goods.shared"},
		},
	}
	for name, rows := range files {
		raw, err := json.Marshal(map[string]any{"items": rows})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	d.SetExchangeOverridesPath(filepath.Join(t.TempDir(), "exchange.json"))
	d.SetEventOverridesPath(filepath.Join(t.TempDir(), "events.json"))
	return d
}

func exchangeRow(t *testing.T, d *Data, label string, now int64) ExchangeShop {
	t.Helper()
	shops, _, err := d.ExchangeShops(now)
	if err != nil {
		t.Fatal(err)
	}
	for _, shop := range shops {
		if shop.Label == label {
			return shop
		}
	}
	t.Fatalf("shop %s not found", label)
	return ExchangeShop{}
}

func exchangeNow() int64 { return time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC).Unix() }

func TestExchangeCatalogDoesNotInheritActivityOrLotteryOpening(t *testing.T) {
	d := exchangeFixture(t)
	if err := d.SetEventOverride("SideEvent.Old", "open", "", ""); err != nil {
		t.Fatal(err)
	}
	shops, releases, err := d.ExchangeShops(exchangeNow())
	if err != nil || len(shops) != 5 || len(releases) != 0 {
		t.Fatal("unexpected catalogue", len(shops), releases, err)
	}
	old := exchangeRow(t, d, "Shop.Event", exchangeNow())
	if old.EffectiveOpen || old.Override != nil || old.Name != "old collaboration" || old.CurrencyName != "event token" || old.ItemCount != 1 {
		t.Fatal("activity override changed the exchange schedule", old)
	}
	if exchangeRow(t, d, "Shop.Lottery", exchangeNow()).EffectiveOpen {
		t.Fatal("an open lottery force-opened its expired point exchange")
	}
	pool := exchangeRow(t, d, "Shop.Lottery", exchangeNow())
	if pool.Related != "Lottery.Example" || pool.Name != "lottery points" {
		t.Fatal("lottery relationship or existing shop name lost", pool)
	}
	if !exchangeRow(t, d, "Shop.Regular", exchangeNow()).EffectiveOpen {
		t.Fatal("officially active exchange was hidden")
	}
	if _, ok := d.ExchangeShopLabel("Shop.NPC"); ok {
		t.Fatal("Satsuki shop admitted to exchange management")
	}
	if label, ok := d.ExchangeShopLabel("LimitedExchangeShop.Old"); !ok || label != "Shop.Event" {
		t.Fatal("limited master identity not resolved", label, ok)
	}
}

func TestExchangeOfficialWindowChecksEveryOwnGate(t *testing.T) {
	d := exchangeFixture(t)
	now := time.Date(2020, 1, 11, 0, 0, 0, 0, time.UTC).Unix()
	shop := exchangeRow(t, d, "Shop.Event", now)
	if shop.EffectiveOpen || shop.OfficialWindow.CloseUnix != time.Date(2020, 1, 10, 0, 0, 0, 0, time.UTC).Unix() {
		t.Fatal("entry and exchange period were not intersected", shop)
	}
}

func TestExchangeDisplayNamesResolveEmptyMasterNames(t *testing.T) {
	d := exchangeFixture(t)
	shops, _ := d.File("MasterShop")
	shops.Items[4]["name"] = ""
	shops.Items[4]["consumeMasterItemLabel"] = "Lottery.Points"
	d.files["MasterItem"] = &File{Items: []Row{{"label": "Lottery.Points", "name": ""}}}
	pool := exchangeRow(t, d, "Shop.Lottery", exchangeNow())
	if pool.Name != "lottery banner" || pool.CurrencyName != "Lottery.Points" {
		t.Fatal("empty names concealed the banner or point currency", pool)
	}
}

func TestExchangeWindowBoundsAndAutoRestore(t *testing.T) {
	d := exchangeFixture(t)
	if err := d.SetExchangeOverride("LimitedExchangeShop.Old", "window", "2026/11/27 21:00:00", "2026-11-27 21:00:02"); err != nil {
		t.Fatal(err)
	}
	open := exchangeNow()
	for _, tc := range []struct {
		offset int64
		want   bool
	}{{-1, false}, {0, true}, {2, true}, {3, false}} {
		if got := exchangeRow(t, d, "Shop.Event", open+tc.offset).EffectiveOpen; got != tc.want {
			t.Fatalf("at offset %d open=%v want=%v", tc.offset, got, tc.want)
		}
	}
	shop := exchangeRow(t, d, "Shop.Event", open)
	if shop.Override.OpenAt != "2026-11-27 21:00:00" || shop.Window.OpenUnix != open {
		t.Fatal("JST was not normalized correctly", shop)
	}
	if err := d.SetExchangeOverride("Shop.Event", "auto", "", ""); err != nil {
		t.Fatal(err)
	}
	shop = exchangeRow(t, d, "Shop.Event", open)
	if shop.EffectiveOpen || shop.Override != nil {
		t.Fatal("auto retained a forced opening", shop)
	}
}

func TestExchangeUnboundedAndInvalidWindowsDoNotEraseOverrides(t *testing.T) {
	d := exchangeFixture(t)
	if err := d.SetExchangeOverride("Shop.Event", "window", "2026-11-27 21:00:00", ""); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ mode, open, close string }{
		{"window", "bad", "2026-11-28 21:00:00"},
		{"window", "2026-11-28 21:00:00", "2026-11-27 21:00:00"},
		{"window", "", ""}, {"open", "2000-01-01 00:00:00", ""}, {"unknown", "", ""},
	} {
		if err := d.SetExchangeOverride("Shop.Event", tc.mode, tc.open, tc.close); err == nil {
			t.Fatal("invalid override accepted", tc)
		}
	}
	shop := exchangeRow(t, d, "Shop.Event", exchangeNow()+365*86400)
	if !shop.EffectiveOpen || shop.Override.CloseAt != "" {
		t.Fatal("invalid edit changed long-term opening", shop)
	}
	if err := d.SetExchangeOverride("made-up-shop", "open", "", ""); err == nil {
		t.Fatal("unknown exchange identity accepted")
	}
}

func TestExchangePersistenceReloadAndConcurrentEdits(t *testing.T) {
	d := exchangeFixture(t)
	labels := []string{"Shop.Event", "Shop.Regular", "Shop.Lottery"}
	var wg sync.WaitGroup
	errs := make(chan error, len(labels))
	for _, label := range labels {
		wg.Add(1)
		go func(label string) {
			defer wg.Done()
			errs <- d.SetExchangeOverride(label, "closed", "", "")
		}(label)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	other := &Data{files: d.files}
	other.SetExchangeOverridesPath(d.exchangeOverridesPath)
	for _, label := range labels {
		if row := exchangeRow(t, other, label, exchangeNow()); row.Override == nil || row.Override.Mode != "closed" || row.EffectiveOpen {
			t.Fatal("concurrent edit not persisted", row)
		}
	}
	raw, _ := json.Marshal(exchangeOverrideDocument{Version: 1, Overrides: map[string]ExchangeOverride{"Shop.Event": {Mode: "open"}}})
	if err := os.WriteFile(d.exchangeOverridesPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(d.exchangeOverridesPath, time.Now(), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if row := exchangeRow(t, other, "Shop.Event", exchangeNow()); !row.EffectiveOpen {
		t.Fatal("external edit not reloaded", row)
	}
	if err := os.Remove(d.exchangeOverridesPath); err != nil {
		t.Fatal(err)
	}
	if row := exchangeRow(t, other, "Shop.Event", exchangeNow()); row.Override != nil || row.EffectiveOpen {
		t.Fatal("removed overrides file left a sticky opening", row)
	}
}

func TestExchangeReleaseOverridesDoNotChangeUnrelatedOrMixedOwners(t *testing.T) {
	d := exchangeFixture(t)
	if err := d.SetExchangeOverride("Shop.SharedA", "open", "", ""); err != nil {
		t.Fatal(err)
	}
	_, releases, err := d.ExchangeShops(exchangeNow())
	if err != nil || len(releases) != 0 {
		t.Fatal("shared/auto release changed", releases, err)
	}
	if err := d.SetExchangeOverride("Shop.SharedB", "open", "", ""); err != nil {
		t.Fatal(err)
	}
	_, releases, err = d.ExchangeShops(exchangeNow())
	if err != nil || len(releases) != 1 || releases[0].Label != "release.goods.shared" {
		t.Fatal("exclusive goods gate not synchronized or story gate changed", releases, err)
	}
	if err := d.SetExchangeOverride("Shop.SharedB", "closed", "", ""); err != nil {
		t.Fatal(err)
	}
	_, releases, err = d.ExchangeShops(exchangeNow())
	if err != nil || len(releases) != 0 {
		t.Fatal("conflicting owners changed shared gate", releases, err)
	}
	if !exchangeRow(t, d, "Shop.SharedA", exchangeNow()).EffectiveOpen || exchangeRow(t, d, "Shop.SharedB", exchangeNow()).EffectiveOpen {
		t.Fatal("shared gate prevented independent shop control")
	}
}

func TestExchangeReleaseOverridesRespectUnmanagedOwners(t *testing.T) {
	for _, kind := range []string{"npc", "invalid-shop", "unmanaged-limited", "orphan-item", "npc-item", "nested-story"} {
		t.Run(kind, func(t *testing.T) {
			d := exchangeFixture(t)
			const release = "release.unmanaged_shared"
			shops, _ := d.File("MasterShop")
			shops.Items[1]["releaseLabel"] = release
			switch kind {
			case "npc":
				shops.Items[5]["releaseLabel"] = release
			case "invalid-shop":
				shops.Items = append(shops.Items, Row{"label": "Shop.Invalid", "releaseLabel": release})
			case "unmanaged-limited":
				limited, _ := d.File("MasterLimitedExchangeShop")
				limited.Items = append(limited.Items, Row{"label": "Limited.Unmanaged", "masterShopId": "Shop.Missing", "shopPeriod": release})
			case "orphan-item", "npc-item":
				items, _ := d.File("MasterShopItem")
				item := Row{"label": "Goods.Unmanaged", "releaseLabel": release}
				if kind == "npc-item" {
					item["masterShopLabelList"] = []string{"Shop.NPC"}
				}
				items.Items = append(items.Items, item)
			case "nested-story":
				stories, _ := d.File("MasterStory")
				stories.Items = append(stories.Items, Row{"label": "Story.Nested", "releases": []any{map[string]any{"labels": []string{release}}}})
			}
			if err := d.SetExchangeOverride("Shop.Regular", "open", "", ""); err != nil {
				t.Fatal(err)
			}
			_, releases, err := d.ExchangeShops(exchangeNow())
			if err != nil || len(releases) != 0 {
				t.Fatal("unmanaged owner's shared gate was overridden", releases, err)
			}
			if !exchangeRow(t, d, "Shop.Regular", exchangeNow()).EffectiveOpen {
				t.Fatal("unmanaged owner prevented independent exchange opening")
			}
		})
	}
}

func TestExchangeBrokenConfigFailsWithoutPublishingAnEdit(t *testing.T) {
	d := exchangeFixture(t)
	if err := d.SetExchangeOverride("Shop.Event", "open", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		`{"version":2,"overrides":{}}`,
		`{"version":1,"overrides":{"Shop.Event":{"mode":"window","openAt":"bad"}}}`,
		`{"version":1,"overrides":{}} {}`,
	} {
		if err := os.WriteFile(d.exchangeOverridesPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := d.ExchangeShops(exchangeNow()); err == nil {
			t.Fatal("broken override configuration accepted")
		}
		if err := d.SetExchangeOverride("Shop.Event", "closed", "", ""); err == nil {
			t.Fatal("broken file overwritten as a valid edit")
		}
		if d.exchangeOverrides["Shop.Event"].Mode != "open" {
			t.Fatal("failed edit published a new mode")
		}
	}
	d.SetExchangeOverridesPath("")
	if err := d.SetExchangeOverride("Shop.Event", "open", "", ""); err == nil {
		t.Fatal("unconfigured persistence acknowledged")
	}
	if exchangeRow(t, d, "Shop.Event", exchangeNow()).Override != nil {
		t.Fatal("unpersisted override published")
	}
}

func TestExchangeOptionalCurrentMaster(t *testing.T) {
	dir := os.Getenv("LILYPAD_DATA_DIR")
	if dir == "" {
		t.Skip("set LILYPAD_DATA_DIR for supplied exchange-master checks")
	}
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	shops, _, err := d.ExchangeShops(time.Now().Unix())
	if err != nil || len(shops) == 0 {
		t.Fatal("empty current exchange catalogue", err)
	}
	ids := map[int64]bool{}
	labels := map[string]bool{}
	for _, shop := range shops {
		if shop.ID == 0 || shop.Label == "" || ids[shop.ID] || labels[shop.Label] {
			t.Fatal("invalid or duplicate exchange identity", shop.ID, shop.Label)
		}
		ids[shop.ID], labels[shop.Label] = true, true
	}
}
