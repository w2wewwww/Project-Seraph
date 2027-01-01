package httpapi

import (
	"context"
	"testing"

	"lilypad/internal/gem"
	"lilypad/internal/store/postgres"
)

// This opt-in calibration uses supplied master data with an empty disposable
// account. Synthetic regressions cover the same policies without game inputs.
func TestSuppliedMasterLotteryQuartzPointsAndGauge(t *testing.T) {
	s := newEconomyServer(t)
	for _, id := range []int64{62008471, 62008481, 62008461, 62008462} {
		if _, ok := s.master.Lottery(id); !ok {
			t.Skip("supplied snapshot lacks the calibration lottery")
		}
	}
	pg := s.store.(*postgres.Store)
	ctx := context.Background()
	xuid := "synthetic-supplied-master-lottery"
	uid, ok := s.resolvePlayer(ctx, xuid)
	if !ok {
		t.Fatal("cannot resolve disposable calibration account")
	}
	if _, err := pg.Set(ctx, uid, gem.Balance{Free: 10000, Paid: 10000}); err != nil {
		t.Fatal(err)
	}
	for _, draw := range []struct {
		id, cost int64
		count    int
	}{
		{62008471, 100, 1}, {62008471, 1500, 10}, {62008471, 2000, 10},
		{62008481, 0, 10}, {62008461, 300, 1}, {62008462, 3000, 10},
	} {
		assertRPCSuccess(t, post(t, s, "/api/lottery/draw", xuid, map[string]any{
			"masterLotteryId": draw.id, "rewardCount": draw.count, "gemCost": draw.cost, "consumeType": 0,
		}))
	}
	snapshot, err := pg.ExportSnapshot(ctx, uid)
	if err != nil || snapshot.Balance != (gem.Balance{Free: 6700, Paid: 6400}) {
		t.Fatal("supplied master debit split or step price differs", snapshot.Balance, err)
	}
	if itemCount(snapshot.Tables["user_item"], 7061267) != 11 || len(snapshot.Tables["user_lottery_gauge"]) != 1 || asInt(snapshot.Tables["user_lottery_gauge"][0]["_progress"]) != 11 {
		t.Fatal("supplied paid/free alternatives contributed to ordinary points or gauge")
	}
	assertQuartzHistory(t, pg, uid, []gem.Transaction{
		{Type: gem.TransactionConsume, Free: -3000, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 62008462}},
		{Type: gem.TransactionConsume, Free: -300, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 62008461}},
		{Type: gem.TransactionConsume, Paid: -2000, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 62008471}},
		{Type: gem.TransactionConsume, Paid: -1500, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 62008471}},
		{Type: gem.TransactionConsume, Paid: -100, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 62008471}},
	})
}
