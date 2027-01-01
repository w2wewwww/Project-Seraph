package master

import "testing"

// syntheticWish models a "choose N wish-list cards" banner the way the real
// master data encodes it (regular pool 62004091/shop 65001005): the SS tier of
// the rate group points at a reward group of hidden Item_WishListSlotNN items,
// while the advertised cards sit in a separate rate-0 showcase group. Lottery
// 102 rolls slot items only through its replace group. Lottery 103 is a step-up
// banner over the same slot group and therefore has MasterLotteryStep rows.
func syntheticWish() *Data {
	d := &Data{
		files:         map[string]*File{},
		lotteryByID:   map[int64]Row{},
		rateByGroup:   map[int64][]Row{},
		rewardByGroup: map[int64][]Row{},
	}
	d.files["MasterLottery"] = &File{ByID: map[int64]Row{
		101: {"id": 101, "masterLotteryRateGroupId": 200},
		102: {"id": 102, "masterLotteryRateGroupId": 201, "replaceMasterLotteryRateGroupId": 202},
		103: {"id": 103, "masterLotteryRateGroupId": 200},
		104: {"id": 104, "masterLotteryRateGroupId": 201},
	}}
	d.files["MasterLotteryRate"] = &File{Items: []Row{
		{"groupId": 200, "rarity": 1, "masterLotteryRewardGroupId": 300, "rate": 7900},
		{"groupId": 200, "rarity": 3, "masterLotteryRewardGroupId": 301, "rate": 300},
		{"groupId": 201, "rarity": 1, "masterLotteryRewardGroupId": 300, "rate": 10000},
		{"groupId": 202, "rarity": 3, "masterLotteryRewardGroupId": 301, "rate": 10000},
	}}
	d.files["MasterLotteryReward"] = &File{Items: []Row{
		{"groupId": 300, "rewardCategory": 9, "rewardId": 1001},
		{"groupId": 301, "rewardCategory": 1, "rewardId": 7042000},
		{"groupId": 301, "rewardCategory": 1, "rewardId": 7042001},
	}}
	d.files["MasterItem"] = &File{ByID: map[int64]Row{
		7042000: {"id": 7042000, "label": "Item_WishListSlot01", "category": 32, "value1": 0},
		7042001: {"id": 7042001, "label": "Item_WishListSlot02", "category": 32, "value1": 1},
		500001:  {"id": 500001, "label": "Item_TherapyFood", "category": 1, "value1": 5},
	}}
	d.files["MasterLotteryStep"] = &File{Items: []Row{
		{"masterLotteryId": "103", "step": 1},
	}}
	d.files["MasterClientLotteryReward"] = &File{ByID: map[int64]Row{
		8001:    {"id": 8001, "rewardCategory": 9, "rewardId": 1001104},
		8002:    {"id": 8002, "rewardCategory": 9, "rewardId": 1003103},
		8003:    {"id": 8003, "rewardCategory": 9, "rewardId": 0},
		9000001: {"id": 9000001, "rewardCategory": 1, "rewardId": 500001},
	}}
	d.buildIndices()
	return d
}

func TestWishSlotIndex(t *testing.T) {
	d := syntheticWish()
	if idx, ok := d.WishSlotIndex(7042000); !ok || idx != 0 {
		t.Fatalf("slot01 = (%d,%v), want (0,true)", idx, ok)
	}
	if idx, ok := d.WishSlotIndex(7042001); !ok || idx != 1 {
		t.Fatalf("slot02 = (%d,%v), want (1,true)", idx, ok)
	}
	if _, ok := d.WishSlotIndex(500001); ok {
		t.Fatal("ordinary item must not read as a wish slot")
	}
	if _, ok := d.WishSlotIndex(999999); ok {
		t.Fatal("unknown item must not read as a wish slot")
	}
	var nilData *Data
	if _, ok := nilData.WishSlotIndex(7042000); ok {
		t.Fatal("nil master must not match")
	}
}

func TestHasWishSlotsBaseAndReplace(t *testing.T) {
	d := syntheticWish()
	if !d.HasWishSlots(101) {
		t.Fatal("lottery with slot items in its base group must report wish slots")
	}
	if !d.HasWishSlots(102) {
		t.Fatal("lottery with slot items only in its replace group must report wish slots")
	}
	if d.HasWishSlots(104) {
		t.Fatal("lottery rolling only real reward groups must not report wish slots")
	}
	if d.HasWishSlots(12345) {
		t.Fatal("unknown lottery must not report wish slots")
	}
}

func TestStepTableAndPureWish(t *testing.T) {
	d := syntheticWish()
	if !d.LotteryUsesStepTable(103) {
		t.Fatal("103 has a MasterLotteryStep row and must read as a step banner")
	}
	if d.LotteryUsesStepTable(101) {
		t.Fatal("101 has no step rows")
	}
	if !d.IsWishListLottery(101) {
		t.Fatal("101 is a pure wishlist pool")
	}
	if d.IsWishListLottery(103) {
		t.Fatal("step-up banners keep the injection contract and are not pure wishlist pools")
	}
	if d.IsWishListLottery(104) {
		t.Fatal("non-slot pool is not a wishlist pool")
	}
	var nilData *Data
	if nilData.IsWishListLottery(101) {
		t.Fatal("nil master must not claim wishlist pools")
	}
}

func TestClientLotteryReward(t *testing.T) {
	d := syntheticWish()
	if cat, rid, ok := d.ClientLotteryReward(8001); !ok || cat != 9 || rid != 1001104 {
		t.Fatalf("8001 = (%d,%d,%v), want (9,1001104,true)", cat, rid, ok)
	}
	if _, _, ok := d.ClientLotteryReward(8003); ok {
		t.Fatal("reward id 0 is not a usable registration")
	}
	if _, _, ok := d.ClientLotteryReward(4242); ok {
		t.Fatal("unknown client reward id must not resolve")
	}
	var nilData *Data
	if _, _, ok := nilData.ClientLotteryReward(8001); ok {
		t.Fatal("nil master must not resolve")
	}
}
