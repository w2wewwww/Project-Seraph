package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"lilypad/internal/gem"
	"lilypad/internal/store"
)

type paidCorrectionRecorder struct {
	store.Store
	calls          int
	uid, lotteryID int64
	refs           []store.LotteryPaymentReference
}

func (s *paidCorrectionRecorder) CorrectLotteryPaidPayments(_ context.Context, uid, lotteryID int64, refs []store.LotteryPaymentReference) (store.LotteryPaidCorrection, error) {
	s.calls++
	s.uid, s.lotteryID, s.refs = uid, lotteryID, refs
	return store.LotteryPaidCorrection{Corrected: refs, FreeRestored: 100, PaidCharged: 100, Balance: gem.Balance{Free: 100, Paid: 400}}, nil
}

func TestAdminPaidLotteryRepairRequiresAuthorizationAndPaidMaster(t *testing.T) {
	s, pg, _, uid := newIntegrityServer(t)
	recorder := &paidCorrectionRecorder{Store: pg}
	s.store = recorder
	s.adminToken = "synthetic-paid-admin"
	refs := []store.LotteryPaymentReference{{JournalID: 41, HistoryTransactionID: 61}}
	body, err := json.Marshal(map[string]any{"userId": uid, "masterLotteryId": 100, "payments": refs})
	if err != nil {
		t.Fatal(err)
	}
	request := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/admin/lottery/repair-paid-payment", bytes.NewReader(body))
		req.Header.Set("X-Admin-Token", token)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		return rec
	}
	if rec := request(""); rec.Code != http.StatusUnauthorized || recorder.calls != 0 {
		t.Fatal("unauthenticated paid correction reached the store", rec.Code, recorder.calls)
	}
	if rec := request("synthetic-paid-admin"); rec.Code != http.StatusBadRequest || recorder.calls != 0 {
		t.Fatal("ordinary lottery was accepted for paid correction", rec.Code, recorder.calls)
	}
	file, _ := s.master.File("MasterLottery")
	file.Items[0]["consumeType"] = 1
	rec := request("synthetic-paid-admin")
	var result struct {
		OK     bool                        `json:"ok"`
		Result store.LotteryPaidCorrection `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK || !result.OK || result.Result.FreeRestored != 100 || result.Result.PaidCharged != 100 || recorder.calls != 1 || recorder.uid != uid || recorder.lotteryID != 100 || !reflect.DeepEqual(recorder.refs, refs) {
		t.Fatal("authorized correction lost its evidence or result", rec.Code, result, recorder, err)
	}
}
