package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// Drawing a gauge-enabled lottery (MasterLotteryShop.masterLotteryGaugeLabel
// non-empty) must bump user_lottery_gauge in the draw response: the client
// derives the post-draw gauge state from that table, and a missing update
// leaves the result screen waiting forever (silent freeze observed on 6.12.0).
func TestLotteryDrawBumpsLotteryGauge(t *testing.T) {
	s := newEconomyServer(t)
	const lotteryID = 62008301 // ハロウィン ピックアップガチャ 1回, gauge lotteryGauge_1611
	if _, ok := s.master.Lottery(lotteryID); !ok {
		t.Skip("lottery 62008301 not in master data")
	}
	shopID, ok := s.master.LotteryShopID(lotteryID)
	if !ok {
		t.Fatal("lottery has no shop")
	}
	g, ok := s.master.GaugeForShop(shopID)
	if !ok {
		t.Skip("shop has no gauge in master data")
	}
	xuid := fmt.Sprintf("gacha-gauge-%d", time.Now().UnixNano())
	userID, ok := s.resolvePlayer(context.Background(), xuid)
	if !ok {
		t.Fatal("resolve player failed")
	}
	if _, err := s.gems.Add(context.Background(), userID, 1000); err != nil {
		t.Fatal(err)
	}

	for want := int64(1); want <= 2; want++ {
		out := post(t, s, "/api/lottery/draw", xuid, map[string]any{
			"hdr": "", "masterLotteryId": lotteryID, "rewardCount": 1,
			"consumeType": 0, "gemCost": 300,
		})
		if out["code"].(json.Number).String() != "0" {
			t.Fatalf("draw failed: %v", out)
		}
		put := out["tables"].(map[string]any)["putItems"].(map[string]any)
		gauges, _ := put["user_lottery_gauge"].([]any)
		if len(gauges) == 0 {
			t.Fatalf("draw response missing user_lottery_gauge putItems (want progress %d)", want)
		}
		row := gauges[0].(map[string]any)
		if got := row["_masterLotteryGaugeId"].(json.Number); got.String() != fmt.Sprint(g.GaugeID) {
			t.Fatalf("gauge id = %v, want %d", got, g.GaugeID)
		}
		if got := row["_progress"].(json.Number); got.String() != fmt.Sprint(want) {
			t.Fatalf("gauge progress = %v, want %d", got, want)
		}
	}
}

// A 10-pull must advance the gauge by amountPerDraw × 10 (master says
// amountPerDraw=1 for every gauge → +10), not +1 per draw action.
func TestLotteryDrawTenPullBumpsGaugePerPull(t *testing.T) {
	s := newEconomyServer(t)
	const lotteryID = 62008301
	if _, ok := s.master.Lottery(lotteryID); !ok {
		t.Skip("lottery 62008301 not in master data")
	}
	shopID, ok := s.master.LotteryShopID(lotteryID)
	if !ok {
		t.Fatal("lottery has no shop")
	}
	g, ok := s.master.GaugeForShop(shopID)
	if !ok {
		t.Skip("shop has no gauge in master data")
	}
	xuid := fmt.Sprintf("gacha-gauge10-%d", time.Now().UnixNano())
	userID, ok := s.resolvePlayer(context.Background(), xuid)
	if !ok {
		t.Fatal("resolve player failed")
	}
	if _, err := s.gems.Add(context.Background(), userID, 5000); err != nil {
		t.Fatal(err)
	}
	out := post(t, s, "/api/lottery/draw", xuid, map[string]any{
		"hdr": "", "masterLotteryId": lotteryID, "rewardCount": 10,
		"consumeType": 0, "gemCost": 3000,
	})
	if out["code"].(json.Number).String() != "0" {
		t.Fatalf("draw failed: %v", out)
	}
	put := out["tables"].(map[string]any)["putItems"].(map[string]any)
	gauges, _ := put["user_lottery_gauge"].([]any)
	if len(gauges) == 0 {
		t.Fatal("draw response missing user_lottery_gauge putItems")
	}
	row := gauges[0].(map[string]any)
	want := g.AmountPerDraw * 10
	if got := row["_progress"].(json.Number); got.String() != fmt.Sprint(want) {
		t.Fatalf("10-pull gauge progress = %v, want %d (amountPerDraw=%d x 10)", got, want, g.AmountPerDraw)
	}
}

// Crossing a MasterLotteryGaugeReward threshold must pay that threshold's
// reward in the same draw response and record its id in the gauge row's
// _receivedLotteryGaugeRewardIdList: the official client ships the list but
// has no gauge-reward receive RPC, so the server settles on crossing.
func TestLotteryDrawGrantsGaugeThresholdRewards(t *testing.T) {
	s := newEconomyServer(t)
	const lotteryID = 62008301 // gauge lotteryGauge_1611: thresholds 20/50/100/…
	if _, ok := s.master.Lottery(lotteryID); !ok {
		t.Skip("lottery 62008301 not in master data")
	}
	shopID, ok := s.master.LotteryShopID(lotteryID)
	if !ok {
		t.Fatal("lottery has no shop")
	}
	g, ok := s.master.GaugeForShop(shopID)
	if !ok {
		t.Skip("shop has no gauge in master data")
	}
	thresholds := s.master.GaugeRewards(g.RewardGroup)
	if len(thresholds) == 0 {
		t.Skip("gauge has no reward thresholds in master data")
	}
	if thresholds[0].Progress <= g.AmountPerDraw*10 {
		t.Skipf("first threshold %d already crossed by one 10-pull", thresholds[0].Progress)
	}
	xuid := fmt.Sprintf("gacha-gaugeward-%d", time.Now().UnixNano())
	userID, ok := s.resolvePlayer(context.Background(), xuid)
	if !ok {
		t.Fatal("resolve player failed")
	}
	if _, err := s.gems.Add(context.Background(), userID, 30000); err != nil {
		t.Fatal(err)
	}
	draw := func() map[string]any {
		out := post(t, s, "/api/lottery/draw", xuid, map[string]any{
			"hdr": "", "masterLotteryId": lotteryID, "rewardCount": 10,
			"consumeType": 0, "gemCost": 3000,
		})
		if out["code"].(json.Number).String() != "0" {
			t.Fatalf("draw failed: %v", out)
		}
		return out["tables"].(map[string]any)["putItems"].(map[string]any)
	}
	var progress int64
	var received []any
	for i := 0; i < 6; i++ {
		put := draw()
		gaugeList, _ := put["user_lottery_gauge"].([]any)
		if len(gaugeList) == 0 {
			t.Fatal("draw response missing user_lottery_gauge putItems")
		}
		row := gaugeList[0].(map[string]any)
		progress = asInt(row["_progress"])
		received, _ = row["_receivedLotteryGaugeRewardIdList"].([]any)
		if progress >= thresholds[0].Progress {
			// The crossing draw must carry the payout itself.
			set := settleGaugeThresholds(s.master, g.RewardGroup, map[int64]bool{}, progress)
			if len(set.items) == 0 && len(set.currencies) == 0 && len(set.termStock) == 0 {
				t.Fatalf("threshold %d reward group resolves to no grantable rows: %+v", thresholds[0].ID, set)
			}
			items, _ := put["user_item"].([]any)
			itemNum := map[int64]int64{}
			for _, r := range items {
				m := r.(map[string]any)
				itemNum[asInt(m["_id"])] = asInt(m["_num"])
			}
			for id, amt := range set.items {
				if itemNum[id] < amt {
					t.Fatalf("gauge reward item %d: response _num %d < granted %d (put user_item %v)", id, itemNum[id], amt, items)
				}
			}
			curs, _ := put["user_currency"].([]any)
			curNum := map[int64]int64{}
			for _, r := range curs {
				m := r.(map[string]any)
				curNum[asInt(m["_id"])] = asInt(m["_num"])
			}
			for id, amt := range set.currencies {
				if curNum[id] < amt {
					t.Fatalf("gauge reward currency %d: response _num %d < granted %d", id, curNum[id], amt)
				}
			}
			if len(set.termStock) > 0 {
				terms, _ := put["user_term_stock_item"].([]any)
				if len(terms) < len(set.termStock) {
					t.Fatalf("gauge reward term-stock: response has %d rows, want at least %d", len(terms), len(set.termStock))
				}
			}
			break
		}
	}
	if progress < thresholds[0].Progress {
		t.Fatalf("progress stuck at %d after 6 ten-pulls (first threshold %d)", progress, thresholds[0].Progress)
	}
	want := map[int64]bool{}
	for _, th := range thresholds {
		if th.Progress <= progress {
			want[th.ID] = true
		}
	}
	if len(received) != len(want) {
		t.Fatalf("receivedList = %v, want exactly the %d crossed thresholds", received, len(want))
	}
	for _, v := range received {
		if !want[asInt(v)] {
			t.Fatalf("unexpected id %v in receivedList %v", v, received)
		}
	}
}
