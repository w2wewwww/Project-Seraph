package httpapi

import (
	"os"
	"testing"

	"lilypad/internal/master"
)

// Repro: encounter (wave battle) ticket missions must validate cleanly.
func TestWaveBattleMissionClaimsValidate(t *testing.T) {
	dir := os.Getenv("LILYPAD_DATA_DIR")
	if dir == "" {
		t.Skip("LILYPAD_DATA_DIR required")
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{
		79078901, 79078902, 79078903, 79078904, 79078905, 79078906,
		79080801, 79080802, 79080803, 79080804, 79080805, 79080806,
	}
	for _, id := range ids {
		grp, ok := md.MissionRewardGroup(id)
		if !ok {
			t.Errorf("mission %d: no reward group", id)
			continue
		}
		lbl, _ := md.MissionLabel(id)
		if err := validateMissionRewards(md, grp, lbl, 1, true, true); err != nil {
			t.Errorf("mission %d group %s: validate: %v", id, grp, err)
			continue
		}
		inv := &missionInventory{}
		items := map[int64]int64{}
		currencies := map[int64]int64{}
		profile := map[string]int64{}
		var gems int64
		if err := accumulateMissionRewards(md, grp, lbl, 1, true, true, inv, currencies, items, profile, &gems); err != nil {
			t.Errorf("mission %d group %s: accumulate: %v", id, grp, err)
			continue
		}
		t.Logf("mission %d OK: items=%v termStock=%d skipped=%v", id, items, len(inv.TermStock), inv.Skipped)
	}
}
