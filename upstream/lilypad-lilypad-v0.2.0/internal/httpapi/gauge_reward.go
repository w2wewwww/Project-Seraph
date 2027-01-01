package httpapi

import (
	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
)

// gaugeRewardMaster is the master surface settleGaugeThresholds needs.
// *master.Data satisfies it.
type gaugeRewardMaster interface {
	GaugeRewards(groupLabel string) []master.GaugeReward
	RewardGroup(label string) []master.GroupReward
	ItemID(label string) (int64, bool)
	CurrencyID(label string) (int64, bool)
	TermStockItemByLabel(label string) (id, effectiveDays int64, ok bool)
}

// gaugeSettlement is the payout owed for gauge thresholds crossed on one draw.
type gaugeSettlement struct {
	items      map[int64]int64
	currencies map[int64]int64
	termStock  []termStockGrant
	granted    []int64 // MasterLotteryGaugeReward ids paid by this settlement
}

// gaugeReceived reads the paid-threshold id set out of a user_lottery_gauge
// row. Save JSON decodes numbers as float64 and a brand-new row carries []any,
// so asInt covers both.
func gaugeReceived(row deltacomm.Row) map[int64]bool {
	out := map[int64]bool{}
	list, _ := row["_receivedLotteryGaugeRewardIdList"].([]any)
	for _, v := range list {
		if id := asInt(v); id != 0 {
			out[id] = true
		}
	}
	return out
}

// settleGaugeThresholds returns every gauge threshold at or below newProgress
// that has not been paid yet: items/currencies to merge into the draw's grant
// maps plus term-stock instances to mint. The official Reward.LotteryGauge*
// groups (all 175 of them) contain only category 1 (item) and 12 (term stock);
// category 10 (currency) is handled defensively and anything else is dropped
// after the threshold is marked paid — the lottery path carries no accessory
// or badge inventory. Marking once per threshold keeps the backfill bounded:
// a row already in receivedList is never re-settled.
func settleGaugeThresholds(md gaugeRewardMaster, rewardGroup string, received map[int64]bool, newProgress int64) gaugeSettlement {
	set := gaugeSettlement{items: map[int64]int64{}, currencies: map[int64]int64{}}
	for _, th := range md.GaugeRewards(rewardGroup) {
		if th.Progress > newProgress || received[th.ID] {
			continue
		}
		for _, rw := range md.RewardGroup(th.RewardGroup) {
			switch rw.Category {
			case rewardCategoryItem:
				if id, ok := md.ItemID(rw.MasterLabel); ok {
					set.items[id] += rw.Num
				}
			case 10:
				if id, ok := md.CurrencyID(rw.MasterLabel); ok {
					set.currencies[id] += rw.Num
				}
			case rewardCategoryTermStock:
				if id, days, ok := md.TermStockItemByLabel(rw.MasterLabel); ok {
					for i := int64(0); i < rw.Num; i++ {
						set.termStock = append(set.termStock, termStockGrant{id, days})
					}
				}
			}
		}
		set.granted = append(set.granted, th.ID)
	}
	return set
}

// appendGaugeReceived adds the settled threshold ids to the row's paid list.
func appendGaugeReceived(row deltacomm.Row, ids []int64) {
	if len(ids) == 0 {
		return
	}
	list, _ := row["_receivedLotteryGaugeRewardIdList"].([]any)
	for _, id := range ids {
		list = append(list, id)
	}
	row["_receivedLotteryGaugeRewardIdList"] = list
}
