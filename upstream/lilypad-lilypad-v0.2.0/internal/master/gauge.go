package master

import "sort"

// LotteryCanIncreaseGauge gates progress on the draw entry, independently of
// the shop's gauge definition. Paid/free alternatives may share a shop.
func (d *Data) LotteryCanIncreaseGauge(lotteryID int64) bool {
	if d == nil {
		return false
	}
	row, ok := d.lotteryByID[lotteryID]
	if !ok {
		return false
	}
	allowed, _ := row["canIncreasingLotteryGauge"].(bool)
	return allowed
}

// GaugeDef is one MasterLotteryGauge row resolved for a lottery shop.
type GaugeDef struct {
	GaugeID       int64
	UpperLimit    int64
	AmountPerDraw int64
	RewardGroup   string
}

// GaugeReward is one MasterLotteryGaugeReward threshold row: when the gauge
// reaches Progress, the RewardGroup (a MasterReward groupLabel) is paid out.
type GaugeReward struct {
	ID          int64
	Progress    int64
	RewardGroup string
}

// GaugeRewards returns the threshold rows of a gauge reward group
// (MasterLotteryGauge.masterLotteryGaugeRewardGroupLabel), sorted by ascending
// progress. The official client carries the paid ids in
// user_lottery_gauge._receivedLotteryGaugeRewardIdList but never sends a claim
// request for them — the server settles thresholds on the draw that crosses
// them (see settleGaugeThresholds in internal/httpapi).
func (d *Data) GaugeRewards(groupLabel string) []GaugeReward {
	if d == nil || groupLabel == "" {
		return nil
	}
	f, ok := d.File("MasterLotteryGaugeReward")
	if !ok {
		return nil
	}
	var out []GaugeReward
	for _, r := range f.Items {
		if g, _ := r["groupLabel"].(string); g != groupLabel {
			continue
		}
		var gr GaugeReward
		gr.ID, _ = num(r["id"])
		gr.Progress, _ = num(r["progress"])
		gr.RewardGroup, _ = r["masterRewardGroupLabel"].(string)
		out = append(out, gr)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Progress != out[j].Progress {
			return out[i].Progress < out[j].Progress
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// GaugeForShop resolves a lottery shop's pity gauge via
// MasterLotteryShop.masterLotteryGaugeLabel. ok is false when the shop has no
// gauge or the gauge master data is absent. Drawing a gauge-enabled shop must
// bump the matching user_lottery_gauge row: the client derives the gauge UI and
// its post-draw state machine from that table, and a missing update leaves the
// result screen waiting forever (observed as a silent freeze on 6.12.0).
func (d *Data) GaugeForShop(shopID int64) (GaugeDef, bool) {
	if d == nil {
		return GaugeDef{}, false
	}
	shops, ok := d.File("MasterLotteryShop")
	if !ok {
		return GaugeDef{}, false
	}
	label, _ := shops.ByID[shopID]["masterLotteryGaugeLabel"].(string)
	if label == "" {
		return GaugeDef{}, false
	}
	f, ok := d.File("MasterLotteryGauge")
	if !ok {
		return GaugeDef{}, false
	}
	for _, r := range f.Items {
		if s, _ := r["label"].(string); s == label {
			return GaugeDef{
				GaugeID:       numField(r, "id"),
				UpperLimit:    numField(r, "upperLimit"),
				AmountPerDraw: numField(r, "amountPerDraw"),
				RewardGroup:   strField(r, "masterLotteryGaugeRewardGroupLabel"),
			}, true
		}
	}
	return GaugeDef{}, false
}
