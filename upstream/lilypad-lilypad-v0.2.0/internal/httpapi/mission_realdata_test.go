package httpapi

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"lilypad/internal/config"
	"lilypad/internal/master"
	"lilypad/internal/model"
	"lilypad/internal/sign"
	"lilypad/internal/store/postgres"
)

// sampleMissionsByCategory picks claimable missions from real master data, one
// per reward group so a failure names the exact category the server cannot mint.
func sampleMissionsByCategory(md *master.Data, want map[int64]bool, perCategory int) map[int64][]int64 {
	missions, ok := md.File("MasterMission")
	if !ok {
		return nil
	}
	picks := map[int64][]int64{}
	seenGroup := map[string]bool{}
	for _, m := range missions.Items {
		id := asInt(m["id"])
		group, _ := m["masterRewardGroupLabel"].(string)
		if id <= 0 || group == "" || seenGroup[group] {
			continue
		}
		cats := map[int64]bool{}
		for _, r := range md.RewardGroup(group) {
			if want[r.Category] {
				cats[r.Category] = true
			}
		}
		if len(cats) == 0 {
			continue
		}
		seenGroup[group] = true
		for cat := range cats {
			if len(picks[cat]) < perCategory {
				picks[cat] = append(picks[cat], id)
			}
		}
	}
	return picks
}

// Claiming real missions must settle the accessory, term-stock and title-badge
// categories instead of aborting the batch. Runs only against a scratch database
// and an extracted master-data directory, the same pairing the other economy
// integration tests use.
func TestClaimRealMissionsWithInventoryCategories(t *testing.T) {
	dsn := os.Getenv("LILYPAD_TEST_DSN")
	dir := os.Getenv("LILYPAD_DATA_DIR")
	if dsn == "" || dir == "" {
		t.Skip("LILYPAD_TEST_DSN and LILYPAD_DATA_DIR required for real master data test")
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	categories := map[int64]bool{1: true, rewardCategoryAccessory: true, rewardCategoryTermStock: true, rewardCategoryTitleBadge: true}
	picks := sampleMissionsByCategory(md, categories, 25)
	for _, cat := range []int64{rewardCategoryAccessory, rewardCategoryTermStock, rewardCategoryTitleBadge} {
		if len(picks[cat]) == 0 {
			t.Fatalf("master data has no category %d mission to check", cat)
		}
	}
	pg, err := postgres.New(context.Background(), dsn, model.NewPlayerSeed())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	s := New(&config.Config{}, sign.NoopSigner{}, pg, pg, md, nil)

	minted := map[int64]int{}
	for cat, ids := range picks {
		for _, missionID := range ids {
			xuid := fmt.Sprintf("realdata-%d-%d-%d", cat, missionID, time.Now().UnixNano())
			out := post(t, s, "/api/mission/receive", xuid, map[string]any{"hdr": "", "masterMissionIds": []any{missionID}})
			if asInt(out["code"]) != 0 {
				group, _ := md.MissionRewardGroup(missionID)
				t.Fatalf("category %d mission %d (group %s) not claimable: %v", cat, missionID, group, out["message"])
			}
			if rows, ok := putItems(t, out)[inventoryTableForCategory(cat)].([]any); ok {
				minted[cat] += len(rows)
			}
		}
	}
	// A claim that settles but mints nothing would pass the code check silently.
	for _, cat := range []int64{rewardCategoryAccessory, rewardCategoryTermStock, rewardCategoryTitleBadge} {
		if minted[cat] == 0 {
			t.Fatalf("category %d claimed %d missions but minted no rows", cat, len(picks[cat]))
		}
	}
}

// inventoryTableForCategory names the save table each mintable category writes.
func inventoryTableForCategory(category int64) string {
	switch category {
	case rewardCategoryAccessory:
		return "user_accessory"
	case rewardCategoryTermStock:
		return "user_term_stock_item"
	case rewardCategoryTitleBadge:
		return "user_title_badge"
	}
	return "user_item"
}
