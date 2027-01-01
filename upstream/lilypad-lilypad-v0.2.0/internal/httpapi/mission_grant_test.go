package httpapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
)

func writeMasterDefs(t *testing.T, defs map[string][]map[string]any) *master.Data {
	t.Helper()
	dir := t.TempDir()
	for name, items := range defs {
		raw, err := json.Marshal(map[string]any{"items": items})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return md
}

// missionMaster covers the reward categories that mint inventory rows: badges
// reached only through the mission link, badges master data cannot name, and a
// mixed group where one member is unresolvable.
func missionMaster(t *testing.T) *master.Data {
	t.Helper()
	return writeMasterDefs(t, map[string][]map[string]any{
		"MasterMission": {
			{"id": 500, "label": "mission.Test.inventory", "masterRewardGroupLabel": "reward"},
			{"id": 501, "label": "mission.Test.byLabel", "masterRewardGroupLabel": "Reward.TitleBadge.Test.100"},
			{"id": 502, "label": "mission.Test.missing", "masterRewardGroupLabel": "Reward.TitleBadge.Test.999"},
			{"id": 503, "label": "mission.Test.byMission", "masterRewardGroupLabel": "Reward.TitleBadge.Test.Renamed"},
		},
		"MasterReward": {
			{"id": 600, "groupLabel": "reward", "category": 1, "masterLabel": "ticket", "num": 2},
			{"id": 601, "groupLabel": "reward", "category": 2, "masterLabel": "acc", "num": 3},
			{"id": 602, "groupLabel": "reward", "category": 12, "masterLabel": "stock", "num": 2},
			{"id": 603, "groupLabel": "Reward.TitleBadge.Test.100", "category": 16, "masterLabel": "Test", "num": 50},
			{"id": 604, "groupLabel": "Reward.TitleBadge.Test.999", "category": 1, "masterLabel": "ticket", "num": 1},
			{"id": 605, "groupLabel": "Reward.TitleBadge.Test.999", "category": 16, "masterLabel": "Test", "num": 50},
			{"id": 606, "groupLabel": "Reward.TitleBadge.Test.Renamed", "category": 16, "masterLabel": "Test", "num": 50},
			{"id": 607, "groupLabel": "bad-acc", "category": 2, "masterLabel": "no-such-acc", "num": 1},
		},
		"MasterItem":          {{"id": 700, "label": "ticket"}},
		"MasterAccessory":     {{"id": 900, "label": "acc"}},
		"MasterTermStockItem": {{"id": 950, "label": "stock", "effectiveDayNum": 7}},
		"MasterCharacter":     {{"id": 777, "label": "Test"}},
		"MasterTitleBadge": {
			{"id": 990, "label": "TitleBadge.Test.100", "missionLabel": "mission.Test.byLabel"},
			{"id": 991, "label": "TitleBadge.Test.Actual", "missionLabel": "mission.Test.byMission"},
		},
	})
}

func accumulate(t *testing.T, md *master.Data, group, missionLabel string, times int64) (*missionInventory, map[int64]int64) {
	t.Helper()
	inv := &missionInventory{}
	items := map[int64]int64{}
	err := accumulateMissionRewards(md, group, missionLabel, times, true, true, inv,
		map[int64]int64{}, items, map[string]int64{}, new(int64))
	if err != nil {
		t.Fatalf("accumulate %s: %v", group, err)
	}
	return inv, items
}

func TestMissionRewardsMintAccessoryAndTermStock(t *testing.T) {
	md := missionMaster(t)
	inv, items := accumulate(t, md, "reward", "mission.Test.inventory", 2)
	if len(inv.Accessories) != 6 || len(inv.TermStock) != 4 {
		t.Fatalf("want 6 accessories and 4 tickets, got %d and %d", len(inv.Accessories), len(inv.TermStock))
	}
	for _, id := range inv.Accessories {
		if id != 900 {
			t.Fatalf("accessory id not resolved from label: %d", id)
		}
	}
	for _, g := range inv.TermStock {
		if g.itemID != 950 || g.days != 7 {
			t.Fatalf("term-stock grant wrong: %+v", g)
		}
	}
	if items[700] != 4 {
		t.Fatalf("item grant wrong: %v", items)
	}
}

func TestMissionAccessoryIDsContinueClientAllocatorAndShapeMatchesSave(t *testing.T) {
	md := missionMaster(t)
	inv, _ := accumulate(t, md, "reward", "mission.Test.inventory", 1)
	owned := []deltacomm.Row{
		{"_id": int64(4), "_masterAccessoryId": int64(901)},
		{"_id": int64(9), "_masterAccessoryId": int64(900)},
	}
	stockSystem := []deltacomm.Row{{"_lastUserAccessoryId": int64(6)}}
	cur := map[string][]deltacomm.Row{
		// The cursor is behind the highest owned id here, so minting must follow
		// the rows and not reuse an id the client already has.
		"user_accessory":    owned,
		"user_stock_system": stockSystem,
	}
	rows, err := mintMissionInventory(cur, inv, 1000)
	if err != nil {
		t.Fatal(err)
	}
	minted := rows["user_accessory"]
	if len(minted) != 3 {
		t.Fatalf("want 3 accessory rows, got %d", len(minted))
	}
	for i, row := range minted {
		if got := asInt(row["_id"]); got != int64(10+i) {
			t.Fatalf("accessory %d id = %d, want %d", i, got, 10+i)
		}
	}
	if got := asInt(rows["user_stock_system"][0]["_lastUserAccessoryId"]); got != 12 {
		t.Fatalf("accessory cursor = %d, want 12", got)
	}
	// Field names must match what the client itself pushes for an accessory.
	first := minted[0]
	for _, field := range []string{"_id", "_masterAccessoryId", "_level", "_exp", "_isLocked",
		"_plusCount", "_isAlreadyPossessed", "_mainAbilityEffectList", "_equipmentConditionTeam",
		"_equipmentConditionElement", "_expansionAbilityEffectList"} {
		if _, ok := first[field]; !ok {
			t.Fatalf("accessory row missing client field %s: %v", field, first)
		}
	}
	stock := rows["user_term_stock_item"]
	if len(stock) != 2 {
		t.Fatalf("want 2 term-stock rows, got %d", len(stock))
	}
	if got := asInt(stock[0]["_validTimestamp"]); got != 1000+7*86400 {
		t.Fatalf("ticket expiry = %d, want %d", got, 1000+7*86400)
	}
	if asInt(stock[0]["_termStockItemId"]) != 950 || asInt(stock[0]["_value"]) != 1 {
		t.Fatalf("ticket row wrong: %v", stock[0])
	}
	if stock[0]["_uid"] == stock[1]["_uid"] {
		t.Fatal("term-stock rows share a uid")
	}
}

func TestMissionBadgeResolvesByMissionLabelWhenGroupDisagrees(t *testing.T) {
	md := missionMaster(t)
	inv, _ := accumulate(t, md, "Reward.TitleBadge.Test.Renamed", "mission.Test.byMission", 1)
	if len(inv.Badges) != 1 || inv.Badges[0] != 991 {
		t.Fatalf("badge not resolved through the mission link: %v", inv.Badges)
	}
	if len(inv.Skipped) != 0 {
		t.Fatalf("unexpected skips: %v", inv.Skipped)
	}
}

func TestMissionBadgeFallsBackToGroupLabel(t *testing.T) {
	md := missionMaster(t)
	inv, _ := accumulate(t, md, "Reward.TitleBadge.Test.100", "", 1)
	if len(inv.Badges) != 1 || inv.Badges[0] != 990 {
		t.Fatalf("badge not resolved from the reward group: %v", inv.Badges)
	}
}

// A badge missing from MasterTitleBadge must not abort the claim: the group's
// other rewards still settle, and the gap is reported for the log.
func TestUnresolvableBadgeSkipsWithoutBlockingTheGroup(t *testing.T) {
	md := missionMaster(t)
	inv, items := accumulate(t, md, "Reward.TitleBadge.Test.999", "mission.Test.missing", 1)
	if items[700] != 1 {
		t.Fatalf("item reward dropped with the badge: %v", items)
	}
	if len(inv.Badges) != 0 {
		t.Fatalf("phantom badge minted: %v", inv.Badges)
	}
	if len(inv.Skipped) != 1 || !strings.Contains(inv.Skipped[0], "Reward.TitleBadge.Test.999") {
		t.Fatalf("skip not reported: %v", inv.Skipped)
	}
}

// The category-16 row doubles as the badge-exp grant: num credits to the
// character named by masterLabel (the official client's
// DomainRewardImplTitleBadgeExp), multiplied by the claim count.
func TestMissionBadgeExpAccumulatesPerClaim(t *testing.T) {
	md := missionMaster(t)
	inv, _ := accumulate(t, md, "Reward.TitleBadge.Test.100", "mission.Test.byLabel", 3)
	if got := inv.BadgeExp[777]; got != 150 {
		t.Fatalf("badge exp = %d, want 150 (50 x 3): %v", got, inv.BadgeExp)
	}
}

// An exp reward naming a character master does not know skips the credit the
// same way an unresolvable badge does: reported, but the claim still settles.
func TestBadgeExpUnknownCharacterSkipsWithoutBlockingClaim(t *testing.T) {
	md := writeMasterDefs(t, map[string][]map[string]any{
		"MasterMission": {{"id": 504, "label": "mission.Test.ghost", "masterRewardGroupLabel": "ghost"}},
		"MasterReward":  {{"id": 610, "groupLabel": "ghost", "category": 16, "masterLabel": "Ghost", "num": 50}},
	})
	inv, _ := accumulate(t, md, "ghost", "mission.Test.ghost", 1)
	if len(inv.BadgeExp) != 0 {
		t.Fatalf("exp credited for an unknown character: %v", inv.BadgeExp)
	}
	if len(inv.Skipped) != 2 || !strings.Contains(inv.Skipped[1], "Ghost") {
		t.Fatalf("want badge and exp skip reports: %v", inv.Skipped)
	}
}

func TestApplyBadgeExpCreditsHeldCharacters(t *testing.T) {
	cur := []deltacomm.Row{
		{"_masterCharacterId": int64(777), "_titleBadgeExp": int64(400)},
		{"_masterCharacterId": int64(778), "_titleBadgeExp": int64(10)},
	}
	rows, err := applyBadgeExp(cur, map[int64]int64{777: 100, 779: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || asInt(rows[0]["_titleBadgeExp"]) != 500 {
		t.Fatalf("exp credit wrong: %v", rows)
	}
	if asInt(cur[1]["_titleBadgeExp"]) != 10 {
		t.Fatalf("character outside the grant was touched: %v", cur[1])
	}
}

// A save without the character row has nothing to credit; the mint must not
// invent rows the player does not own.
func TestApplyBadgeExpWithoutRowsIsNoop(t *testing.T) {
	rows, err := applyBadgeExp(nil, map[int64]int64{777: 50})
	if err != nil || len(rows) != 0 {
		t.Fatalf("missing character rows must be ignored: %v, %v", rows, err)
	}
}

func TestMissionRewardRejectsUnknownAccessoryAndKeepsCategoryUnsupported(t *testing.T) {
	md := missionMaster(t)
	err := validateMissionRewards(md, "bad-acc", "mission.Test.inventory", 1, true, true)
	if err == nil || !strings.Contains(err.Error(), "missing mission accessory") {
		t.Fatalf("unresolvable accessory accepted: %v", err)
	}
	other := writeMasterDefs(t, map[string][]map[string]any{
		"MasterReward": {{"id": 1, "groupLabel": "g", "category": 18, "num": 1}},
	})
	if err := validateMissionRewards(other, "g", "", 1, true, true); err == nil ||
		!strings.Contains(err.Error(), "missing mission arcade arts") {
		t.Fatalf("category 18 with unresolvable arts label must fail validation: %v", err)
	}
	supported := writeMasterDefs(t, map[string][]map[string]any{
		"MasterReward":     {{"id": 1, "groupLabel": "g", "category": 18, "num": 1, "masterLabel": "arcade_arts.X"}},
		"MasterArcadeArts": {{"id": 2100000001, "label": "arcade_arts.X"}},
	})
	if err := validateMissionRewards(supported, "g", "", 1, true, true); err != nil {
		t.Fatalf("category 18 with a resolvable arts row must settle: %v", err)
	}
}

func TestMissionInventoryMintIsCapped(t *testing.T) {
	md := writeMasterDefs(t, map[string][]map[string]any{
		"MasterReward":    {{"id": 1, "groupLabel": "g", "category": 2, "masterLabel": "acc", "num": 6000}},
		"MasterAccessory": {{"id": 900, "label": "acc"}},
	})
	inv := &missionInventory{}
	err := accumulateMissionRewards(md, "g", "", 2, true, true, inv,
		map[int64]int64{}, map[int64]int64{}, map[string]int64{}, new(int64))
	if err == nil || !strings.Contains(err.Error(), "mint limit") {
		t.Fatalf("oversized accessory mint accepted: %v", err)
	}
}

func TestMintBadgesSkipsAlreadyOwned(t *testing.T) {
	cur := []deltacomm.Row{{"_masterTitleBadgeId": int64(990)}}
	rows := mintBadges(cur, []int64{990, 991, 991})
	if len(rows) != 1 || asInt(rows[0]["_masterTitleBadgeId"]) != 991 {
		t.Fatalf("owned or duplicate badges re-minted: %v", rows)
	}
}

// inventoryMasterDefs adds the reward group the end-to-end claims settle.
func inventoryMasterDefs(defs map[string][]map[string]any) {
	defs["MasterMission"] = append(defs["MasterMission"],
		map[string]any{"id": 510, "label": "mission.Inventory", "masterRewardGroupLabel": "inventory"},
		map[string]any{"id": 511, "label": "mission.Badge", "masterRewardGroupLabel": "Reward.TitleBadge.X.100"},
		map[string]any{"id": 512, "label": "mission.MonthlyLite", "masterRewardGroupLabel": "monthly"},
		map[string]any{"id": 513, "label": "mission.MonthlyPremium", "masterRewardGroupLabel": "monthly"})
	defs["MasterMonthlyMission"] = []map[string]any{
		{"id": 1, "missionLabel": "mission.MonthlyLite", "subscriptionType": 1},
		{"id": 2, "missionLabel": "mission.MonthlyPremium", "subscriptionType": 2},
	}
	defs["MasterReward"] = append(defs["MasterReward"],
		map[string]any{"id": 620, "groupLabel": "inventory", "category": 2, "masterLabel": "acc", "num": 2},
		map[string]any{"id": 621, "groupLabel": "inventory", "category": 12, "masterLabel": "stock", "num": 1},
		map[string]any{"id": 622, "groupLabel": "Reward.TitleBadge.X.100", "category": 16, "masterLabel": "X", "num": 50},
		map[string]any{"id": 623, "groupLabel": "monthly", "category": 1, "masterLabel": "ticket", "num": 3})
	defs["MasterItem"] = []map[string]any{{"id": 700, "label": "ticket"}}
	defs["MasterAccessory"] = []map[string]any{{"id": 900, "label": "acc"}}
	defs["MasterTermStockItem"] = []map[string]any{{"id": 950, "label": "stock", "effectiveDayNum": 7}}
	defs["MasterCharacter"] = []map[string]any{{"id": 880, "label": "X"}}
	defs["MasterTitleBadge"] = []map[string]any{{"id": 990, "label": "TitleBadge.X.100", "missionLabel": "mission.Badge"}}
}

func putItems(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	tables, ok := out["tables"].(map[string]any)
	if !ok {
		t.Fatalf("response has no tables: %v", out)
	}
	put, _ := tables["putItems"].(map[string]any)
	if put == nil {
		put = map[string]any{}
	}
	return put
}

func rowsOf(t *testing.T, pull map[string]any, table string) []map[string]any {
	t.Helper()
	raw, _ := pull["tables"].(map[string]any)[table].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}

func TestMonthlyMissionBonusUsesStoredSubscriptionWindow(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, inventoryMasterDefs)
	now := time.Now()
	start := now.Add(-time.Hour).Unix()
	end := now.Add(time.Hour).Unix()
	if _, err := pg.ApplyDeltas(context.Background(), uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_subscription_second": {{
			"_subscriptionLabel": "115094001", "_isEnabled": true,
			"_endTimestamp":               now.Add(24 * time.Hour).Unix(),
			"_missionBonusStartTimestamp": start, "_missionBonusEndTimestamp": end,
		}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	out := post(t, s, "/api/mission/receive", xuid, map[string]any{"hdr": "", "masterMissionIds": []any{512, 513}, "enableSubscriptionBonus": false})
	assertRPCSuccess(t, out)
	put := putItems(t, out)
	lite := put["user_item"].([]any)
	// Lite grants 6; the unsubscribed Premium mission still grants its base 3.
	if len(lite) != 1 || asInt(lite[0].(map[string]any)["_num"]) != 9 {
		t.Fatalf("active lite subscription should double its monthly reward only: %v", put)
	}
	if _, err := pg.ApplyDeltas(context.Background(), uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_mission": {{"_masterMissionId": int64(512), "_state": int64(3)}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	repeat := post(t, s, "/api/mission/receive", xuid, map[string]any{"hdr": "", "masterMissionIds": []any{512}})
	assertRPCSuccess(t, repeat)
	if _, ok := putItems(t, repeat)["user_item"]; ok {
		t.Fatal("repeated claim minted monthly reward again")
	}
}

// A mixed claim that used to abort with "unsupported mission reward category"
// must now settle every member and survive a save round trip.
func TestMissionReceiveMintsAccessoryTicketAndBadge(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, inventoryMasterDefs)
	if _, err := pg.ApplyDeltas(context.Background(), uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_stock_system": {{"_lastUserAccessoryId": int64(5)}},
		"user_character":    {{"_masterCharacterId": int64(880), "_level": int64(1), "_titleBadgeExp": int64(0)}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	out := post(t, s, "/api/mission/receive", xuid, map[string]any{
		"hdr": "", "masterMissionIds": []any{510, 511},
	})
	assertRPCSuccess(t, out)
	put := putItems(t, out)
	if acc := put["user_accessory"].([]any); len(acc) != 2 {
		t.Fatalf("want 2 accessory rows, got %v", put["user_accessory"])
	} else {
		for i, raw := range acc {
			row := raw.(map[string]any)
			if got := asInt(row["_id"]); got != int64(6+i) {
				t.Fatalf("accessory id %d continues the client cursor, got %d", i, got)
			}
			if asInt(row["_masterAccessoryId"]) != 900 {
				t.Fatalf("accessory not resolved: %v", row)
			}
		}
	}
	if stock := put["user_term_stock_item"].([]any); len(stock) != 1 {
		t.Fatalf("want 1 ticket row, got %v", put["user_term_stock_item"])
	} else if asInt(stock[0].(map[string]any)["_termStockItemId"]) != 950 {
		t.Fatalf("ticket not resolved: %v", stock[0])
	}
	badges := put["user_title_badge"].([]any)
	if len(badges) != 1 || asInt(badges[0].(map[string]any)["_masterTitleBadgeId"]) != 990 {
		t.Fatalf("badge not minted: %v", put["user_title_badge"])
	}
	sys := put["user_stock_system"].([]any)
	if len(sys) != 1 || asInt(sys[0].(map[string]any)["_lastUserAccessoryId"]) != 7 {
		t.Fatalf("accessory cursor not advanced: %v", put["user_stock_system"])
	}
	// The badge mission also credits its num as title badge exp on the owned
	// character (MasterReward category 16, masterLabel "X" -> id 880).
	if chars := put["user_character"].([]any); len(chars) != 1 ||
		asInt(chars[0].(map[string]any)["_titleBadgeExp"]) != 50 {
		t.Fatalf("badge exp not credited: %v", put["user_character"])
	}

	pull := post(t, s, "/api/user/pull", xuid, map[string]any{
		"hdr": "", "tables": []any{"user_accessory", "user_term_stock_item", "user_title_badge", "user_stock_system", "user_character"},
	})
	if len(rowsOf(t, pull, "user_accessory")) != 2 || len(rowsOf(t, pull, "user_title_badge")) != 1 {
		t.Fatal("minted rows did not persist")
	}
	if len(rowsOf(t, pull, "user_term_stock_item")) != 1 {
		t.Fatal("ticket did not persist")
	}
	if got := asInt(rowsOf(t, pull, "user_stock_system")[0]["_lastUserAccessoryId"]); got != 7 {
		t.Fatalf("persisted cursor = %d, want 7", got)
	}
	if got := asInt(rowsOf(t, pull, "user_character")[0]["_titleBadgeExp"]); got != 50 {
		t.Fatalf("persisted badge exp = %d, want 50", got)
	}

	// Re-claiming the same missions must not mint a second copy.
	again := post(t, s, "/api/mission/receive", xuid, map[string]any{"hdr": "", "masterMissionIds": []any{510, 511}})
	assertRPCSuccess(t, again)
	if _, ok := putItems(t, again)["user_accessory"]; ok {
		t.Fatal("accessories re-minted on a repeat claim")
	}
	if _, ok := putItems(t, again)["user_character"]; ok {
		t.Fatal("badge exp re-credited on a repeat claim")
	}
	if got := asInt(rowsOf(t, post(t, s, "/api/user/pull", xuid,
		map[string]any{"hdr": "", "tables": []any{"user_character"}}), "user_character")[0]["_titleBadgeExp"]); got != 50 {
		t.Fatalf("repeat claim changed badge exp to %d, want 50", got)
	}
	if len(rowsOf(t, post(t, s, "/api/user/pull", xuid,
		map[string]any{"hdr": "", "tables": []any{"user_accessory"}}), "user_accessory")) != 2 {
		t.Fatal("repeat claim duplicated accessories")
	}
}

func TestLoopMissionReceiveMintsPerGrantCount(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, inventoryMasterDefs)
	if _, err := pg.ApplyDeltas(context.Background(), uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_stock_system": {{"_lastUserAccessoryId": int64(1)}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	out := post(t, s, "/api/mission/loop/receive", xuid, map[string]any{
		"hdr": "", "receiveMissions": []any{map[string]any{
			"masterMissionId": 510, "amount": 3, "receivedCount": 3, "clearCount": 3,
		}},
	})
	assertRPCSuccess(t, out)
	// Three grants of two accessories and one ticket each.
	if acc := putItems(t, out)["user_accessory"].([]any); len(acc) != 6 {
		t.Fatalf("want 6 accessory rows for 3 grants, got %d", len(acc))
	}
	if stock := putItems(t, out)["user_term_stock_item"].([]any); len(stock) != 3 {
		t.Fatalf("want 3 tickets for 3 grants, got %d", len(stock))
	}
	ids := map[int64]bool{}
	for _, raw := range putItems(t, out)["user_accessory"].([]any) {
		id := asInt(raw.(map[string]any)["_id"])
		if ids[id] {
			t.Fatalf("duplicate accessory id %d", id)
		}
		ids[id] = true
	}
}

// The loop route shares the grant logic, so a batch claim multiplies the badge
// exp by the grant count on top of what the save already holds.
func TestLoopMissionBadgeExpMultipliesByGrants(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, inventoryMasterDefs)
	if _, err := pg.ApplyDeltas(context.Background(), uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_character": {{"_masterCharacterId": int64(880), "_level": int64(1), "_titleBadgeExp": int64(20)}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	out := post(t, s, "/api/mission/loop/receive", xuid, map[string]any{
		"hdr": "", "receiveMissions": []any{map[string]any{
			"masterMissionId": 511, "amount": 2, "receivedCount": 0, "clearCount": 2,
		}},
	})
	assertRPCSuccess(t, out)
	put := putItems(t, out)
	if rows := put["user_character"].([]any); len(rows) != 1 ||
		asInt(rows[0].(map[string]any)["_titleBadgeExp"]) != 120 {
		t.Fatalf("loop badge exp wrong, want 20+2x50=120: %v", put["user_character"])
	}
	if badges := put["user_title_badge"].([]any); len(badges) != 1 ||
		asInt(badges[0].(map[string]any)["_masterTitleBadgeId"]) != 990 {
		t.Fatalf("loop badge not minted: %v", put["user_title_badge"])
	}
	// The minted badge and the credited exp must survive the save round trip.
	pull := post(t, s, "/api/user/pull", xuid, map[string]any{
		"hdr": "", "tables": []any{"user_character", "user_title_badge"},
	})
	if got := asInt(rowsOf(t, pull, "user_character")[0]["_titleBadgeExp"]); got != 120 {
		t.Fatalf("persisted loop badge exp = %d, want 120", got)
	}
	if len(rowsOf(t, pull, "user_title_badge")) != 1 {
		t.Fatalf("loop badge did not persist: %v", rowsOf(t, pull, "user_title_badge"))
	}
}

// The client reports the claims it wants in amount and echoes the counter it
// held before the claim, so a zero receivedCount must still settle the batch.
func TestLoopMissionReceiveGrantsFromAmount(t *testing.T) {
	s, _, xuid, _ := newIntegrityServerWithMaster(t, inventoryMasterDefs)
	out := post(t, s, "/api/mission/loop/receive", xuid, map[string]any{
		"hdr": "", "receiveMissions": []any{map[string]any{
			"masterMissionId": 510, "amount": 2, "receivedCount": 0, "clearCount": 5,
		}},
	})
	assertRPCSuccess(t, out)
	if acc := putItems(t, out)["user_accessory"].([]any); len(acc) != 4 {
		t.Fatalf("want 4 accessory rows for a 2-claim batch, got %d", len(acc))
	}
	if stock := putItems(t, out)["user_term_stock_item"].([]any); len(stock) != 2 {
		t.Fatalf("want 2 tickets for a 2-claim batch, got %d", len(stock))
	}
	rows := rowsOf(t, post(t, s, "/api/user/pull", xuid,
		map[string]any{"hdr": "", "tables": []any{"user_loop_mission"}}), "user_loop_mission")
	if len(rows) != 1 || asInt(rows[0]["_receivedCount"]) != 2 || asInt(rows[0]["_clearCount"]) != 5 {
		t.Fatalf("loop counter not advanced: %v", rows)
	}
}

// Clears bound what a mission can ever pay out, so a resent batch with a rewound
// counter cannot mint a second copy of a fully claimed reward.
func TestLoopMissionReceiveCumulativeGrantCappedByClears(t *testing.T) {
	s, _, xuid, _ := newIntegrityServerWithMaster(t, inventoryMasterDefs)
	claim := map[string]any{
		"hdr": "", "receiveMissions": []any{map[string]any{
			"masterMissionId": 510, "amount": 3, "receivedCount": 0, "clearCount": 3,
		}},
	}
	first := post(t, s, "/api/mission/loop/receive", xuid, claim)
	assertRPCSuccess(t, first)
	if acc := putItems(t, first)["user_accessory"].([]any); len(acc) != 6 {
		t.Fatalf("want 6 accessory rows, got %d", len(acc))
	}
	again := post(t, s, "/api/mission/loop/receive", xuid, claim)
	assertRPCSuccess(t, again)
	if _, ok := putItems(t, again)["user_accessory"]; ok {
		t.Fatal("a rewound counter re-minted a fully claimed batch")
	}
	if acc := rowsOf(t, post(t, s, "/api/user/pull", xuid,
		map[string]any{"hdr": "", "tables": []any{"user_accessory"}}), "user_accessory"); len(acc) != 6 {
		t.Fatalf("want 6 accessories after the repeat, got %d", len(acc))
	}
}

func TestLoopMissionReceiveStillRejectsUnsupportedCategory(t *testing.T) {
	s, _, xuid, _ := newIntegrityServerWithMaster(t, func(defs map[string][]map[string]any) {
		defs["MasterMission"] = append(defs["MasterMission"],
			map[string]any{"id": 512, "label": "mission.Unknown", "masterRewardGroupLabel": "unknown-cat"})
		defs["MasterReward"] = append(defs["MasterReward"],
			map[string]any{"id": 630, "groupLabel": "unknown-cat", "category": 18, "num": 1})
	})
	out := post(t, s, "/api/mission/loop/receive", xuid, map[string]any{
		"hdr": "", "receiveMissions": []any{map[string]any{
			"masterMissionId": 512, "amount": 1, "receivedCount": 1, "clearCount": 1,
		}},
	})
	if asInt(out["code"]) == 0 {
		t.Fatal("category 18 must still keep the claim pending")
	}
}

// A follow-up claim echoes the counter already received and carries the pending
// batch in amount (6.12.0 client traffic: receivedCount=7, amount=5,
// clearCount=12 after seven prior claims). The pending claims must settle even
// though the echoed counter equals what the save already holds.
func TestLoopMissionFollowUpClaimGrantsPending(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, inventoryMasterDefs)
	if _, err := pg.ApplyDeltas(context.Background(), uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_loop_mission": {{"_masterMissionId": int64(510), "_clearCount": int64(7), "_receivedCount": int64(7), "_isDisplayed": true}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	out := post(t, s, "/api/mission/loop/receive", xuid, map[string]any{
		"hdr": "", "receiveMissions": []any{map[string]any{
			"masterMissionId": 510, "amount": 5, "receivedCount": 7, "clearCount": 12,
		}},
	})
	assertRPCSuccess(t, out)
	if acc := putItems(t, out)["user_accessory"].([]any); len(acc) != 10 {
		t.Fatalf("want 10 accessory rows for the 5 pending claims, got %d", len(acc))
	}
	if stock := putItems(t, out)["user_term_stock_item"].([]any); len(stock) != 5 {
		t.Fatalf("want 5 tickets for the 5 pending claims, got %d", len(stock))
	}
}
