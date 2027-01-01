package httpapi

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"lilypad/internal/gem"
)

func paidStepDefinitions(defs map[string][]map[string]any) {
	row := defs["MasterLottery"][0]
	row["consumeType"], row["gemCost"] = 1, 100
	defs["MasterItem"] = append(defs["MasterItem"], map[string]any{"id": 702, "label": "synthetic.card.piece"})
	defs["MasterCard"] = []map[string]any{{"id": 1001, "label": "synthetic.card", "masterItemLabel": "synthetic.card.piece"}}
	for step, price := range []int{100, 1500, 2000, 3000, 100, 1500, 2000, 3000} {
		count := 10
		if price == 100 {
			count = 1
		}
		defs["MasterLotteryStep"] = append(defs["MasterLotteryStep"], map[string]any{"id": step + 1, "masterLotteryId": 100, "step": step + 1, "masterLotteryRateGroupId": 200, "gemCost": price, "rewardCount": count})
	}
}

func TestLotteryPaidStepsUsePaidBalanceCurrentPriceAndExactRetry(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, paidStepDefinitions)
	ctx := context.Background()
	if _, err := pg.Set(ctx, uid, gem.Balance{Free: 10000, Paid: 20000}); err != nil {
		t.Fatal(err)
	}
	token := testSessionToken(xuid + "paid-steps")
	if err := pg.BeginSession(ctx, uid, token, 1000); err != nil {
		t.Fatal(err)
	}
	for step, price := range []int{100, 1500, 2000, 3000, 100, 1500, 2000, 3000} {
		count := 10
		if price == 100 {
			count = 1
		}
		// Older clients echo the first quote and use consumeType zero. The
		// master still supplies the paid-only policy and current step price.
		body := map[string]any{"masterLotteryId": 100, "rewardCount": count, "consumeType": 0, "gemCost": 100}
		_, first := postWithSession(t, s, "/api/lottery/draw", xuid, token, int64(1001+step), body)
		assertRPCSuccess(t, first)
		_, retry := postWithSession(t, s, "/api/lottery/draw", xuid, token, int64(1001+step), body)
		assertRPCSuccess(t, retry)
		if !reflect.DeepEqual(first, retry) {
			t.Fatal("paid step retry changed its committed response")
		}
	}
	snapshot, err := pg.ExportSnapshot(ctx, uid)
	if err != nil || snapshot.Balance != (gem.Balance{Free: 10000, Paid: 6800}) || len(snapshot.Tables["user_lottery"]) != 1 || asInt(snapshot.Tables["user_lottery"][0]["_step"]) != 8 || asInt(snapshot.Tables["user_lottery"][0]["_issueRewardCount"]) != 62 {
		t.Fatal("paid steps consumed free quartz or reused the initial price", snapshot.Balance, snapshot.Tables["user_lottery"], err)
	}
	journal, more, err := pg.History(ctx, uid, 0, 20)
	if err != nil || more || len(journal) != 8 {
		t.Fatal("paid step retry added journal entries", journal, err)
	}
	for i, price := range []int64{3000, 2000, 1500, 100, 3000, 2000, 1500, 100} {
		if journal[i].Type != gem.TransactionConsume || journal[i].Free != 0 || journal[i].Paid != -price || journal[i].Reason.MasterLotteryID != 100 {
			t.Fatal("paid-step journal has the wrong funding or price", journal[i])
		}
	}
}

func TestLotteryPaidStepInvalidPaymentRollsBack(t *testing.T) {
	for _, tc := range []struct {
		name        string
		paid        int64
		cost, count int
	}{{"insufficient_paid", 99, 100, 1}, {"missing_cost", 1000, 0, 1}, {"wrong_reward_count", 1000, 100, 10}} {
		t.Run(tc.name, func(t *testing.T) {
			s, pg, xuid, uid := newIntegrityServerWithMaster(t, paidStepDefinitions)
			ctx := context.Background()
			if _, err := pg.Set(ctx, uid, gem.Balance{Free: 10000, Paid: tc.paid}); err != nil {
				t.Fatal(err)
			}
			token := testSessionToken(xuid + "invalid-paid-step")
			if err := pg.BeginSession(ctx, uid, token, 1000); err != nil {
				t.Fatal(err)
			}
			before, err := pg.ExportSnapshot(ctx, uid)
			if err != nil {
				t.Fatal(err)
			}
			_, out := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, map[string]any{"masterLotteryId": 100, "rewardCount": tc.count, "consumeType": 0, "gemCost": tc.cost})
			if out == nil || asInt(out["code"]) == 0 {
				t.Fatal("invalid paid step settled", out)
			}
			after, err := pg.ExportSnapshot(ctx, uid)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("invalid paid step changed the wallet or draw", before, after, err)
			}
			journal, _, err := pg.History(ctx, uid, 0, 20)
			if err != nil || len(journal) != 0 {
				t.Fatal("invalid paid step committed a debit", journal, err)
			}
		})
	}
}

func TestLotteryConcurrentPaidStepsResolvePriceUnderPlayerLock(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, func(defs map[string][]map[string]any) {
		paidStepDefinitions(defs)
		defs["MasterLotteryStep"][1]["rewardCount"] = 1
	})
	ctx := context.Background()
	if _, err := pg.Set(ctx, uid, gem.Balance{Free: 10000, Paid: 2000}); err != nil {
		t.Fatal(err)
	}
	token := testSessionToken(xuid + "concurrent-paid-steps")
	if err := pg.BeginSession(ctx, uid, token, 1000); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan map[string]any, 2)
	for _, msgid := range []int64{1001, 1002} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, out := postWithSession(t, s, "/api/lottery/draw", xuid, token, msgid, map[string]any{"masterLotteryId": 100, "rewardCount": 1, "consumeType": 0, "gemCost": 100})
			results <- out
		}()
	}
	wg.Wait()
	close(results)
	for out := range results {
		assertRPCSuccess(t, out)
	}
	balance, err := pg.Get(ctx, uid)
	if err != nil || balance != (gem.Balance{Free: 10000, Paid: 400}) {
		t.Fatal("concurrent steps reused the cheap quote or spent free quartz", balance, err)
	}
}

func TestSuppliedSteamPaidStepLottery(t *testing.T) {
	s := newEconomyServer(t)
	if _, ok := s.master.Lottery(62008621); !ok {
		t.Skip("supplied master lacks the paid-step calibration lottery")
	}
	ctx := context.Background()
	uid, ok := s.resolvePlayer(ctx, "synthetic-steam-paid-step-calibration")
	if !ok {
		t.Fatal("cannot resolve disposable calibration account")
	}
	if _, err := s.gems.Set(ctx, uid, gem.Balance{Free: 170, Paid: 20000}); err != nil {
		t.Fatal(err)
	}
	for _, price := range []int{100, 1500, 2000, 3000, 100, 1500, 2000, 3000} {
		count := 10
		if price == 100 {
			count = 1
		}
		assertRPCSuccess(t, post(t, s, "/api/lottery/draw", "synthetic-steam-paid-step-calibration", map[string]any{"masterLotteryId": 62008621, "rewardCount": count, "gemCost": price, "consumeType": 0}))
	}
	balance, err := s.gems.Get(ctx, uid)
	if err != nil || balance != (gem.Balance{Free: 170, Paid: 6800}) {
		t.Fatal("current Steam master consumed the wrong funding or price", balance, err)
	}
}
