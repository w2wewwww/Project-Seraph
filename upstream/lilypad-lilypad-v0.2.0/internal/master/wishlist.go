package master

import "strings"

// wishlistSlotLabelPrefix is the MasterItem label prefix of the hidden
// "Style Selection Slot NN" items (Item_WishListSlot01..10, category 32,
// belongingsHide). Their value1 is the 0-based index into the player's
// registered wish list (user_lottery_reward_select._index) for the shop.
const wishlistSlotLabelPrefix = "Item_WishListSlot"

// wishRewardCategoryItem is the MasterLotteryReward category for items.
const wishRewardCategoryItem = 1

// WishSlotIndex reports the wish-list slot index occupied by a MasterItem id
// that is one of the hidden wishlist slot rewards ("スタイル選択枠NN"). ok is
// false for every other item id.
func (d *Data) WishSlotIndex(itemID int64) (int64, bool) {
	if d == nil || itemID <= 0 {
		return 0, false
	}
	f, ok := d.File("MasterItem")
	if !ok {
		return 0, false
	}
	row, ok := f.ByID[itemID]
	if !ok {
		return 0, false
	}
	lbl, _ := row["label"].(string)
	if !strings.HasPrefix(lbl, wishlistSlotLabelPrefix) {
		return 0, false
	}
	idx, ok := num(row["value1"])
	return idx, ok && idx >= 0
}

// HasWishSlots reports whether any tier of the lottery's rate groups (base or
// per-position replace) rolls a reward group that contains wishlist slot
// items. Such pools are the "choose your wish list" banners: their advertised
// SS cards sit in a rate-0 showcase group and are only ever granted by
// converting a slot item hit into the registered wish card.
func (d *Data) HasWishSlots(lotteryID int64) bool {
	if d == nil {
		return false
	}
	row, ok := d.lotteryByID[lotteryID]
	if !ok {
		return false
	}
	var groupIDs []int64
	if g, ok := num(row["masterLotteryRateGroupId"]); ok && g > 0 {
		groupIDs = append(groupIDs, g)
	}
	if g, ok := num(row["replaceMasterLotteryRateGroupId"]); ok && g > 0 {
		groupIDs = append(groupIDs, g)
	}
	for _, rg := range groupIDs {
		for _, rate := range d.rateByGroup[rg] {
			grp, _ := num(rate["masterLotteryRewardGroupId"])
			for _, rw := range d.rewardByGroup[grp] {
				if cat, _ := num(rw["rewardCategory"]); cat != wishRewardCategoryItem {
					continue
				}
				if rid, _ := num(rw["rewardId"]); rid > 0 {
					if _, ok := d.WishSlotIndex(rid); ok {
						return true
					}
				}
			}
		}
	}
	return false
}

// LotteryUsesStepTable reports whether MasterLotteryStep carries per-step rows
// for the lottery (STEP-up banners). Those banners declare their batch
// guarantee through the client's selectCardIds and keep the えらべる injection
// contract; plain wishlist pools do not.
func (d *Data) LotteryUsesStepTable(lotteryID int64) bool {
	if d == nil {
		return false
	}
	f, ok := d.File("MasterLotteryStep")
	if !ok {
		return false
	}
	for _, r := range f.Items {
		if id, _ := num(r["masterLotteryId"]); id == lotteryID {
			return true
		}
	}
	return false
}

// IsWishListLottery reports a pure wishlist pool: its tiers roll wishlist slot
// items and it is not a step-up banner. For these lotteries the client's
// selectCardIds field carries the registered wish list, NOT a per-batch
// guaranteed pick, so the server must not inject them into the roll (doing so
// makes every single pull a wish card). The official contract is: roll the
// weighted tiers; when the SS tier lands on a slot item, convert it into the
// card registered at that slot index.
func (d *Data) IsWishListLottery(lotteryID int64) bool {
	if d == nil {
		return false
	}
	return d.HasWishSlots(lotteryID) && !d.LotteryUsesStepTable(lotteryID)
}

// ClientLotteryReward resolves a MasterClientLotteryReward id (the id space
// the client uses to register wish-list picks) into its reward category and
// reward id.
func (d *Data) ClientLotteryReward(id int64) (category, rewardID int64, ok bool) {
	if d == nil || id <= 0 {
		return 0, 0, false
	}
	f, ok := d.File("MasterClientLotteryReward")
	if !ok {
		return 0, 0, false
	}
	row, found := f.ByID[id]
	if !found {
		return 0, 0, false
	}
	cat, ok1 := num(row["rewardCategory"])
	rid, ok2 := num(row["rewardId"])
	if !ok1 || !ok2 || rid <= 0 {
		return 0, 0, false
	}
	return cat, rid, true
}
