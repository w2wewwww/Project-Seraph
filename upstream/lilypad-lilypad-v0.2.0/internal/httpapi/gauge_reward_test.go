package httpapi

import (
	"encoding/json"
	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"testing"
)

// fakeGaugeMaster implements gaugeRewardMaster with in-memory rows.
type fakeGaugeMaster struct {
	thresholds map[string][]master.GaugeReward
	groups     map[string][]master.GroupReward
	items      map[string]int64
	currencies map[string]int64
	termStock  map[string][2]int64
}

func (f *fakeGaugeMaster) GaugeRewards(g string) []master.GaugeReward { return f.thresholds[g] }
func (f *fakeGaugeMaster) RewardGroup(l string) []master.GroupReward  { return f.groups[l] }
func (f *fakeGaugeMaster) ItemID(l string) (int64, bool)              { id, ok := f.items[l]; return id, ok }
func (f *fakeGaugeMaster) CurrencyID(l string) (int64, bool) {
	id, ok := f.currencies[l]
	return id, ok
}
func (f *fakeGaugeMaster) TermStockItemByLabel(l string) (int64, int64, bool) {
	v, ok := f.termStock[l]
	if !ok {
		return 0, 0, false
	}
	return v[0], v[1], true
}

func newFakeGaugeMaster() *fakeGaugeMaster {
	return &fakeGaugeMaster{
		thresholds: map[string][]master.GaugeReward{"grp": {
			{ID: 20, Progress: 20, RewardGroup: "R20"},
			{ID: 50, Progress: 50, RewardGroup: "R50"},
			{ID: 100, Progress: 100, RewardGroup: "R100"},
			{ID: 200, Progress: 200, RewardGroup: "R200"},
		}},
		groups: map[string][]master.GroupReward{
			"R20":  {{ID: 1, Category: rewardCategoryItem, Num: 1, MasterLabel: "Item_AlmightyPiece_Rank4"}},
			"R50":  {{ID: 2, Category: 10, Num: 3, MasterLabel: "item_GP"}},
			"R100": {{ID: 3, Category: rewardCategoryTermStock, Num: 2, MasterLabel: "StockItem.ticket.SS"}},
			"R200": {{ID: 4, Category: rewardCategoryAccessory, Num: 1, MasterLabel: "Acc.Ring001"}},
		},
		items:      map[string]int64{"Item_AlmightyPiece_Rank4": 70100},
		currencies: map[string]int64{"item_GP": 1},
		termStock:  map[string][2]int64{"StockItem.ticket.SS": {555, 30}},
	}
}

func TestSettleGaugeThresholdsBackfillAndCategories(t *testing.T) {
	md := newFakeGaugeMaster()
	// Progress 100 (after a backfill draw) pays 20+50+100, not 200.
	set := settleGaugeThresholds(md, "grp", map[int64]bool{}, 100)
	if got := set.granted; len(got) != 3 || got[0] != 20 || got[1] != 50 || got[2] != 100 {
		t.Fatalf("granted = %v, want [20 50 100]", got)
	}
	if set.items[70100] != 1 || len(set.items) != 1 {
		t.Fatalf("items = %v, want {70100:1}", set.items)
	}
	if set.currencies[1] != 3 || len(set.currencies) != 1 {
		t.Fatalf("currencies = %v, want {1:3}", set.currencies)
	}
	if len(set.termStock) != 2 || set.termStock[0] != (termStockGrant{555, 30}) {
		t.Fatalf("termStock = %v, want two {555,30} instances (num=2)", set.termStock)
	}
}

func TestSettleGaugeThresholdsSkipsReceivedAndFuture(t *testing.T) {
	md := newFakeGaugeMaster()
	set := settleGaugeThresholds(md, "grp", map[int64]bool{20: true}, 50)
	if len(set.granted) != 1 || set.granted[0] != 50 {
		t.Fatalf("granted = %v, want only [50] (20 already paid, 100/200 unreachable)", set.granted)
	}
	if len(set.items) != 0 || set.currencies[1] != 3 {
		t.Fatalf("unexpected payout: items %v currencies %v", set.items, set.currencies)
	}
	// Equality crosses the threshold.
	if got := settleGaugeThresholds(md, "grp", map[int64]bool{}, 20); len(got.granted) != 1 || got.granted[0] != 20 {
		t.Fatalf("progress == threshold must grant it, got %v", got.granted)
	}
}

func TestSettleGaugeThresholdsMarksUnsupportedCategoryPaid(t *testing.T) {
	md := newFakeGaugeMaster()
	// Category 2 (accessory) has no lottery-path inventory: the threshold is
	// marked paid but yields no rows — never re-scanned, never duplicated.
	set := settleGaugeThresholds(md, "grp", map[int64]bool{20: true, 50: true, 100: true}, 200)
	if len(set.granted) != 1 || set.granted[0] != 200 {
		t.Fatalf("granted = %v, want [200]", set.granted)
	}
	if len(set.items) != 0 || len(set.currencies) != 0 || len(set.termStock) != 0 {
		t.Fatalf("unsupported category must yield no payouts, got %+v", set)
	}
}

func TestGaugeReceivedReadsFloatAndIntIds(t *testing.T) {
	row := deltacomm.Row{
		"_receivedLotteryGaugeRewardIdList": []any{float64(20), int64(50), json.Number("100")},
	}
	got := gaugeReceived(row)
	if len(got) != 3 || !got[20] || !got[50] || !got[100] {
		t.Fatalf("gaugeReceived = %v, want {20,50,100}", got)
	}
	appendGaugeReceived(row, []int64{200})
	list, _ := row["_receivedLotteryGaugeRewardIdList"].([]any)
	if len(list) != 4 || asInt(list[3]) != 200 {
		t.Fatalf("appendGaugeReceived produced %v", list)
	}
	// Missing field on a legacy row decodes to an empty set, append creates it.
	legacy := deltacomm.Row{}
	if len(gaugeReceived(legacy)) != 0 {
		t.Fatal("legacy row must decode to empty received set")
	}
	appendGaugeReceived(legacy, nil)
	if _, ok := legacy["_receivedLotteryGaugeRewardIdList"]; ok {
		t.Fatal("append with no ids must not create the field")
	}
}
