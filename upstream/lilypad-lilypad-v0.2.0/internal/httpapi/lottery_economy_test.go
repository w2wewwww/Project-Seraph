package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"sync"
	"testing"

	"lilypad/internal/gem"
	"lilypad/internal/store"
)

func lotteryEconomyFixture(defs map[string][]map[string]any) {
	defs["MasterLottery"] = []map[string]any{
		{"id": 100, "masterLotteryRateGroupId": 200, "rewardCount": 1, "gemCost": 300, "consumeType": 0, "masterLotteryShopId": 10, "canIncreasingLotteryGauge": true},
		{"id": 101, "masterLotteryRateGroupId": 200, "rewardCount": 1, "gemCost": 100, "consumeType": 1, "masterLotteryShopId": 11, "canIncreasingLotteryGauge": false},
		{"id": 102, "masterLotteryRateGroupId": 200, "rewardCount": 1, "gemCost": 0, "consumeType": 0, "masterLotteryShopId": 11, "canIncreasingLotteryGauge": false},
		{"id": 103, "masterLotteryRateGroupId": 200, "rewardCount": 10, "gemCost": 3000, "consumeType": 3, "masterLotteryShopId": 10, "canIncreasingLotteryGauge": true},
	}
	defs["MasterLotteryShop"] = []map[string]any{
		{"id": 10, "masterShopId": 20, "releaseLabel": "release.synthetic", "masterLotteryGaugeLabel": "gauge.synthetic"},
		{"id": 11, "masterShopId": 0, "releaseLabel": "release.synthetic", "masterLotteryGaugeLabel": "gauge.synthetic"},
	}
	defs["MasterShop"] = []map[string]any{{"id": 20, "consumeMasterItemLabel": "Lottery_Point_Synthetic"}}
	defs["MasterItem"] = append(defs["MasterItem"], map[string]any{"id": 701, "label": "Lottery_Point_Synthetic", "exchangeReleaseLabel": "release.synthetic"})
	defs["MasterItem"] = append(defs["MasterItem"], map[string]any{"id": 702, "label": "piece.synthetic"})
	defs["MasterCard"] = []map[string]any{{"id": 1001, "label": "card.synthetic", "masterItemLabel": "piece.synthetic"}}
	defs["MasterLotteryGauge"] = []map[string]any{{"id": 800, "label": "gauge.synthetic", "upperLimit": 200, "amountPerDraw": 2}}
}

func TestLotteryPaidDebitRetryAndIndependentPointGaugeRules(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, lotteryEconomyFixture)
	ctx := context.Background()
	if _, err := pg.Set(ctx, uid, gem.Balance{Free: 4000, Paid: 1000}); err != nil {
		t.Fatal(err)
	}
	token := testSessionToken(xuid + "funded")
	if err := pg.BeginSession(ctx, uid, token, 1000); err != nil {
		t.Fatal(err)
	}
	req := map[string]any{"masterLotteryId": 101, "rewardCount": 1, "consumeType": 0, "gemCost": 100}
	_, first := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, req)
	_, retry := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, req)
	assertRPCSuccess(t, first)
	assertRPCSuccess(t, retry)
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(retry)
	if string(a) != string(b) {
		t.Fatal("retry changed settled draw response")
	}
	_, free := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1002, map[string]any{"masterLotteryId": 102, "rewardCount": 1, "gemCost": 0})
	assertRPCSuccess(t, free)
	tables, err := pg.GetTables(ctx, uid, []string{"user_item", "user_lottery_gauge"})
	if err != nil || itemCount(tables["user_item"], 701) != 0 || len(tables["user_lottery_gauge"]) != 0 {
		t.Fatal("paid/free alternatives changed points or gauge", tables, err)
	}
	_, ordinary := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1003, map[string]any{"masterLotteryId": 103, "rewardCount": 10, "gemCost": 3000})
	assertRPCSuccess(t, ordinary)
	balance, err := pg.Get(ctx, uid)
	if err != nil || balance != (gem.Balance{Free: 1000, Paid: 900}) {
		t.Fatal("paid-only or ordinary debit split wrong", balance, err)
	}
	tables, err = pg.GetTables(ctx, uid, []string{"user_item", "user_lottery_gauge"})
	if err != nil || itemCount(tables["user_item"], 701) != 10 || len(tables["user_lottery_gauge"]) != 1 || asInt(tables["user_lottery_gauge"][0]["_progress"]) != 20 {
		t.Fatal("ordinary ten-pull point/gauge delta wrong", tables, err)
	}
	assertQuartzHistory(t, pg, uid, []gem.Transaction{
		{Type: gem.TransactionConsume, Free: -3000, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 103}},
		{Type: gem.TransactionConsume, Paid: -100, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 101}},
	})
}

func TestLotteryPaidInsufficiencyAndRewardFailureRollback(t *testing.T) {
	for _, rewardFailure := range []bool{false, true} {
		s, pg, xuid, uid := newIntegrityServerWithMaster(t, lotteryEconomyFixture)
		ctx := context.Background()
		if rewardFailure {
			if err := pg.ImportTables(ctx, uid, map[string][]store.Row{"user_item": {{"_id": 701, "_num": math.MaxInt64}}}); err != nil {
				t.Fatal(err)
			}
		}
		paid := int64(99)
		if rewardFailure {
			paid = 1000
		}
		if _, err := pg.Set(ctx, uid, gem.Balance{Free: 10000, Paid: paid}); err != nil {
			t.Fatal(err)
		}
		before, err := pg.ExportSnapshot(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		id, cost := 101, 100
		if rewardFailure {
			id, cost = 100, 300
		}
		out := post(t, s, "/api/lottery/draw", xuid, map[string]any{"masterLotteryId": id, "rewardCount": 1, "gemCost": cost})
		if asInt(out["code"]) == 0 {
			t.Fatal("invalid draw settled", out)
		}
		after, err := pg.ExportSnapshot(ctx, uid)
		if err != nil || !reflect.DeepEqual(before.Tables, after.Tables) || before.Balance != after.Balance {
			t.Fatal("rejected draw changed wallet, cards, counters, points or gauge", err)
		}
		assertQuartzHistory(t, pg, uid, nil)
	}
}

func paidStepFixture(defs map[string][]map[string]any) {
	lotteryEconomyFixture(defs)
	defs["MasterLotteryStep"] = []map[string]any{
		{"id": 1, "masterLotteryId": 101, "step": 1, "masterLotteryRateGroupId": 200, "gemCost": 100, "rewardCount": 1},
		{"id": 2, "masterLotteryId": 101, "step": 2, "masterLotteryRateGroupId": 200, "gemCost": 1500, "rewardCount": 10},
		{"id": 3, "masterLotteryId": 101, "step": 3, "masterLotteryRateGroupId": 200, "gemCost": 2000, "rewardCount": 10},
	}
}

func TestLotteryPaidStepCostRetryAndInsufficientNextStep(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, paidStepFixture)
	ctx := context.Background()
	if _, err := pg.Set(ctx, uid, gem.Balance{Free: 10000, Paid: 2200}); err != nil {
		t.Fatal(err)
	}
	token := testSessionToken(xuid + "paid-steps")
	if err := pg.BeginSession(ctx, uid, token, 1000); err != nil {
		t.Fatal(err)
	}
	_, wrongCount := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, map[string]any{"masterLotteryId": 101, "rewardCount": 10, "gemCost": 100})
	if asInt(wrongCount["code"]) == 0 {
		t.Fatal("step one accepted ten rewards for a one-reward price")
	}
	_, first := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1002, map[string]any{"masterLotteryId": 101, "rewardCount": 1, "gemCost": 100})
	assertRPCSuccess(t, first)
	secondRequest := map[string]any{"masterLotteryId": 101, "rewardCount": 10, "gemCost": 100, "consumeType": 0}
	_, second := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1003, secondRequest)
	assertRPCSuccess(t, second)
	_, retry := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1003, secondRequest)
	assertRPCSuccess(t, retry)
	a, _ := json.Marshal(second)
	b, _ := json.Marshal(retry)
	if string(a) != string(b) {
		t.Fatal("step retry advanced the price/rewards again")
	}
	before, err := pg.ExportSnapshot(ctx, uid)
	if err != nil || before.Balance != (gem.Balance{Free: 10000, Paid: 600}) || asInt(before.Tables["user_lottery"][0]["_step"]) != 2 || asInt(before.Tables["user_lottery"][0]["_issueRewardCount"]) != 11 {
		t.Fatal("step two retained step one's cost or lost reward counts", before.Balance, err)
	}
	_, insufficient := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1004, secondRequest)
	if asInt(insufficient["code"]) == 0 {
		t.Fatal("step three used free quartz to cover insufficient paid quartz")
	}
	after, err := pg.ExportSnapshot(ctx, uid)
	if err != nil || before.Balance != after.Balance || !reflect.DeepEqual(before.Tables, after.Tables) {
		t.Fatal("insufficient step changed settled state", err)
	}
	assertQuartzHistory(t, pg, uid, []gem.Transaction{
		{Type: gem.TransactionConsume, Paid: -1500, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 101}},
		{Type: gem.TransactionConsume, Paid: -100, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 101}},
	})
}

func TestLotteryConcurrentStepsResolvePricesInsidePlayerTransaction(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, func(defs map[string][]map[string]any) {
		paidStepFixture(defs)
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
	outputs := make(chan map[string]any, 2)
	for _, msgid := range []int64{1001, 1002} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, out := postWithSession(t, s, "/api/lottery/draw", xuid, token, msgid, map[string]any{"masterLotteryId": 101, "rewardCount": 1, "gemCost": 100})
			outputs <- out
		}()
	}
	wg.Wait()
	close(outputs)
	for out := range outputs {
		assertRPCSuccess(t, out)
	}
	snapshot, err := pg.ExportSnapshot(ctx, uid)
	if err != nil || snapshot.Balance != (gem.Balance{Free: 10000, Paid: 400}) || asInt(snapshot.Tables["user_lottery"][0]["_step"]) != 2 {
		t.Fatal("concurrent requests reused the cheaper step price", snapshot.Balance, err)
	}
	assertQuartzHistory(t, pg, uid, []gem.Transaction{
		{Type: gem.TransactionConsume, Paid: -1500, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 101}},
		{Type: gem.TransactionConsume, Paid: -100, Reason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 101}},
	})
}
