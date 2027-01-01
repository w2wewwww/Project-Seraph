package httpapi

import (
	"math"
	"reflect"
	"testing"

	"lilypad/internal/deltacomm"
)

func TestGiftRankExperienceUsesNextRankAndRetainsOverage(t *testing.T) {
	defs := storyRewardDefs()
	defs["MasterPlayerRank"] = []map[string]any{{"rank": 1, "exp": 0}, {"rank": 2, "exp": 50}, {"rank": 3, "exp": 70}}
	md := writeMasterDefs(t, defs)
	before := []deltacomm.Row{{"_rank": 1, "_playerRankExp": 40, "_overagePlayerRankExp": 5, "future": "kept"}}
	wantBefore := deltacomm.CloneRows(before)
	rows, err := applyGiftRankExp(md, before, 100)
	if err != nil {
		t.Fatal(err)
	}
	if asInt(rows[0]["_rank"]) != 3 || asInt(rows[0]["_playerRankExp"]) != 0 || asInt(rows[0]["_overagePlayerRankExp"]) != 25 || rows[0]["future"] != "kept" || !reflect.DeepEqual(before, wantBefore) {
		t.Fatal("incorrect rank thresholds or changed source", rows, before)
	}
	rows, err = applyGiftRankExp(md, rows, 100)
	if err != nil || asInt(rows[0]["_overagePlayerRankExp"]) != 125 {
		t.Fatal("maximum rank discarded experience", rows, err)
	}
	if _, err := applyGiftRankExp(md, rows, math.MaxInt32); err == nil {
		t.Fatal("overflowing overage accepted")
	}
}

func TestGiftBondUsesCharacterQuestCap(t *testing.T) {
	md := writeMasterDefs(t, storyRewardDefs())
	before := []deltacomm.Row{{"_masterCharacterId": 601, "_tieLevel": 3, "future": "kept"}}
	rows, err := applyGiftTies(md, before, map[int64]int64{601: 10})
	if err != nil || len(rows) != 1 || asInt(rows[0]["_tieLevel"]) != 4 || rows[0]["future"] != "kept" || asInt(before[0]["_tieLevel"]) != 3 {
		t.Fatal("bond cap differs from quest count plus one", rows, err)
	}
	rows, err = applyGiftTies(md, rows, map[int64]int64{601: 1})
	if err != nil || len(rows) != 0 {
		t.Fatal("bond increased past cap", rows, err)
	}
	if _, err := applyGiftTies(md, before, map[int64]int64{999: 1}); err == nil {
		t.Fatal("missing character accepted")
	}
}

func TestGiftSoulGenerationRejectsUnsupportedLotteryAndAllocatorOverflow(t *testing.T) {
	defs := storyRewardDefs()
	defs["MasterReward"][4]["valueList"] = []any{0, 100, 0, 0}
	md := writeMasterDefs(t, defs)
	if _, err := giftSoulAccessory(md, 305, "soul"); err == nil {
		t.Fatal("unimplemented random accessory generation accepted")
	}
	md = writeMasterDefs(t, storyRewardDefs())
	g := newGiftGrants()
	if err := g.collectClient(md, deltacomm.Row{"_masterRewardId": 305}, 1); err != nil {
		t.Fatal(err)
	}
	cur := map[string][]deltacomm.Row{"user_stock_system": {{"_lastUserAccessoryId": math.MaxInt32}}}
	if _, err := g.tables(md, cur); err == nil {
		t.Fatal("overflowing client accessory identity accepted")
	}
}

func TestGiftClientItemsAndCurrencyUseCampaignRate(t *testing.T) {
	defs := storyRewardDefs()
	defs["MasterCurrency"] = []map[string]any{{"id": 901, "label": "currency"}}
	defs["MasterReward"] = append(defs["MasterReward"], map[string]any{"id": 307, "category": 10, "masterLabel": "currency", "num": 10})
	md := writeMasterDefs(t, defs)
	g := newGiftGrants()
	for _, id := range []int{302, 307} {
		if err := g.collectClient(md, deltacomm.Row{"_masterRewardId": id, "_campaignRate": 15000}, 1); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := g.tables(md, map[string][]deltacomm.Row{"user_item": {{"_id": 401, "_num": 2, "_totalNum": 3}}})
	if err != nil || asInt(rows["user_item"][0]["_num"]) != 17 || asInt(rows["user_item"][0]["_totalNum"]) != 18 || asInt(rows["user_currency"][0]["_num"]) != 15 {
		t.Fatal("item or currency gifts missing", rows, err)
	}
}
