package master

import (
	"math"
	"testing"
)

func TestLotteryStepAmountsMatchRateStepAndRejectIncompletePrices(t *testing.T) {
	d := synthetic()
	d.files["MasterLotteryStep"] = &File{Items: []Row{
		{"masterLotteryId": 100, "step": 1, "gemCost": 100, "rewardCount": 1},
		{"masterLotteryId": 100, "step": 2, "gemCost": 1500, "rewardCount": 10},
	}}
	for _, tc := range []struct {
		step, cost int64
		count      int
	}{{0, 100, 1}, {1, 1500, 10}, {2, 1500, 10}, {math.MaxInt64, 1500, 10}} {
		cost, count, ok, err := d.LotteryStepAmounts(100, tc.step)
		if err != nil || !ok || cost != tc.cost || count != tc.count {
			t.Fatal("price does not use the stored completed step", tc, cost, count, ok, err)
		}
	}
	delete(d.files["MasterLotteryStep"].Items[1], "rewardCount")
	if _, _, ok, err := d.LotteryStepAmounts(100, 1); !ok || err == nil {
		t.Fatal("incomplete explicit step price accepted")
	}
	delete(d.files["MasterLotteryStep"].Items[1], "gemCost")
	if _, _, ok, err := d.LotteryStepAmounts(100, 1); ok || err != nil {
		t.Fatal("legacy rate-only step lost compatibility")
	}
}
