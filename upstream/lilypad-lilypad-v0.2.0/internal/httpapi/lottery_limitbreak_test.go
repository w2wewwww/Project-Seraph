package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"lilypad/internal/codec"
	"lilypad/internal/gem"
	"lilypad/internal/sign"
	"lilypad/internal/store"
)

func lotteryLimitBreakMaster(defs map[string][]map[string]any) {
	defs["MasterLottery"] = []map[string]any{
		{"id": 100, "masterLotteryShopId": 500, "masterLotteryRateGroupId": 200, "rewardCount": 1, "gemCost": 300, "consumeType": 0},
		{"id": 101, "masterLotteryShopId": 500, "masterLotteryRateGroupId": 200, "rewardCount": 10, "gemCost": 300, "consumeType": 0},
		{"id": 102, "masterLotteryShopId": 501, "masterLotteryRateGroupId": 200, "rewardCount": 1, "gemCost": 300, "consumeType": 0},
		{"id": 103, "masterLotteryShopId": 502, "masterLotteryRateGroupId": 200, "rewardCount": 1, "consumeType": 2, "consumeItemId": 700, "ticketCost": 1},
	}
	defs["MasterLotteryShop"] = []map[string]any{
		{"id": 500, "masterLotteryFirstAcquiredLimitBreakGroupLabel": "bonus.pickup"},
		{"id": 501, "masterLotteryFirstAcquiredLimitBreakGroupLabel": "bonus.pickup"},
		{"id": 502, "masterLotteryFirstAcquiredLimitBreakGroupLabel": "bonus.pickup"},
	}
	defs["MasterLotteryStep"] = []map[string]any{{"id": 1, "masterLotteryId": 102, "step": 1, "masterLotteryRateGroupId": 200}}
	defs["MasterCard"] = []map[string]any{
		{"id": 1001, "label": "card.a", "masterItemLabel": "piece.a"},
		{"id": 1002, "label": "card.b", "masterItemLabel": "piece.b"},
		{"id": 1003, "label": "card.c", "masterItemLabel": "piece.c"},
	}
	defs["MasterItem"] = append(defs["MasterItem"], map[string]any{"id": 800, "label": "piece.a"}, map[string]any{"id": 801, "label": "piece.b"}, map[string]any{"id": 802, "label": "piece.c"})
	defs["MasterLotteryFirstAcquiredLimitBreak"] = []map[string]any{
		{"id": 1, "groupLabel": "bonus.pickup", "masterCardLabel": "card.a", "releaseLabel": "release.default"},
		{"id": 2, "groupLabel": "bonus.pickup", "masterCardLabel": "card.b", "releaseLabel": "release.default"},
	}
}

func lotteryLimitBreakRequest(lotteryID, count int64) map[string]any {
	return map[string]any{"masterLotteryId": lotteryID, "rewardCount": count, "gemCost": 300, "consumeType": 0}
}

func TestLotteryFirstAcquiredLimitBreakPersistsAcrossLinkedDrawTypes(t *testing.T) {
	for _, tc := range []struct {
		name string
		id   int64
		num  int64
	}{{"single", 100, 1}, {"multi", 101, 10}, {"step", 102, 1}, {"ticket", 103, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			s, pg, xuid, uid := newIntegrityServerWithMaster(t, lotteryLimitBreakMaster)
			otherCard := store.Row{"_masterCardId": 9001, "_limitBreakLevel": 4, "_exp": 987, "_future": 99}
			if err := pg.ImportSnapshot(context.Background(), uid, map[string][]store.Row{
				"user_card": {otherCard}, "user_item": {{"_id": 700, "_num": 2, "_totalNum": 2}},
			}, &gem.Balance{Free: 2000}); err != nil {
				t.Fatal(err)
			}
			body := lotteryLimitBreakRequest(tc.id, tc.num)
			wantFree, wantTickets := int64(1700), int64(2)
			if tc.name == "ticket" {
				body["gemCost"], body["consumeType"], body["ticketCost"] = 0, 2, 1
				wantFree, wantTickets = 2000, 1
			}
			out := post(t, s, "/api/lottery/draw", xuid, body)
			assertRPCSuccess(t, out)
			put := out["tables"].(map[string]any)["putItems"].(map[string]any)
			cards := put["user_card"].([]any)
			if len(cards) != 1 || asInt(cards[0].(map[string]any)["_limitBreakLevel"]) != 1 {
				t.Fatal("draw response omitted the first-acquisition bonus", cards)
			}
			pull := post(t, s, "/api/user/pull", xuid, map[string]any{"tables": []string{"user_card"}})
			assertRPCSuccess(t, pull)
			pulled := map[int64]map[string]any{}
			for _, value := range pull["tables"].(map[string]any)["user_card"].([]any) {
				row := value.(map[string]any)
				pulled[asInt(row["_masterCardId"])] = row
			}
			if asInt(pulled[1001]["_limitBreakLevel"]) != 1 || asInt(pulled[9001]["_future"]) != 99 || asInt(pulled[9001]["_limitBreakLevel"]) != 4 {
				t.Fatal("bonus did not persist or changed an unrelated card", pulled)
			}
			snapshot, err := pg.ExportSnapshot(context.Background(), uid)
			if err != nil {
				t.Fatal(err)
			}
			if snapshot.Balance.Free != wantFree || itemCount(snapshot.Tables["user_item"], 700) != wantTickets || itemCount(snapshot.Tables["user_item"], 800) != (tc.num-1)*10 {
				t.Fatal("bonus changed payment or duplicate fragments", snapshot)
			}
			row := snapshot.Tables["user_lottery"][0]
			if asInt(row["_drawCount"]) != 1 || asInt(row["_issueRewardCount"]) != tc.num || asInt(row["_step"]) != 1 {
				t.Fatal("bonus changed lottery counters", row)
			}
		})
	}
}

func TestLotteryFirstAcquiredLimitBreakRespectsTargetOwnershipAndPeriod(t *testing.T) {
	for _, kind := range []string{"second_target", "outside_list", "no_offer", "expired", "upcoming", "already_owned"} {
		t.Run(kind, func(t *testing.T) {
			cardID, wantLevel := int64(1001), int64(0)
			if kind == "second_target" {
				cardID, wantLevel = 1002, 1
			} else if kind == "outside_list" {
				cardID = 1003
			}
			s, pg, xuid, uid := newIntegrityServerWithMaster(t, func(defs map[string][]map[string]any) {
				lotteryLimitBreakMaster(defs)
				defs["MasterLotteryReward"][0]["rewardId"] = cardID
				if kind == "no_offer" {
					defs["MasterLotteryShop"][0]["masterLotteryFirstAcquiredLimitBreakGroupLabel"] = ""
				}
				if kind == "expired" || kind == "upcoming" {
					defs["MasterLotteryFirstAcquiredLimitBreak"][0]["releaseLabel"] = "release.bonus"
					release := map[string]any{"id": 10, "label": "release.bonus", "closeAt": "2000/01/01 00:00:00"}
					if kind == "upcoming" {
						release = map[string]any{"id": 10, "label": "release.bonus", "openAt": "2100/01/01 00:00:00"}
					}
					defs["MasterRelease"] = []map[string]any{release}
				}
			})
			tables := map[string][]store.Row{}
			if kind == "already_owned" {
				tables["user_card"] = []store.Row{{"_masterCardId": cardID, "_limitBreakLevel": 0, "_exp": 777, "_future": 99}}
			}
			if err := pg.ImportSnapshot(context.Background(), uid, tables, &gem.Balance{Free: 2000}); err != nil {
				t.Fatal(err)
			}
			assertRPCSuccess(t, post(t, s, "/api/lottery/draw", xuid, lotteryLimitBreakRequest(100, 1)))
			snapshot, err := pg.ExportSnapshot(context.Background(), uid)
			if err != nil {
				t.Fatal(err)
			}
			cards := snapshot.Tables["user_card"]
			if len(cards) != 1 || asInt(cards[0]["_masterCardId"]) != cardID || asInt(cards[0]["_limitBreakLevel"]) != wantLevel {
				t.Fatal("first-acquisition eligibility was incorrect", cards)
			}
			if kind == "already_owned" && (asInt(cards[0]["_exp"]) != 777 || asInt(cards[0]["_future"]) != 99 || itemCount(snapshot.Tables["user_item"], 800) != 10) {
				t.Fatal("existing card was changed instead of converted", snapshot)
			}
		})
	}
}

func TestLotteryFirstAcquiredLimitBreakFailureRollsBackEntireDraw(t *testing.T) {
	for _, kind := range []string{"missing_file", "missing_group", "missing_card", "missing_release", "insufficient_gems", "missing_conversion", "fragment_overflow"} {
		t.Run(kind, func(t *testing.T) {
			s, pg, xuid, uid := newIntegrityServerWithMaster(t, func(defs map[string][]map[string]any) {
				lotteryLimitBreakMaster(defs)
				switch kind {
				case "missing_file":
					delete(defs, "MasterLotteryFirstAcquiredLimitBreak")
				case "missing_group":
					defs["MasterLotteryShop"][0]["masterLotteryFirstAcquiredLimitBreakGroupLabel"] = "missing"
				case "missing_card":
					defs["MasterLotteryFirstAcquiredLimitBreak"][0]["masterCardLabel"] = "missing"
				case "missing_release":
					defs["MasterLotteryFirstAcquiredLimitBreak"][0]["releaseLabel"] = "missing"
				case "missing_conversion":
					delete(defs["MasterCard"][0], "masterItemLabel")
				}
			})
			tables := map[string][]store.Row{"user_card": {{"_masterCardId": 9001, "_limitBreakLevel": 4, "_future": 99}}}
			balance := gem.Balance{Free: 2000}
			if kind == "insufficient_gems" {
				balance.Free = 0
			}
			count := int64(1)
			if kind == "missing_conversion" || kind == "fragment_overflow" {
				count = 2
			}
			if kind == "fragment_overflow" {
				tables["user_item"] = []store.Row{{"_id": 800, "_num": int64(math.MaxInt64), "_totalNum": int64(math.MaxInt64)}}
			}
			if err := pg.ImportSnapshot(context.Background(), uid, tables, &balance); err != nil {
				t.Fatal(err)
			}
			before, err := pg.ExportSnapshot(context.Background(), uid)
			if err != nil {
				t.Fatal(err)
			}
			out := post(t, s, "/api/lottery/draw", xuid, lotteryLimitBreakRequest(100, count))
			if asInt(out["code"]) == 0 {
				t.Fatal("invalid bonus draw succeeded", out)
			}
			after, err := pg.ExportSnapshot(context.Background(), uid)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("failed bonus draw changed cards, results, counters, or wallet", err)
			}
		})
	}
}

func TestLotteryFirstAcquiredLimitBreakRetryRetainsOriginalResultAfterRestart(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, lotteryLimitBreakMaster)
	if _, err := pg.Set(context.Background(), uid, gem.Balance{Free: 2000}); err != nil {
		t.Fatal(err)
	}
	token := testSessionToken(xuid + "bonus")
	if err := pg.BeginSession(context.Background(), uid, token, 1000); err != nil {
		t.Fatal(err)
	}
	body := lotteryLimitBreakRequest(100, 1)
	_, first := postWithSession(t, s, "/api/lottery/draw", xuid, token, 12345, body)
	assertRPCSuccess(t, first)
	before, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	restarted := New(s.cfg, sign.NoopSigner{}, pg, pg, s.master, nil)
	_, retry := postWithSession(t, restarted, "/api/lottery/draw", xuid, token, 12345, body)
	assertRPCSuccess(t, retry)
	after, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil || !reflect.DeepEqual(first, retry) || !reflect.DeepEqual(before, after) {
		t.Fatal("retry changed the bonus, payment, or original response", err)
	}
	_, next := postWithSession(t, restarted, "/api/lottery/draw", xuid, token, 12346, body)
	assertRPCSuccess(t, next)
	after, err = pg.ExportSnapshot(context.Background(), uid)
	if err != nil || after.Balance.Free != 1400 || len(after.Tables["user_card"]) != 1 || asInt(after.Tables["user_card"][0]["_limitBreakLevel"]) != 1 || itemCount(after.Tables["user_item"], 800) != 10 {
		t.Fatal("later duplicate repeated the bonus or changed conversion", after, err)
	}
}

func TestLotteryFirstAcquiredLimitBreakConcurrentDraws(t *testing.T) {
	for _, sameOperation := range []bool{false, true} {
		t.Run(fmt.Sprintf("same_operation_%t", sameOperation), func(t *testing.T) {
			s, pg, xuid, uid := newIntegrityServerWithMaster(t, lotteryLimitBreakMaster)
			if _, err := pg.Set(context.Background(), uid, gem.Balance{Free: 2000}); err != nil {
				t.Fatal(err)
			}
			token := testSessionToken(xuid + "concurrent")
			if err := pg.BeginSession(context.Background(), uid, token, 1000); err != nil {
				t.Fatal(err)
			}
			wire, err := codec.Encode(lotteryLimitBreakRequest(100, 1))
			if err != nil {
				t.Fatal(err)
			}
			type response struct {
				status int
				out    map[string]any
				err    error
			}
			start := make(chan struct{})
			done := make(chan response, 2)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			for i := 0; i < 2; i++ {
				msgID := 12345 + i
				if sameOperation {
					msgID = 12345
				}
				go func() {
					<-start
					req := httptest.NewRequest(http.MethodPost, "/api/lottery/draw", bytes.NewReader(wire)).WithContext(ctx)
					req.Header.Set("x-player-id", xuid)
					req.Header.Set("x-lilypad-session", token)
					req.Header.Set("x-msgid", fmt.Sprint(msgID))
					rec := httptest.NewRecorder()
					s.ServeHTTP(rec, req)
					out, err := codec.Decode(rec.Body.Bytes())
					done <- response{rec.Code, out, err}
				}()
			}
			close(start)
			first, second := <-done, <-done
			for _, result := range []response{first, second} {
				if result.status != http.StatusOK || result.err != nil {
					t.Fatal("concurrent bonus draw failed", result)
				}
				assertRPCSuccess(t, result.out)
			}
			count := int64(2)
			if sameOperation {
				count = 1
				if !reflect.DeepEqual(first.out, second.out) {
					t.Fatal("concurrent retries returned different results")
				}
			}
			snapshot, err := pg.ExportSnapshot(context.Background(), uid)
			if err != nil || len(snapshot.Tables["user_card"]) != 1 || asInt(snapshot.Tables["user_card"][0]["_limitBreakLevel"]) != 1 || snapshot.Balance.Free != 2000-count*300 || itemCount(snapshot.Tables["user_item"], 800) != (count-1)*10 || len(snapshot.Tables["user_lottery"]) != 1 || asInt(snapshot.Tables["user_lottery"][0]["_drawCount"]) != count {
				t.Fatal("concurrent draw repeated a first-acquisition grant or lost payment", snapshot, err)
			}
		})
	}
}
