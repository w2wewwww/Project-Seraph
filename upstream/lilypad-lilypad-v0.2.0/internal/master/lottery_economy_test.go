package master

import (
	"math"
	"testing"
)

func TestLotteryPointsRespectExplicitExchangeShopRelation(t *testing.T) {
	d := synthetic()
	d.lotteryByID[100] = Row{"masterLotteryShopId": 10}
	d.files["MasterLotteryShop"] = &File{ByID: map[int64]Row{
		10: {"masterShopId": 0, "releaseLabel": "release.synthetic"},
	}}
	d.files["MasterItem"] = &File{Items: []Row{
		{"id": 700, "label": "Lottery_Point_Synthetic", "exchangeReleaseLabel": "release.synthetic"},
	}}
	if id, ok := d.LotteryPointItemID(100); ok || id != 0 {
		t.Fatal("no-exchange shop granted another pool's points", id)
	}
	d.files["MasterLotteryShop"].ByID[10]["masterShopId"] = 20
	d.files["MasterShop"] = &File{ByID: map[int64]Row{
		20: {"consumeMasterItemLabel": "Lottery_Point_Synthetic"},
	}}
	if id, ok := d.LotteryPointItemID(100); !ok || id != 700 {
		t.Fatal("authoritative exchange point relation lost", id)
	}
	d.files["MasterShop"].ByID[20]["consumeMasterItemLabel"] = "Quartz"
	if _, ok := d.LotteryPointItemID(100); ok {
		t.Fatal("non-point exchange currency granted PT")
	}
	delete(d.files["MasterLotteryShop"].ByID[10], "masterShopId")
	if id, ok := d.LotteryPointItemID(100); !ok || id != 700 {
		t.Fatal("legacy omitted relation lost exact-label compatibility")
	}
}

func TestLotteryGaugeEligibilityBelongsToDrawEntry(t *testing.T) {
	d := synthetic()
	for id, allowed := range map[int64]bool{100: true, 101: false} {
		d.lotteryByID[id] = Row{"masterLotteryShopId": 10, "canIncreasingLotteryGauge": allowed}
	}
	d.lotteryByID[102] = Row{"masterLotteryShopId": 10}
	if !d.LotteryCanIncreaseGauge(100) || d.LotteryCanIncreaseGauge(101) || d.LotteryCanIncreaseGauge(102) || d.LotteryCanIncreaseGauge(999) {
		t.Fatal("shop identity overrode draw eligibility")
	}
}

func TestLotteryStepAmountsFollowStoredStepAndRejectIncompletePrices(t *testing.T) {
	d := synthetic()
	d.files["MasterLotteryStep"] = &File{Items: []Row{
		{"masterLotteryId": 100, "step": 1, "gemCost": 100, "rewardCount": 1},
		{"masterLotteryId": 100, "step": 2, "gemCost": 1500, "rewardCount": 10},
	}}
	for _, c := range []struct {
		step, cost int64
		count      int
	}{{0, 100, 1}, {1, 1500, 10}, {2, 1500, 10}, {math.MaxInt64, 1500, 10}} {
		cost, count, ok, err := d.LotteryStepAmounts(100, c.step)
		if err != nil || !ok || cost != c.cost || count != c.count {
			t.Fatal("step amounts did not use the stored step", c, cost, count, ok, err)
		}
	}
	delete(d.files["MasterLotteryStep"].Items[1], "rewardCount")
	if _, _, ok, err := d.LotteryStepAmounts(100, 1); !ok || err == nil {
		t.Fatal("incomplete explicit step price accepted")
	}
	delete(d.files["MasterLotteryStep"].Items[1], "gemCost")
	if _, _, ok, err := d.LotteryStepAmounts(100, 1); ok || err != nil {
		t.Fatal("legacy rate-only step did not retain compatibility")
	}
}
