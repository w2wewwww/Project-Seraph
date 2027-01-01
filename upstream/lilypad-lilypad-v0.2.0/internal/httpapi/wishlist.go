package httpapi

import (
	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
)

// wishMaster is the master-data surface the wishlist conversion needs.
type wishMaster interface {
	WishSlotIndex(itemID int64) (int64, bool)
	ClientLotteryReward(id int64) (category, rewardID int64, ok bool)
}

// convertWishSlots resolves wishlist slot items — the hidden "Style Selection
// Slot NN" rewards rolled by the SS tier of a wishlist pool — into the card
// the player registered at that slot: user_lottery_reward_select rows key
// (shop, _index) to a MasterClientLotteryReward id, which names the card.
// Slot hits without a registration at that index (or pointing at an unknown
// reward row) keep the raw item. The player-facing effect: an SS hit hands
// out one of the chosen wish cards, matching the banner text.
func convertWishSlots(md wishMaster, shopID int64, rewards []master.Reward, registrations []deltacomm.Row) []master.Reward {
	if md == nil || shopID <= 0 || len(rewards) == 0 {
		return rewards
	}
	byIndex := map[int64]int64{}
	for _, row := range registrations {
		if asInt(row["_masterLotteryShopId"]) != shopID {
			continue
		}
		if rwID := asInt(row["_masterLotteryRewardId"]); rwID > 0 {
			byIndex[asInt(row["_index"])] = rwID
		}
	}
	if len(byIndex) == 0 {
		return rewards
	}
	for i, rw := range rewards {
		if rw.Category != rewardCategoryItem {
			continue
		}
		idx, ok := md.WishSlotIndex(rw.RewardID)
		if !ok {
			continue
		}
		clientID, ok := byIndex[idx]
		if !ok {
			continue
		}
		cat, rewardID, ok := md.ClientLotteryReward(clientID)
		if !ok {
			continue
		}
		rewards[i] = master.Reward{Category: cat, RewardID: rewardID}
	}
	return rewards
}
