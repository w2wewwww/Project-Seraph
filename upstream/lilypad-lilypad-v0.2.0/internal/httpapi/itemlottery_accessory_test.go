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

// The SnapEvent BOX gacha (activity medal gacha) grants category-2 accessory
// rewards (e.g. Reward.ItemLottery.SnapEvent9.1.3 -> Acc.Soul.IIshii07). The
// draw must settle them as minted user_accessory rows instead of rejecting the
// whole batch. Runs against a scratch database and real master data.
func TestItemLotteryEventBoxGrantsAccessory(t *testing.T) {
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

	// SC0009 BOX1 = item lottery 226009001, consumes EventToken_SC0009 (7060062).
	medalID, ok := md.ItemID("EventToken_SC0009")
	if !ok {
		t.Fatal("master data lacks EventToken_SC0009")
	}
	xuid := "realdata-acc-" + time.Now().Format("150405.000000000")
	uid, ok := s.resolvePlayer(context.Background(), xuid)
	if !ok {
		t.Fatal("test client identity could not be resolved")
	}
	if err := pg.ImportTables(context.Background(), uid, map[string][]deltacomm.Row{
		"user_item": {{"_id": medalID, "_num": int64(100000)}},
	}); err != nil {
		t.Fatal(err)
	}

	minted := 0
	for i := 0; i < 120; i++ {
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
		minted = len(snap.Tables["user_accessory"])
		if minted > 0 {
			t.Logf("accessory minted after %d draws", i+1)
			break
		}
	}
	if minted == 0 {
		t.Fatal("BOX1 completed without the accessory reward ever settling")
	}
}
