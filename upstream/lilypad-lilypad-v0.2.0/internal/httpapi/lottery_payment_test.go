package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/store"
	"lilypad/internal/store/postgres"
)

func newLotteryPaymentServer(t *testing.T, balance gem.Balance, tickets int64) (*Server, *postgres.Store, string, int64, string) {
	t.Helper()
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, func(defs map[string][]map[string]any) {
		defs["MasterItem"] = append(defs["MasterItem"], map[string]any{"id": 701, "label": "synthetic.draw.ticket"})
		row := defs["MasterLottery"][0]
		row["consumeType"], row["consumeItemId"], row["ticketCost"], row["gemCost"] = 3, 701, 1, 300
	})
	ctx := context.Background()
	if _, err := pg.ApplyDeltas(ctx, uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{
		"user_item":            {{"_id": 701, "_num": tickets, "_totalNum": tickets, "_reservedNum": 0, "_extra": "preserved"}},
		"user_term_stock_item": {{"_uid": "stock", "_value": 2, "_extra": "preserved"}},
	}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Set(ctx, uid, balance); err != nil {
		t.Fatal(err)
	}
	token := testSessionToken(xuid + "payment")
	if err := pg.BeginSession(ctx, uid, token, 1000); err != nil {
		t.Fatal(err)
	}
	return s, pg, xuid, uid, token
}

func TestLotteryTicketPaymentIgnoresQuotedGemCost(t *testing.T) {
	for _, tc := range []struct {
		name    string
		balance gem.Balance
	}{{"funded", gem.Balance{Free: 500, Paid: 2000}}, {"empty", gem.Balance{}}} {
		t.Run(tc.name, func(t *testing.T) {
			balance := tc.balance
			s, pg, xuid, uid, token := newLotteryPaymentServer(t, balance, 3)
			ctx := context.Background()
			body := map[string]any{"masterLotteryId": 100, "rewardCount": 1, "consumeType": 2, "ticketCost": 1, "gemCost": 300}
			_, first := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, body)
			assertRPCSuccess(t, first)
			got, err := pg.Get(ctx, uid)
			if err != nil || got != balance {
				t.Fatalf("ticket payment also charged the quoted gem price: before=%+v after=%+v error=%v", balance, got, err)
			}
			_, retry := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, body)
			assertRPCSuccess(t, retry)
			if !reflect.DeepEqual(first, retry) {
				t.Fatal("ticket-payment retry changed the committed response")
			}
			if got, err := pg.Get(ctx, uid); err != nil || got != balance {
				t.Fatal("retry changed the wallet", got, err)
			}
			journal, _, err := pg.History(ctx, uid, 0, 20)
			if err != nil || len(journal) != 0 {
				t.Fatal("ticket payment created quartz history", journal, err)
			}
			rows, err := pg.GetTables(ctx, uid, []string{"user_item", "user_lottery", "user_card"})
			if err != nil || itemCount(rows["user_item"], 701) != 2 || len(rows["user_card"]) != 1 || len(rows["user_lottery"]) != 1 || asInt(rows["user_lottery"][0]["_drawCount"]) != 1 {
				t.Fatal("ticket was consumed more than once", rows, err)
			}
			for _, row := range rows["user_item"] {
				if asInt(row["_id"]) == 701 && row["_extra"] != "preserved" {
					t.Fatal("ticket payment dropped an existing item field")
				}
			}
		})
	}
}

func TestLotteryGemPaymentIgnoresEchoedTicketCost(t *testing.T) {
	for _, consumeType := range []int{0, 1} {
		name := "legacy"
		if consumeType == 1 {
			name = "explicit"
		}
		t.Run(name, func(t *testing.T) {
			s, pg, xuid, uid, token := newLotteryPaymentServer(t, gem.Balance{Free: 170, Paid: 500}, 3)
			body := map[string]any{"masterLotteryId": 100, "rewardCount": 1, "consumeType": consumeType, "ticketCost": 1, "gemCost": 300}
			_, first := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, body)
			assertRPCSuccess(t, first)
			_, retry := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, body)
			assertRPCSuccess(t, retry)
			if !reflect.DeepEqual(first, retry) {
				t.Fatal("gem-payment retry changed its response")
			}
			balance, err := pg.Get(context.Background(), uid)
			if err != nil || balance != (gem.Balance{Paid: 370}) {
				t.Fatal("gem choice was not charged exactly once", balance, err)
			}
			rows, err := pg.GetTables(context.Background(), uid, []string{"user_item"})
			if err != nil || itemCount(rows["user_item"], 701) != 3 {
				t.Fatal("gem choice also consumed tickets", rows, err)
			}
			journal, _, err := pg.History(context.Background(), uid, 0, 20)
			if err != nil || len(journal) != 1 || journal[0].Free != -170 || journal[0].Paid != -130 {
				t.Fatal("gem debit funding or retry journal changed", journal, err)
			}
		})
	}
}

func TestLotteryTermStockPaymentIgnoresQuotedGemCost(t *testing.T) {
	s, pg, xuid, uid, token := newLotteryPaymentServer(t, gem.Balance{}, 3)
	body := map[string]any{"masterLotteryId": 100, "rewardCount": 1, "consumeType": 3, "ticketCost": 1, "gemCost": 300, "termStockItemCost": 1, "termStockItemUids": []string{"stock"}}
	_, first := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, body)
	assertRPCSuccess(t, first)
	_, retry := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, body)
	assertRPCSuccess(t, retry)
	if !reflect.DeepEqual(first, retry) {
		t.Fatal("term-stock retry changed its response")
	}
	snapshot, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil || snapshot.Balance != (gem.Balance{}) || itemCount(snapshot.Tables["user_item"], 701) != 3 || len(snapshot.Tables["user_card"]) != 1 {
		t.Fatal("term-stock choice charged another resource or lost its reward", snapshot, err)
	}
	rows := snapshot.Tables["user_term_stock_item"]
	if len(rows) != 1 || asInt(rows[0]["_value"]) != 1 || rows[0]["_extra"] != "preserved" {
		t.Fatal("term-stock was not spent exactly once", rows)
	}
}

func TestLotteryInvalidPaymentsRollbackAllState(t *testing.T) {
	for _, tc := range []struct {
		name          string
		tickets       int64
		lotteryID     int
		consumeType   int
		ticketCost    int
		termStockCost int
		uids          []string
	}{
		{"missing_ticket", 0, 100, 2, 1, 0, nil},
		{"insufficient_ticket", 1, 100, 2, 2, 0, nil},
		{"zero_ticket_cost", 1, 100, 2, 0, 0, nil},
		{"ambiguous_payment", 1, 100, 2, 1, 1, []string{"stock"}},
		{"unknown_ticket", 1, 999, 2, 1, 0, nil},
		{"insufficient_stock", 1, 100, 3, 1, 3, []string{"stock"}},
		{"missing_stock_ids", 1, 100, 3, 1, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, pg, xuid, uid, token := newLotteryPaymentServer(t, gem.Balance{Free: 500, Paid: 2000}, tc.tickets)
			before, err := pg.ExportSnapshot(context.Background(), uid)
			if err != nil {
				t.Fatal(err)
			}
			body := map[string]any{"masterLotteryId": tc.lotteryID, "rewardCount": 1, "consumeType": tc.consumeType, "ticketCost": tc.ticketCost, "gemCost": 300, "termStockItemCost": tc.termStockCost, "termStockItemUids": tc.uids}
			_, out := postWithSession(t, s, "/api/lottery/draw", xuid, token, 1001, body)
			if out == nil || asInt(out["code"]) == 0 {
				t.Fatal("invalid payment was accepted", out)
			}
			after, err := pg.ExportSnapshot(context.Background(), uid)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("rejected payment changed wallet, inventory or draw results", before, after, err)
			}
		})
	}
}

func TestLotteryConcurrentTicketPaymentCannotOverspend(t *testing.T) {
	s, pg, xuid, uid, token := newLotteryPaymentServer(t, gem.Balance{Free: 500, Paid: 2000}, 1)
	body := map[string]any{"masterLotteryId": 100, "rewardCount": 1, "consumeType": 2, "ticketCost": 1, "gemCost": 300}
	type response struct {
		msgid int64
		out   map[string]any
	}
	responses := make(chan response, 2)
	start := make(chan struct{})
	for _, msgid := range []int64{1001, 1002} {
		go func() {
			<-start
			_, out := postWithSession(t, s, "/api/lottery/draw", xuid, token, msgid, body)
			responses <- response{msgid, out}
		}()
	}
	close(start)
	succeeded := 0
	var winner response
	for range 2 {
		r := <-responses
		if r.out == nil {
			t.Fatal("concurrent draw failed to return a response")
		}
		if asInt(r.out["code"]) == 0 {
			succeeded++
			winner = r
		}
	}
	if succeeded != 1 {
		t.Fatal("one ticket funded multiple draws", succeeded)
	}
	_, retry := postWithSession(t, s, "/api/lottery/draw", xuid, token, winner.msgid, body)
	if !reflect.DeepEqual(winner.out, retry) {
		t.Fatal("concurrent winner lost its receipt")
	}
	snapshot, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil || snapshot.Balance != (gem.Balance{Free: 500, Paid: 2000}) || itemCount(snapshot.Tables["user_item"], 701) != 0 || len(snapshot.Tables["user_card"]) != 1 || len(snapshot.Tables["user_lottery"]) != 1 || asInt(snapshot.Tables["user_lottery"][0]["_drawCount"]) != 1 {
		t.Fatal("concurrent payment did not settle exactly once", snapshot, err)
	}
}

type lotteryPaymentRepairRecorder struct {
	store.Store
	calls                                int
	uid, lotteryID, ticketID, ticketCost int64
	refs                                 []store.LotteryPaymentReference
}

func (s *lotteryPaymentRepairRecorder) RefundLotteryTicketPayments(_ context.Context, uid, lotteryID, ticketID, ticketCost int64, refs []store.LotteryPaymentReference) (store.LotteryPaymentRefund, error) {
	s.calls++
	s.uid, s.lotteryID, s.ticketID, s.ticketCost, s.refs = uid, lotteryID, ticketID, ticketCost, refs
	return store.LotteryPaymentRefund{Refunded: refs, FreeCredited: 17, PaidCredited: 83, Balance: gem.Balance{Free: 17, Paid: 500}}, nil
}

func TestAdminLotteryPaymentRepairAuthorizationAndMaster(t *testing.T) {
	s, pg, _, uid, _ := newLotteryPaymentServer(t, gem.Balance{}, 0)
	recorder := &lotteryPaymentRepairRecorder{Store: pg}
	s.store = recorder
	refs := []store.LotteryPaymentReference{{JournalID: 41, HistoryTransactionID: 61}}
	body, err := json.Marshal(map[string]any{"userId": uid, "masterLotteryId": 100, "payments": refs})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, configuredToken, requestToken string
		body                                []byte
		status                              int
	}{
		{"disabled", "", "synthetic-admin", body, http.StatusForbidden},
		{"missing_token", "synthetic-admin", "", body, http.StatusUnauthorized},
		{"wrong_token", "synthetic-admin", "other", body, http.StatusUnauthorized},
		{"missing_evidence", "synthetic-admin", "synthetic-admin", []byte(`{"userId":1,"masterLotteryId":100}`), http.StatusBadRequest},
		{"unknown_lottery", "synthetic-admin", "synthetic-admin", []byte(`{"userId":1,"masterLotteryId":999,"payments":[{"journalId":41,"historyTransactionId":61}]}`), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.adminToken = tc.configuredToken
			req := httptest.NewRequest(http.MethodPost, "/api/admin/lottery/repair-payment", bytes.NewReader(tc.body))
			req.Header.Set("X-Admin-Token", tc.requestToken)
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, req)
			if rec.Code != tc.status || recorder.calls != 0 {
				t.Fatal("unapproved repair reached the store", rec.Code, recorder.calls)
			}
		})
	}
	s.adminToken = "synthetic-admin"
	req := httptest.NewRequest(http.MethodPost, "/api/admin/lottery/repair-payment", bytes.NewReader(body))
	req.Header.Set("X-Admin-Token", "synthetic-admin")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var result struct {
		OK     bool                       `json:"ok"`
		Refund store.LotteryPaymentRefund `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK || !result.OK || result.Refund.FreeCredited != 17 || result.Refund.PaidCredited != 83 {
		t.Fatal("repair response lost the refund result", rec.Code, result, err)
	}
	if recorder.calls != 1 || recorder.uid != uid || recorder.lotteryID != 100 || recorder.ticketID != 701 || recorder.ticketCost != 1 || !reflect.DeepEqual(recorder.refs, refs) {
		t.Fatal("repair did not use master ticket data and explicit evidence", recorder)
	}
}
