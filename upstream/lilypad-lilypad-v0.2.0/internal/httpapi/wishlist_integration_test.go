package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"lilypad/internal/deltacomm"
)

// wishSetup registers a real wishlist pool (regular 4-slot banner 62004091 /
// shop 65001005) and seeds user_lottery_reward_select exactly the way the
// official client's wish-list registration does. Returns the shop id, the
// registered client-reward ids per slot index, and the resolved card ids.
func wishSetup(t *testing.T, s *Server, xuid string) (shopID int64, clientIDs []int64, cardIDs []int64) {
	t.Helper()
	const lotteryID = 62004091 // レギュラーガチャ 1回 (4-slot wish pool)
	if _, ok := s.master.Lottery(lotteryID); !ok {
		t.Skip("lottery 62004091 not in master data")
	}
	if !s.master.IsWishListLottery(lotteryID) {
		t.Skip("62004091 is not a pure wishlist pool in this master data")
	}
	var ok bool
	shopID, ok = s.master.LotteryShopID(lotteryID)
	if !ok {
		t.Fatal("lottery has no shop")
	}
	// Resolve the 4 registration ids from the shop's select list reward group;
	// fall back to the known regular-pool id block.
	wantGroup := int64(0)
	if shopFile, ok := s.master.File("MasterLotteryShop"); ok {
		if row, ok := shopFile.ByID[shopID]; ok {
			wantGroup = asInt(row["selectListLotteryRewardGroupId"])
		}
	}
	var candidates []int64
	if clr, ok := s.master.File("MasterClientLotteryReward"); ok {
		for _, r := range clr.Items {
			if wantGroup > 0 && asInt(r["groupId"]) != wantGroup {
				continue
			}
			id := asInt(r["id"])
			if _, _, ok := s.master.ClientLotteryReward(id); !ok {
				continue
			}
			candidates = append(candidates, id)
			if len(candidates) == 4 {
				break
			}
		}
	}
	if len(candidates) < 4 {
		for id := int64(64817001); id <= 64817048 && len(candidates) < 4; id++ {
			if _, _, ok := s.master.ClientLotteryReward(id); ok {
				candidates = append(candidates, id)
			}
		}
	}
	if len(candidates) < 4 {
		t.Skip("cannot resolve 4 registrable client rewards for the wish pool")
	}
	userID, ok := s.resolvePlayer(context.Background(), xuid)
	if !ok {
		t.Fatal("resolve player failed")
	}
	var rows []deltacomm.Row
	for i, id := range candidates {
		rows = append(rows, deltacomm.Row{
			"_id":                    int64(i + 1),
			"_index":                 int64(i),
			"_masterLotteryShopId":   shopID,
			"_masterLotteryRewardId": id,
		})
		clientIDs = append(clientIDs, id)
		_, rid, _ := s.master.ClientLotteryReward(id)
		cardIDs = append(cardIDs, rid)
	}
	if _, err := s.store.MutateUnderLock(context.Background(), userID,
		[]string{"user_lottery_reward_select"},
		func(map[string][]deltacomm.Row) (deltacomm.Deltas, error) {
			return deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{"user_lottery_reward_select": rows}}, nil
		}); err != nil {
		t.Fatalf("seed registrations: %v", err)
	}
	return shopID, clientIDs, cardIDs
}

// Wishlist pools ship the player's registered wish list in selectCardIds on
// every draw request. The old code injected them as guaranteed picks, so a
// single pull always produced an SS wish card. The official contract is the
// opposite: selectCardIds is only the registration, the SS tier rolls a
// hidden slot item (rate = SS tier rate / slots) and the server converts the
// slot hit into the card registered at that slot index.
func TestWishlistSinglePullIsNotGuaranteedSS(t *testing.T) {
	s := newEconomyServer(t)
	xuid := fmt.Sprintf("wish-single-%d", time.Now().UnixNano())
	_, _, cardIDs := wishSetup(t, s, xuid)
	wish := map[int64]bool{}
	for _, c := range cardIDs {
		wish[c] = true
	}

	const draws = 200
	var wishHits, rawSlots, lowRarity int
	for i := 0; i < draws; i++ {
		out := post(t, s, "/api/lottery/draw", xuid, map[string]any{
			"hdr": "", "masterLotteryId": 62004091, "rewardCount": 1,
			"consumeType": 0, "gemCost": 0, "selectCardIds": cardIDs,
		})
		if out["code"].(json.Number).String() != "0" {
			t.Fatalf("draw %d failed: %v", i, out)
		}
		for _, r := range resultRows(t, out) {
			cat := asInt(r["_masterLotteryRewardCategory"])
			rid := asInt(r["_masterLotteryRewardId"])
			if isSlotCatItem(cat, rid, s) {
				rawSlots++
				continue
			}
			if cat == 9 && wish[rid] {
				wishHits++
				continue
			}
			if cat == 9 {
				if f, ok := s.master.File("MasterCard"); ok {
					if row, ok := f.ByID[rid]; ok && asInt(row["rarity"]) <= 2 {
						lowRarity++
					}
				}
			}
		}
	}
	if rawSlots > 0 {
		t.Fatalf("%d raw wishlist slot items leaked into results (conversion not applied)", rawSlots)
	}
	if wishHits == 0 {
		t.Fatalf("no wish card in %d single pulls (SS tier ~3%%, expected ~%d)", draws, draws*3/100)
	}
	// The bug produced wishHits == draws. The fix must bring it to the master
	// rate (~3%); allow a wide statistical margin but stay far from 100%.
	if wishHits*3 > draws {
		t.Fatalf("wish SS in %d/%d single pulls — still overproducing (want ~3%%)", wishHits, draws)
	}
	if lowRarity*5 < draws {
		t.Fatalf("only %d/%d singles were A/S-tier cards — singles must be mostly non-SS", lowRarity, draws)
	}
}

// The ten-pull used to carry the whole registered wish list injected into the
// trailing slots (up to 4 wish SS per batch). After the fix each position
// rolls independently at the SS tier rate.
func TestWishlistTenPullInjectsNoWishBatch(t *testing.T) {
	s := newEconomyServer(t)
	xuid := fmt.Sprintf("wish-ten-%d", time.Now().UnixNano())
	_, _, cardIDs := wishSetup(t, s, xuid)
	wish := map[int64]bool{}
	for _, c := range cardIDs {
		wish[c] = true
	}

	const batches = 20
	total := 0
	totalWish := 0
	for i := 0; i < batches; i++ {
		out := post(t, s, "/api/lottery/draw", xuid, map[string]any{
			"hdr": "", "masterLotteryId": 62004092, "rewardCount": 10,
			"consumeType": 0, "gemCost": 0, "selectCardIds": cardIDs,
		})
		if out["code"].(json.Number).String() != "0" {
			t.Fatalf("10-pull %d failed: %v", i, out)
		}
		hits := 0
		rows := resultRows(t, out)
		if len(rows) != 10 {
			t.Fatalf("batch %d returned %d results, want 10", i, len(rows))
		}
		for _, r := range rows {
			cat := asInt(r["_masterLotteryRewardCategory"])
			rid := asInt(r["_masterLotteryRewardId"])
			if cat == rewardCategoryItem {
				if _, ok := s.master.WishSlotIndex(rid); ok {
					t.Fatalf("raw wishlist slot item leaked into 10-pull result: %+v", r)
				}
			}
			if cat == 9 && wish[rid] {
				hits++
			}
		}
		// The old bug injected min(4, len(registered)) wish cards per batch.
		// Per-draw SS is ~3% per slot hit... 4 slots → any batch with >=5 wish
		// cards is statistically impossible (~1e-7) and indicates injection.
		if hits >= 5 {
			t.Fatalf("batch %d has %d wish cards — injection regression", i, hits)
		}
		total += 10
		totalWish += hits
	}
	if totalWish == 0 {
		t.Fatalf("no wish card in %d 10-pull draws (~3%% SS expected)", total)
	}
}

func resultRows(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	tables := out["tables"].(map[string]any)
	replace, _ := tables["replaceItems"].(map[string]any)
	raw, _ := replace["user_lottery_result"].([]any)
	var rows []map[string]any
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			rows = append(rows, m)
		}
	}
	return rows
}

func isSlotCatItem(cat, rid int64, s *Server) bool {
	if cat != rewardCategoryItem {
		return false
	}
	_, ok := s.master.WishSlotIndex(rid)
	return ok
}
