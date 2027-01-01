package master

import "testing"

// syntheticSlotGuarantee models an "S以上1体確定" 10-pull banner the way the
// official master data encodes it: a base rate group (200) containing the ★1/A
// tier plus an S tier, and a replace rate group (201) — used from roll position
// replaceRateGroupStep (10) within every batch — that omits the A tier. Lottery
// 101 has no replace configuration at all (like the official 1-pull pools).
func syntheticSlotGuarantee() *Data {
	d := &Data{
		files:         map[string]*File{},
		lotteryByID:   map[int64]Row{},
		rateByGroup:   map[int64][]Row{},
		rewardByGroup: map[int64][]Row{},
	}
	d.files["MasterLottery"] = &File{ByID: map[int64]Row{
		100: {
			"id":                       100,
			"masterLotteryRateGroupId": 200, "rewardCount": 10,
			"replaceRateGroupStep": 10, "replaceMasterLotteryRateGroupId": 201,
		},
		101: {"id": 101, "masterLotteryRateGroupId": 200, "rewardCount": 1},
	}}
	d.files["MasterLotteryRate"] = &File{Items: []Row{
		{"groupId": 200, "rarity": 1, "masterLotteryRewardGroupId": 300, "rate": 79},
		{"groupId": 200, "rarity": 2, "masterLotteryRewardGroupId": 301, "rate": 21},
		{"groupId": 201, "rarity": 2, "masterLotteryRewardGroupId": 301, "rate": 100},
	}}
	d.files["MasterLotteryReward"] = &File{Items: []Row{
		{"groupId": 300, "rewardCategory": 9, "rewardId": 1001},
		{"groupId": 301, "rewardCategory": 9, "rewardId": 2001},
	}}
	d.files["MasterCard"] = &File{ByID: map[int64]Row{
		1001: {"id": 1001, "rarity": 1},
		2001: {"id": 2001, "rarity": 2},
	}}
	d.buildIndices()
	return d
}

// alwaysA makes rollOne hit the first weighted tier of whatever group it is
// given: the A tier on the base group, the S tier on the replace group.
func alwaysA(int) int { return 0 }

func TestSlotGuaranteeSwitchesRateGroupAtLastPosition(t *testing.T) {
	d := syntheticSlotGuarantee()
	rewards, err := d.Roll(100, 10, alwaysA)
	if err != nil {
		t.Fatal(err)
	}
	if len(rewards) != 10 {
		t.Fatalf("want 10 rewards, got %d", len(rewards))
	}
	// Positions 1-9 roll on the base group (worst case: all A); position 10
	// rolls on the replace group and can no longer produce A.
	for i := 0; i < 9; i++ {
		if rewards[i].RewardID != 1001 {
			t.Fatalf("position %d should use the base group: %+v", i+1, rewards[i])
		}
	}
	if rewards[9].RewardID != 2001 {
		t.Fatalf("guarantee slot did not use the replace group: %+v", rewards[9])
	}
}

func TestLifetimeStepDoesNotSwitchWholeBatch(t *testing.T) {
	d := syntheticSlotGuarantee()
	// Regression for the upstream bug: with a high banner lifetime _step the
	// old code switched the entire 10-pull to the replace group, so the banner
	// stopped producing A cards altogether. The switch must be per-position.
	rewards, err := d.RollAtStep(100, 10, 1000, alwaysA)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9; i++ {
		if rewards[i].RewardID != 1001 {
			t.Fatalf("position %d lost the base group at step 1000: %+v", i+1, rewards[i])
		}
	}
	if rewards[9].RewardID != 2001 {
		t.Fatalf("last position must still use the replace group: %+v", rewards[9])
	}
}

func TestShortBatchNeverHitsReplaceGroup(t *testing.T) {
	d := syntheticSlotGuarantee()
	// Batches shorter than replaceRateGroupStep keep every roll on the base
	// group; no guarantee is injected.
	rewards, err := d.Roll(100, 9, alwaysA)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range rewards {
		if r.RewardID != 1001 {
			t.Fatalf("9-pull position %d switched groups: %+v", i+1, r)
		}
	}
}

func TestBannerWithoutReplaceConfigNeverSwitches(t *testing.T) {
	d := syntheticSlotGuarantee()
	// Lottery 101 has no replaceRateGroupStep: even a 10-pull at a high step
	// must stay entirely on the base group.
	rewards, err := d.RollAtStep(101, 10, 500, alwaysA)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range rewards {
		if r.RewardID != 1001 {
			t.Fatalf("replace-less banner position %d changed: %+v", i+1, r)
		}
	}
}

func TestNaturalRatesUntouchedBeforeGuaranteeSlot(t *testing.T) {
	d := syntheticSlotGuarantee()
	// intn just past the A tier: the base rolls already land on S naturally.
	// Nothing may be rewritten — the guarantee comes from the replace group
	// only for the last position, which here also yields the S card.
	rewards, err := d.Roll(100, 10, func(n int) int {
		if n == 100 {
			return 80
		}
		return 0
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range rewards {
		if r.RewardID != 2001 {
			t.Fatalf("reward %d was modified: %+v", i, r)
		}
	}
}
