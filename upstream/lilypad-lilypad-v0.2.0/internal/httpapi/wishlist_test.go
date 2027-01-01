package httpapi

import (
	"testing"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
)

// fakeWish is a stand-in for *master.Data: slot items 7042000/7042001 map to
// wish-list indices 0/1, and client reward ids resolve to fixed payloads.
type fakeWish struct {
	slots map[int64]int64
	cards map[int64]master.Reward
}

func (f fakeWish) WishSlotIndex(itemID int64) (int64, bool) {
	idx, ok := f.slots[itemID]
	return idx, ok
}

func (f fakeWish) ClientLotteryReward(id int64) (int64, int64, bool) {
	rw, ok := f.cards[id]
	if !ok {
		return 0, 0, false
	}
	return rw.Category, rw.RewardID, true
}

func wishFake() fakeWish {
	return fakeWish{
		slots: map[int64]int64{7042000: 0, 7042001: 1},
		cards: map[int64]master.Reward{
			8001: {Category: 9, RewardID: 1001104},
			8002: {Category: 9, RewardID: 1003103},
		},
	}
}

func reg(shop, idx, clientReward int64) deltacomm.Row {
	return deltacomm.Row{
		"_index":                 idx,
		"_masterLotteryShopId":   shop,
		"_masterLotteryRewardId": clientReward,
	}
}

func TestConvertWishSlotsResolvesRegisteredCards(t *testing.T) {
	rewards := []master.Reward{
		{Category: 9, RewardID: 555},
		{Category: rewardCategoryItem, RewardID: 7042000},
		{Category: rewardCategoryItem, RewardID: 7042001},
		{Category: rewardCategoryItem, RewardID: 500001},
	}
	out := convertWishSlots(wishFake(), 65001005, rewards, []deltacomm.Row{
		reg(65001005, 0, 8001),
		reg(65001005, 1, 8002),
	})
	if out[0].RewardID != 555 {
		t.Fatalf("non-slot reward changed: %+v", out[0])
	}
	if out[1] != (master.Reward{Category: 9, RewardID: 1001104}) {
		t.Fatalf("slot0 hit = %+v, want registered card 1001104", out[1])
	}
	if out[2] != (master.Reward{Category: 9, RewardID: 1003103}) {
		t.Fatalf("slot1 hit = %+v, want registered card 1003103", out[2])
	}
	if out[3] != (master.Reward{Category: rewardCategoryItem, RewardID: 500001}) {
		t.Fatalf("ordinary item must stay an item: %+v", out[3])
	}
}

func TestConvertWishSlotsFallsBackToRawItem(t *testing.T) {
	// Slot index 1 has no registration for this shop; client id 9999 is
	// unknown. Both hits must keep the raw slot item rather than being
	// dropped or guessed.
	out := convertWishSlots(wishFake(), 65001005, []master.Reward{
		{Category: rewardCategoryItem, RewardID: 7042001},
		{Category: rewardCategoryItem, RewardID: 7042000},
	}, []deltacomm.Row{
		reg(65001005, 0, 9999),
		reg(99999999, 1, 8002), // wrong shop
	})
	if out[0] != (master.Reward{Category: rewardCategoryItem, RewardID: 7042001}) {
		t.Fatalf("unregistered slot should stay raw: %+v", out[0])
	}
	if out[1] != (master.Reward{Category: rewardCategoryItem, RewardID: 7042000}) {
		t.Fatalf("unresolvable client reward should stay raw: %+v", out[1])
	}
}

func TestConvertWishSlotsNoOps(t *testing.T) {
	rewards := []master.Reward{{Category: rewardCategoryItem, RewardID: 7042000}}
	// nil master, non-positive shop, empty rewards, empty registrations: all
	// must return the batch untouched.
	if out := convertWishSlots(nil, 65001005, rewards, []deltacomm.Row{reg(65001005, 0, 8001)}); out[0].RewardID != 7042000 {
		t.Fatal("nil master must not convert")
	}
	if out := convertWishSlots(wishFake(), 0, rewards, []deltacomm.Row{reg(65001005, 0, 8001)}); out[0].RewardID != 7042000 {
		t.Fatal("shop id 0 must not convert")
	}
	if out := convertWishSlots(wishFake(), 65001005, nil, []deltacomm.Row{reg(65001005, 0, 8001)}); len(out) != 0 {
		t.Fatal("empty batch must pass through")
	}
	if out := convertWishSlots(wishFake(), 65001005, rewards, nil); out[0].RewardID != 7042000 {
		t.Fatal("missing registrations must keep the raw item")
	}
}
