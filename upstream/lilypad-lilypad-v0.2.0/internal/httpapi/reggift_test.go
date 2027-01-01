package httpapi

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"lilypad/internal/config"
	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/sign"
)

func regGiftMaster(t *testing.T) *master.Data {
	t.Helper()
	return writeMasterDefs(t, map[string][]map[string]any{
		"MasterReward": {
			{"id": 900000001, "groupLabel": "Reward.Test.RegGift", "category": 1, "num": 10,
				"masterLabel": "TestTicket", "masterReasonLabel": "reason.TestGift"},
			{"id": 900000002, "groupLabel": "Reward.Test.RegGift", "category": 99, "num": 300, "masterLabel": ""},
			{"id": 900000003, "groupLabel": "Reward.Test.HardCurrency", "category": 99, "num": 50},
			{"id": 900000004, "groupLabel": "Reward.Test.Invalid", "category": 99, "num": 0},
		},
		"MasterItem":   {{"id": 7040009, "label": "TestTicket", "category": 0, "name": "テストチケット"}},
		"MasterReason": {{"id": 114000007, "label": "reason.TestGift"}, {"id": 114000008, "label": defaultRegGiftReason}},
	})
}

func TestBuildRegGifts(t *testing.T) {
	md := regGiftMaster(t)
	gifts, err := buildRegGifts(md, []config.NewPlayerGift{
		{RewardGroup: "Reward.Test.RegGift"},
		{ItemLabel: "TestTicket", Num: 3},
		{Category: 99, Num: 20},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gifts) != 4 {
		t.Fatalf("gifts = %+v", gifts)
	}
	if gifts[0] != (regGiftRow{category: 1, itemID: 7040009, num: 10, reasonID: 114000007, rewardID: 900000001}) {
		t.Fatalf("group item row = %+v", gifts[0])
	}
	if gifts[1] != (regGiftRow{category: 99, num: 300, reasonID: 114000008, rewardID: 900000002}) {
		t.Fatalf("group quartz row = %+v", gifts[1])
	}
	if gifts[2] != (regGiftRow{category: 1, itemID: 7040009, num: 3, reasonID: 114000008}) {
		t.Fatalf("explicit item row = %+v", gifts[2]) // default ops-gift reason
	}
	if gifts[3] != (regGiftRow{category: 99, num: 20, reasonID: 114000008}) {
		t.Fatalf("explicit quartz row = %+v", gifts[3])
	}

	for _, bad := range [][]config.NewPlayerGift{
		{{RewardGroup: "Reward.Test.Missing"}},
		{{RewardGroup: "Reward.Test.Invalid"}},
		{{ItemLabel: "NoSuchItem", Num: 1}},
		{{Category: 7, ItemID: 1, Num: 1}},
	} {
		if _, err := buildRegGifts(md, bad); err == nil {
			t.Fatalf("bad entry %+v accepted", bad)
		}
	}
	if out, err := buildRegGifts(md, nil); err != nil || out != nil {
		t.Fatalf("empty config: %v %v", out, err)
	}
	if _, err := buildRegGifts(nil, []config.NewPlayerGift{{Category: 99, Num: 1}}); err == nil {
		t.Fatal("gifts without master data accepted")
	}
}

func TestMintNewPlayerGiftsDisabled(t *testing.T) {
	s := &Server{}
	if n, err := s.mintNewPlayerGifts(context.Background(), 1000001); n != 0 || err != nil {
		t.Fatalf("disabled mint: n=%d err=%v", n, err)
	}
}

func TestRegistrationGiftsConfirmReceiveAndCleanup(t *testing.T) {
	ctx := context.Background()
	base := newSeededEconomyServer(t)
	cfg := &config.Config{Constants: config.Constants{
		NewPlayerGiftDays: 30,
		NewPlayerGifts:    []config.NewPlayerGift{{Category: 99, Num: 3000}, {RewardGroup: "Reward.HCShop.Pack_1"}},
	}}
	s := New(cfg, sign.NoopSigner{}, base.accounts, base.store, base.master, nil)
	if len(s.regGifts) != 2 {
		t.Fatalf("resolved gifts = %+v", s.regGifts)
	}
	started := time.Now().Unix()
	xuid := fmt.Sprintf("registration-gifts-%d", time.Now().UnixNano())
	userID, ok := s.resolvePlayer(ctx, xuid)
	if !ok {
		t.Fatal("resolve player failed")
	}
	unrelated := s.regGifts[0].row(started, started+30*86400)
	unrelated["_isReceived"] = true
	if _, err := s.store.ApplyDeltas(ctx, userID, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_server_gift": {unrelated},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	before, err := s.store.GetTables(ctx, userID, []string{"user_item", "user_server_gift"})
	if err != nil {
		t.Fatal(err)
	}
	balance, err := s.gems.Get(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	conf := post(t, s, "/api/user/confirm", xuid, map[string]any{})
	assertRPCSuccess(t, conf)
	if hashes, ok := conf["hashes"].(map[string]any); !ok || hashes["user_server_gift"] == nil {
		t.Fatalf("confirm omitted gift hash: %v", conf)
	}
	pull := post(t, s, "/api/user/pull", xuid, map[string]any{"tables": []string{"user_server_gift"}})
	assertRPCSuccess(t, pull)
	rows := pull["tables"].(map[string]any)["user_server_gift"].([]any)
	if len(rows) != len(before["user_server_gift"])+2 {
		t.Fatalf("gift count = %d", len(rows))
	}
	var ids []int64
	var deletes []deltacomm.Row
	for _, raw := range rows {
		g := raw.(map[string]any)
		id := asInt(g["_giftId"])
		if id == asInt(unrelated["_giftId"]) {
			continue
		}
		registeredAt := asInt(g["_registeredAt"])
		if registeredAt < started || registeredAt > time.Now().Unix() || asInt(g["_startAt"]) != registeredAt || asInt(g["_expiredAt"]) != registeredAt+30*86400 {
			t.Fatalf("gift dates = %v", g)
		}
		if asBool(g["_isReceived"]) || asInt(g["_receivedAt"]) != 0 {
			t.Fatalf("gift receipt state = %v", g)
		}
		ids = append(ids, id)
		deletes = append(deletes, deltacomm.Row{"_giftId": id})
	}
	assertRPCSuccess(t, post(t, s, "/api/gift/receive", xuid, map[string]any{"serverGiftIds": ids}))
	assertRPCSuccess(t, post(t, s, "/api/gift/receive", xuid, map[string]any{"serverGiftIds": ids}))
	after, err := s.store.GetTables(ctx, userID, []string{"user_item", "user_server_gift"})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range after["user_server_gift"] {
		if !asBool(g["_isReceived"]) {
			t.Fatalf("gift was not received: %v", g)
		}
	}
	oldItems := indexByInt(before["user_item"], "_id")
	newItems := indexByInt(after["user_item"], "_id")
	for _, gift := range s.regGifts {
		if gift.category == rewardCategoryItem && asInt(newItems[gift.itemID]["_num"])-asInt(oldItems[gift.itemID]["_num"]) != gift.num {
			t.Fatalf("item %d was not credited exactly once", gift.itemID)
		}
	}
	assertRPCSuccess(t, pushFromCurrentState(t, s, xuid, map[string]any{
		"deltas": map[string]any{"deleteItems": map[string]any{"user_server_gift": deletes}},
	}))
	s = New(cfg, sign.NoopSigner{}, base.accounts, base.store, base.master, nil)
	assertRPCSuccess(t, post(t, s, "/api/user/confirm", xuid, map[string]any{}))
	remaining, err := s.store.GetTables(ctx, userID, []string{"user_server_gift"})
	if err != nil || len(remaining["user_server_gift"]) != len(before["user_server_gift"]) {
		t.Fatalf("cleanup reminted gifts: %v err=%v", remaining, err)
	}
	finalBalance, err := s.gems.Get(ctx, userID)
	if err != nil || finalBalance.Free != balance.Free+3000 || finalBalance.Paid != balance.Paid {
		t.Fatalf("gift balance = %+v, before %+v, err=%v", finalBalance, balance, err)
	}
}

func TestShopPackSKUs(t *testing.T) {
	md := writeMasterDefs(t, map[string][]map[string]any{
		"MasterGamelibProduct": {{"id": 115004001, "type": 1, "name": "Test Pack"}},
	})
	packs, err := shopPackSKUs(md, []config.ShopPack{{ProductID: 115004001, Price: 4800}})
	if err != nil || len(packs) != 1 || packs[0].Consumable != 1 || packs[0].Price != 4800 {
		t.Fatalf("resolved packs = %+v err=%v", packs, err)
	}
	zero := 0
	packs, err = shopPackSKUs(md, []config.ShopPack{{ProductID: 115004001, Price: 2900, Consumable: &zero}})
	if err != nil || len(packs) != 1 || packs[0].Consumable != 0 {
		t.Fatalf("explicit consumable = %+v err=%v", packs, err)
	}
	if _, err := shopPackSKUs(md, []config.ShopPack{{ProductID: 999}}); err == nil {
		t.Fatal("unknown SKU accepted")
	}
	if _, err := shopPackSKUs(nil, []config.ShopPack{{ProductID: 115004001}}); err == nil {
		t.Fatal("SKU without master accepted")
	}
	if packs, err := shopPackSKUs(nil, nil); err != nil || packs != nil {
		t.Fatalf("disabled packs = %+v err=%v", packs, err)
	}
}

func TestConfigRejectsUnusableGiftAndPackEntries(t *testing.T) {
	load := func(t *testing.T, body string) error {
		t.Helper()
		path := t.TempDir() + "/config.yaml"
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := config.Load(path)
		return err
	}
	for _, body := range []string{
		"constants:\n  newPlayerGifts:\n    - num: 0\n",
		"constants:\n  newPlayerGifts:\n    - num: 2\n",
		"constants:\n  newPlayerGiftDays: -1\n",
		"constants:\n  newPlayerGiftDays: 9223372036854775807\n",
		"constants:\n  newPlayerGifts:\n    - category: 12\n      num: 1\n",
		"constants:\n  shopPacks:\n    - price: 100\n",
		"constants:\n  shopPacks:\n    - productId: 115004001\n      price: 0\n",
	} {
		err := load(t, body)
		if err == nil || !strings.Contains(err.Error(), "constants.") {
			t.Fatalf("%q accepted: %v", body, err)
		}
	}
	if err := load(t, "constants:\n  newPlayerGifts:\n    - rewardGroup: Reward.X\n  shopPacks:\n    - productId: 115004001\n      price: 4800\n"); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}
