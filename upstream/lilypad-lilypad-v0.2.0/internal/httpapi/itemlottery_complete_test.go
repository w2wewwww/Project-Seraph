package httpapi

import (
	"context"
	"os"
	"testing"
	"time"

	"lilypad/internal/config"
	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/model"
	"lilypad/internal/sign"
	"lilypad/internal/store/postgres"
)

// Draining a SnapEvent BOX must pay the Complete reward on the finishing draw
// (SnapEvent_complete = 100 hard currency), credit the gems, and mark the box
// terminated (afterPickupCompleteType=1).
func TestItemLotteryEventBoxCompletionGrantsCompleteReward(t *testing.T) {
	dsn := os.Getenv("LILYPAD_TEST_DSN")
	dir := os.Getenv("LILYPAD_DATA_DIR")
	if dsn == "" || dir == "" {
		t.Skip("LILYPAD_TEST_DSN and LILYPAD_DATA_DIR required")
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	pg, err := postgres.New(context.Background(), dsn, model.NewPlayerSeed())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	s := New(&config.Config{}, sign.NoopSigner{}, pg, pg, md, nil)

	medalID, ok := md.ItemID("EventToken_SC0009")
	if !ok {
		t.Fatal("master data lacks EventToken_SC0009")
	}
	xuid := "realdata-boxcomplete-" + time.Now().Format("150405.000000000")
	uid, ok := s.resolvePlayer(context.Background(), xuid)
	if !ok {
		t.Fatal("test client identity could not be resolved")
	}
	if err := pg.ImportTables(context.Background(), uid, map[string][]deltacomm.Row{
		"user_item": {{"_id": medalID, "_num": int64(100000)}},
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := pg.Get(context.Background(), uid)

	terminated := false
	for i := 0; i < 60; i++ {
		out := post(t, s, "/api/item/lottery/draw", xuid, map[string]any{
			"masterItemLotteryId": int64(226009001),
			"drawCount":           1,
		})
		if code := asInt(out["code"]); code != 0 {
			t.Fatalf("draw %d rejected: code=%d out=%v", i, code, out)
		}
		snap, err := pg.ExportSnapshot(context.Background(), uid)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range snap.Tables["user_item_lottery"] {
			if asBool(row["_isTerminated"]) {
				terminated = true
			}
		}
		if terminated {
			break
		}
	}
	if !terminated {
		t.Fatal("BOX1 did not terminate within 60 draws")
	}

	snap, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	paid := false
	for _, res := range snap.Tables["user_item_lottery_result"] {
		list, _ := res["_completeReward"].([]any)
		for _, raw := range list {
			cr, _ := raw.(map[string]any)
			if asInt(cr["_grantedNum"]) == 100 {
				paid = true
			}
		}
	}
	if !paid {
		t.Fatalf("box completion never granted the 100-gem Complete reward: %v", snap.Tables["user_item_lottery_result"])
	}
	after, _ := pg.Get(context.Background(), uid)
	if after.Free-before.Free != 100 {
		t.Fatalf("gem delta = %d, want 100", after.Free-before.Free)
	}
}
