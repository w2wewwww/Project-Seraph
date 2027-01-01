package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/store"
	"lilypad/internal/store/postgres"
)

func recordMissedPackPurchases(t *testing.T, s *Server, pg *postgres.Store, uid int64) {
	t.Helper()
	for count := 1; count <= 2; count++ {
		if got, err := s.purchases.bump(uid, "4101"); err != nil || got != count {
			t.Fatal("synthetic purchase ledger", got, err)
		}
	}
	if _, err := pg.Set(context.Background(), uid, gem.Balance{Free: 123, Paid: 2007}); err != nil {
		t.Fatal(err)
	}
}

func repairPackItems(t *testing.T, s *Server, uid int64, numbers []int) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"productId": 4101, "userId": uid, "purchaseNumbers": numbers})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/shop-packs/repair-items", bytes.NewReader(body))
	req.Header.Set("X-Admin-Token", "synthetic-pack-admin")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var result map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return rec.Code, result
}

func TestPackItemRepairUsesPurchaseSequences(t *testing.T) {
	s, pg, uid := packPurchaseFixture(t)
	ctx := context.Background()
	recordMissedPackPurchases(t, s, pg, uid)
	unrelated := deltacomm.Row{"_giftId": int64(6001), "_rewardCategory": int64(1), "_itemId": int64(701),
		"_itemNum": int64(9), "_isReceived": false, "_meta": "retained"}
	if _, err := pg.ApplyDeltas(ctx, uid, deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{"user_server_gift": {unrelated}}}, nil); err != nil {
		t.Fatal(err)
	}
	before, err := pg.GetTables(ctx, uid, []string{"user_server_gift"})
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := os.ReadFile(s.purchases.path)
	if err != nil {
		t.Fatal(err)
	}
	status, result := repairPackItems(t, s, uid, []int{2, 1, 1})
	if status != http.StatusOK || result["ok"] != true || asInt(result["giftsMinted"]) != 4 {
		t.Fatalf("recorded purchases were not repaired: %d, %v", status, result)
	}
	rows, err := pg.GetTables(ctx, uid, []string{"user_server_gift"})
	if err != nil {
		t.Fatal(err)
	}
	var tickets, termTickets int64
	deletes := []deltacomm.Row{}
	for _, gift := range rows["user_server_gift"] {
		if asInt(gift["_giftId"]) == 6001 {
			if !reflect.DeepEqual(gift, before["user_server_gift"][0]) {
				t.Fatal("repair changed an unrelated gift")
			}
			continue
		}
		deletes = append(deletes, deltacomm.Row{"_giftId": gift["_giftId"]})
		switch asInt(gift["_rewardCategory"]) {
		case 1:
			tickets += asInt(gift["_itemNum"])
		case 12:
			termTickets += asInt(gift["_itemNum"])
		}
	}
	if len(rows["user_server_gift"]) != 5 || tickets != 4 || termTickets != 2 {
		t.Fatalf("repair quantities differ from the two pack purchases: %v", rows)
	}
	status, result = repairPackItems(t, s, uid, []int{1, 2})
	if status != http.StatusOK || asInt(result["giftsMinted"]) != 0 {
		t.Fatal("repair retry duplicated gifts", status, result)
	}
	if _, err := pg.ApplyDeltas(ctx, uid, deltacomm.Deltas{DeleteItems: map[string][]deltacomm.Row{"user_server_gift": deletes}}, nil); err != nil {
		t.Fatal(err)
	}
	status, result = repairPackItems(t, s, uid, []int{1, 2})
	if status != http.StatusOK || asInt(result["giftsMinted"]) != 0 {
		t.Fatal("inbox cleanup enabled another issuance", status, result)
	}
	status, _ = repairPackItems(t, s, uid, []int{3})
	if status != http.StatusBadRequest {
		t.Fatal("unrecorded purchase was accepted", status)
	}
	other, err := pg.GetOrCreate(ctx, fmt.Sprintf("synthetic-pack-other-%d", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	status, _ = repairPackItems(t, s, other.UserID, []int{1})
	if status != http.StatusBadRequest {
		t.Fatal("another account reused purchase counts", status)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/admin/shop-packs/repair-items", bytes.NewBufferString(`{}`))
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatal("repair accepted an unauthenticated request", rec.Code)
	}
	afterLedger, err := os.ReadFile(s.purchases.path)
	if err != nil || !bytes.Equal(ledger, afterLedger) {
		t.Fatal("repair changed the purchase ledger", err)
	}
	balance, err := pg.Get(ctx, uid)
	if err != nil || balance != (gem.Balance{Free: 123, Paid: 2007}) {
		t.Fatal("repair credited purchase quartz again", balance, err)
	}
}

func TestPackItemRepairConcurrentRetry(t *testing.T) {
	s, pg, uid := packPurchaseFixture(t)
	recordMissedPackPurchases(t, s, pg, uid)
	body, err := json.Marshal(map[string]any{"productId": 4101, "userId": uid, "purchaseNumbers": []int{1, 2}})
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan int64, 8)
	failures := make(chan string, 8)
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			req := httptest.NewRequest(http.MethodPost, "/api/admin/shop-packs/repair-items", bytes.NewReader(body))
			req.Header.Set("X-Admin-Token", "synthetic-pack-admin")
			rec := httptest.NewRecorder()
			s.ServeHTTP(rec, req)
			var result map[string]any
			err := json.Unmarshal(rec.Body.Bytes(), &result)
			if err != nil || rec.Code != http.StatusOK || result["ok"] != true {
				failures <- fmt.Sprintf("status=%d result=%v error=%v", rec.Code, result, err)
				return
			}
			results <- asInt(result["giftsMinted"])
		}()
	}
	workers.Wait()
	close(results)
	close(failures)
	for failure := range failures {
		t.Error(failure)
	}
	var total int64
	for n := range results {
		total += n
	}
	rows, err := pg.GetTables(context.Background(), uid, []string{"user_server_gift"})
	if err != nil || total != 4 || len(rows["user_server_gift"]) != 4 {
		t.Fatal("concurrent retries duplicated or lost rewards", total, rows, err)
	}
}

type failingPackGiftStore struct {
	*postgres.Store
	calls int
}

func (s *failingPackGiftStore) MintAdminGifts(ctx context.Context, uid, lifetime int64, gifts []store.RegistrationGift) (int, error) {
	n, err := s.Store.MintAdminGifts(ctx, uid, lifetime, gifts)
	s.calls++
	if err == nil && s.calls == 2 {
		return 0, errors.New("synthetic second purchase gift failure")
	}
	return n, err
}

func TestPackItemRepairRollsBackBatch(t *testing.T) {
	s, pg, uid := packPurchaseFixture(t)
	ctx := context.Background()
	recordMissedPackPurchases(t, s, pg, uid)
	before, err := pg.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	s.store = &failingPackGiftStore{Store: pg}
	status, result := repairPackItems(t, s, uid, []int{1, 2})
	if status != http.StatusInternalServerError || result["ok"] != false {
		t.Fatal("failed batch was accepted", status, result)
	}
	after, err := pg.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("failed repair partially changed save or wallet", err)
	}
	s.store = pg
	status, result = repairPackItems(t, s, uid, []int{1, 2})
	if status != http.StatusOK || asInt(result["giftsMinted"]) != 4 {
		t.Fatal("failed batch consumed the issuance keys", status, result)
	}
}
