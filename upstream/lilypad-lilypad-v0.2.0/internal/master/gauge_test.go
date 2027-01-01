package master

import "testing"

func TestGaugeRewardsFiltersAndSortsByProgress(t *testing.T) {
	d := &Data{files: map[string]*File{}}
	d.files["MasterLotteryGaugeReward"] = &File{Items: []Row{
		{"id": float64(196008313), "groupLabel": "lotteryGaugeReward_1611", "progress": float64(100), "masterRewardGroupLabel": "Reward.C"},
		{"id": float64(196008311), "groupLabel": "lotteryGaugeReward_1611", "progress": float64(20), "masterRewardGroupLabel": "Reward.A"},
		{"id": float64(999999999), "groupLabel": "lotteryGaugeReward_other", "progress": float64(10), "masterRewardGroupLabel": "Reward.X"},
		{"id": float64(196008312), "groupLabel": "lotteryGaugeReward_1611", "progress": float64(50), "masterRewardGroupLabel": "Reward.B"},
	}}
	got := d.GaugeRewards("lotteryGaugeReward_1611")
	if len(got) != 3 {
		t.Fatalf("GaugeRewards returned %d rows, want 3 (other group must be filtered out): %v", len(got), got)
	}
	wantIDs := []int64{196008311, 196008312, 196008313}
	wantProgress := []int64{20, 50, 100}
	wantGroups := []string{"Reward.A", "Reward.B", "Reward.C"}
	for i, r := range got {
		if r.ID != wantIDs[i] || r.Progress != wantProgress[i] || r.RewardGroup != wantGroups[i] {
			t.Fatalf("row %d = %+v, want id %d progress %d group %q", i, r, wantIDs[i], wantProgress[i], wantGroups[i])
		}
	}
	if d.GaugeRewards("") != nil {
		t.Fatal("empty group label must return nil")
	}
	if d.GaugeRewards("nope") != nil {
		t.Fatal("unknown group label must return nil")
	}
	var nilD *Data
	if nilD.GaugeRewards("x") != nil {
		t.Fatal("nil Data must return nil")
	}
}
