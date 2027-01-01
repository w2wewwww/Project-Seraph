package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

type subscriptionTestStore struct {
	*fakeStore
	rows              []deltacomm.Row
	writes            int
	gifts             []store.RegistrationGift
	lifetime          int64
	registrationCalls int
	resolverID        int64
	resolverFound     bool
}

func (f *subscriptionTestStore) GetTables(_ context.Context, userID int64, tables []string) (map[string][]store.Row, error) {
	if userID != 1000000 || len(tables) != 1 || tables[0] != "user_subscription_second" {
		return nil, fmt.Errorf("unexpected subscription status read")
	}
	return map[string][]store.Row{"user_subscription_second": f.rows}, nil
}

func (f *subscriptionTestStore) NewestUserID(context.Context) (int64, bool) {
	return f.resolverID, f.resolverFound
}

func (f *subscriptionTestStore) MutateUnderLock(ctx context.Context, uid int64, tables []string, fn func(map[string][]deltacomm.Row) (deltacomm.Deltas, error)) (map[string]string, error) {
	if uid != 1000000 || len(tables) != 1 || tables[0] != "user_subscription_second" {
		return nil, fmt.Errorf("unexpected mutation target")
	}
	d, err := fn(map[string][]deltacomm.Row{"user_subscription_second": f.rows})
	if err != nil {
		return nil, err
	}
	for _, row := range d.PutItems["user_subscription_second"] {
		found := false
		for i, old := range f.rows {
			if old["_subscriptionLabel"] == row["_subscriptionLabel"] {
				f.rows[i] = row
				found = true
				break
			}
		}
		if !found {
			f.rows = append(f.rows, row)
		}
	}
	f.writes++
	raw, err := json.Marshal(f.rows)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &f.rows); err != nil {
		return nil, err
	}
	return map[string]string{}, nil
}

func (f *subscriptionTestStore) MintAdminGifts(ctx context.Context, uid, lifetime int64, gifts []store.RegistrationGift) (int, error) {
	f.gifts = append(f.gifts, gifts...)
	f.lifetime = lifetime
	return len(gifts), nil
}

func (f *subscriptionTestStore) MintRegistrationGifts(context.Context, int64, int64, []store.RegistrationGift) (int, error) {
	f.registrationCalls++
	return 0, fmt.Errorf("subscription gifts must not depend on account age")
}

func subscriptionTestMaster(t *testing.T) *master.Data {
	return writeMasterDefs(t, map[string][]map[string]any{
		"MasterSubscription": {
			{"id": 1, "label": "lite.old", "productId": "115094001", "subscriptionType": 1, "releaseLabel": "closed"},
			{"id": 2, "label": "lite.current", "title": "Lite plan", "price": 600, "productId": "115094001", "subscriptionType": 1, "rewardGroupLabel": "paid", "freeRewardGroupLabel": ""},
			{"id": 3, "label": "premium.current", "title": "Premium plan", "price": 1200, "productId": "115094002", "subscriptionType": 2, "rewardGroupLabel": "paid", "freeRewardGroupLabel": "trial"},
			{"id": 4, "label": "premium.future", "productId": "115094002", "subscriptionType": 2, "releaseLabel": "closed", "rewardGroupLabel": "wrong"},
		},
		"MasterReward": {
			{"id": 10, "groupLabel": "paid", "category": 1, "num": 4, "masterLabel": "ticket"},
			{"id": 11, "groupLabel": "trial", "category": 1, "num": 1, "masterLabel": "fragment"},
		},
		"MasterItem":   {{"id": 20, "label": "ticket"}, {"id": 21, "label": "fragment"}},
		"MasterReason": {{"id": 30, "label": defaultRegGiftReason}},
	})
}

func androidSubscriptionTestMaster(t *testing.T) *master.Data {
	t.Helper()
	return writeMasterDefs(t, map[string][]map[string]any{
		"MasterSubscription": {
			{"id": 150000001, "label": "subscription.lite.old", "productId": "com.heavenburnsred.subscription.lite1", "subscriptionType": 1, "releaseLabel": "closed", "rewardGroupLabel": "wrong"},
			{"id": 150000004, "label": "subscription.lite.current", "productId": "com.heavenburnsred.subscription.lite1", "subscriptionType": 1, "rewardGroupLabel": "paid"},
			{"id": 150000100, "label": "subscription.premium.old", "productId": "com.heavenburnsred.subscription.premium1", "subscriptionType": 2, "releaseLabel": "closed", "rewardGroupLabel": "wrong", "freeRewardGroupLabel": "wrong"},
			{"id": 150000103, "label": "subscription.premium.current", "productId": "com.heavenburnsred.subscription.premium1", "subscriptionType": 2, "rewardGroupLabel": "paid", "freeRewardGroupLabel": "trial"},
		},
		"MasterReward": {
			{"id": 10, "groupLabel": "paid", "category": 1, "num": 4, "masterLabel": "ticket"},
			{"id": 11, "groupLabel": "trial", "category": 1, "num": 1, "masterLabel": "fragment"},
		},
		"MasterItem":   {{"id": 20, "label": "ticket"}, {"id": 21, "label": "fragment"}},
		"MasterReason": {{"id": 30, "label": defaultRegGiftReason}},
	})
}

func settleSubscription(t *testing.T, s *Server, pid string, status int) map[string]any {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/admin/subscription/purchase", strings.NewReader(fmt.Sprintf(`{"productId":%q,"userId":1000000}`, pid)))
	r.Header.Set("X-Admin-Token", "test-only")
	w := httptest.NewRecorder()
	s.handleAdminSubscriptionPurchase(w, r)
	if w.Code != status {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSubscriptionMissionBonusRequiresActiveWindowAndPlan(t *testing.T) {
	now := int64(500)
	valid := deltacomm.Row{
		"_subscriptionLabel": "115094001", "_isEnabled": true,
		"_endTimestamp": int64(600), "_missionBonusStartTimestamp": int64(400),
		"_missionBonusEndTimestamp": int64(550),
	}
	if !subscriptionMissionBonus([]deltacomm.Row{valid}, 1, now) {
		t.Fatal("valid lite bonus window was ignored")
	}
	for name, tc := range map[string]struct {
		rows []deltacomm.Row
		typ  int64
	}{
		"expired subscription":  {[]deltacomm.Row{{"_subscriptionLabel": "115094001", "_isEnabled": true, "_endTimestamp": int64(499), "_missionBonusStartTimestamp": int64(400), "_missionBonusEndTimestamp": int64(550)}}, 1},
		"disabled subscription": {[]deltacomm.Row{{"_subscriptionLabel": "115094001", "_isEnabled": false, "_endTimestamp": int64(600), "_missionBonusStartTimestamp": int64(400), "_missionBonusEndTimestamp": int64(550)}}, 1},
		"outside bonus window":  {[]deltacomm.Row{valid}, 2},
		"regular mission":       {[]deltacomm.Row{valid}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			if subscriptionMissionBonus(tc.rows, tc.typ, now) {
				t.Fatal("ineligible mission bonus enabled")
			}
		})
	}
}

func TestRenewalKeepsAnActiveMissionBonusWindow(t *testing.T) {
	jst := time.FixedZone("JST", 9*3600)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, jst)
	start := time.Date(2026, 12, 1, 4, 0, 0, 0, jst)
	end := time.Date(2027, 1, 1, 4, 0, 0, 0, jst)
	gotStart, gotEnd := renewedMissionBonusWindow(now, start.Unix(), end.Unix())
	if gotStart != start.Unix() || gotEnd != time.Date(2027, 2, 1, 4, 0, 0, 0, jst).Unix() {
		t.Fatalf("renewal window=(%s,%s)", time.Unix(gotStart, 0).In(jst), time.Unix(gotEnd, 0).In(jst))
	}
}

func TestMissionBonusWindowStartsNextMonthlyReset(t *testing.T) {
	jst := time.FixedZone("JST", 9*3600)
	beforeReset := time.Date(2026, 11, 17, 2, 59, 0, 0, jst)
	start, end := missionBonusWindow(beforeReset)
	wantStart := time.Date(2026, 12, 1, 4, 0, 0, 0, jst).Unix()
	if start != wantStart || end != time.Date(2027, 1, 1, 4, 0, 0, 0, jst).Unix() {
		t.Fatalf("window=(%s,%s), want next monthly reset", time.Unix(start, 0).In(jst), time.Unix(end, 0).In(jst))
	}
}

func TestSubscriptionFirstTrial(t *testing.T) {
	for _, pid := range []string{"115094001", "115094002"} {
		t.Run(pid, func(t *testing.T) {
			f := &subscriptionTestStore{fakeStore: newFakeStore()}
			s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
			before := time.Now().Unix()
			out := settleSubscription(t, s, pid, http.StatusOK)
			row := f.rows[0]
			if row["_subscriptionLabel"] != pid || row["_isEnabled"] != true || row["_isFreeTerm"] != true || row["_countFreePurchased"] != float64(1) {
				t.Fatalf("trial save=%v", row)
			}
			if f.registrationCalls != 0 {
				t.Fatal("used registration gifts")
			}
			if pid == "115094001" {
				if len(f.gifts) != 0 || out["rewardGroup"] != "" {
					t.Fatalf("lite trial grants paid rewards: %v", out)
				}
			} else {
				if len(f.gifts) != 1 || out["rewardGroup"] != "trial" || f.lifetime != 30*24*3600 {
					t.Fatalf("premium trial gifts=%v response=%v", f.gifts, out)
				}
				g := f.gifts[0].Row
				if g["_masterRewardId"] != int64(11) {
					t.Fatalf("wrong trial reward=%v", g)
				}
				start := g["_startAt"].(int64)
				if start < before || start > time.Now().Unix() || g["_expiredAt"].(int64)-start != 30*24*3600 {
					t.Fatalf("gift lifetime=%v", g)
				}
			}
		})
	}
}

func TestSubscriptionRenewalPreservesTrialHistory(t *testing.T) {
	f := &subscriptionTestStore{fakeStore: newFakeStore()}
	s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
	settleSubscription(t, s, "115094002", http.StatusOK)
	firstEnd := f.rows[0]["_endTimestamp"].(float64)
	firstID := f.rows[0]["_purchaseId"]
	f.rows[0]["_isReceivedFreePeriodReward"] = true
	out := settleSubscription(t, s, "115094002", http.StatusOK)
	row := f.rows[0]
	if len(f.rows) != 1 || row["_isFreeTerm"] != false || row["_countFreePurchased"] != float64(1) || row["_countPurchased"] != float64(2) || row["_isReceivedFreePeriodReward"] != true {
		t.Fatalf("renewal=%v", row)
	}
	if row["_purchaseId"] == firstID || out["validUntil"] != firstEnd+30*24*3600 || out["rewardGroup"] != "paid" {
		t.Fatalf("renewal response=%v firstEnd=%v firstID=%v newID=%v", out, firstEnd, firstID, row["_purchaseId"])
	}
	if asInt(row["_missionBonusStartTimestamp"]) == 0 || asInt(row["_missionBonusEndTimestamp"]) <= asInt(row["_missionBonusStartTimestamp"]) {
		t.Fatalf("paid renewal missing mission bonus window: %v", row)
	}
	if len(f.gifts) != 2 || f.gifts[0].Key == f.gifts[1].Key {
		t.Fatalf("renewal gifts=%v", f.gifts)
	}
	f.rows[0]["_endTimestamp"] = float64(time.Now().Unix() - 100)
	before := time.Now().Unix()
	out = settleSubscription(t, s, "115094002", http.StatusOK)
	if out["isFreeTerm"] != false || out["validUntil"].(float64) < float64(before+30*24*3600) {
		t.Fatalf("expired renewal=%v", out)
	}
	if asInt(f.rows[0]["_missionBonusStartTimestamp"]) != 0 || asInt(f.rows[0]["_missionBonusEndTimestamp"]) != 0 {
		t.Fatalf("lapsed subscription kept mission bonus: %v", f.rows[0])
	}
}

func TestSubscriptionRenewalReadsPostgresJSONNumbers(t *testing.T) {
	now := time.Now().Unix()
	oldEnd := now + 15*24*3600
	f := &subscriptionTestStore{fakeStore: newFakeStore(), rows: []deltacomm.Row{{
		"_subscriptionLabel":           "115094001",
		"_startTimestamp":              json.Number(fmt.Sprint(now - 15*24*3600)),
		"_endTimestamp":                json.Number(fmt.Sprint(oldEnd)),
		"_isAutoRenew":                 false,
		"_isEnabled":                   true,
		"_provider":                    "lilypad",
		"_isFreeTerm":                  true,
		"_isGracePeriod":               false,
		"_countPurchased":              json.Number("1"),
		"_purchaseId":                  "previous-trial-order",
		"_missionBonusStartTimestamp":  json.Number(fmt.Sprint(now - 10*24*3600)),
		"_missionBonusEndTimestamp":    json.Number(fmt.Sprint(now + 20*24*3600)),
		"_isReceivedFreePeriodReward":  true,
		"_countFreePurchased":          json.Number("1"),
		"_currentPeriodStartTimestamp": json.Number(fmt.Sprint(now - 15*24*3600)),
	}}}
	s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}

	out := settleSubscription(t, s, "115094001", http.StatusOK)
	row := f.rows[0]
	if row["_countPurchased"] != float64(2) || row["_countFreePurchased"] != float64(1) || row["_isFreeTerm"] != false {
		t.Fatalf("JSON number subscription counters were not preserved: %v", row)
	}
	if row["_endTimestamp"] != float64(oldEnd+30*24*3600) || out["validUntil"] != float64(oldEnd+30*24*3600) {
		t.Fatalf("JSON number subscription end was not extended from prior expiry: row=%v response=%v", row, out)
	}
}

func TestSubscriptionLegacyKeyRefusesDuplicateSettlement(t *testing.T) {
	for _, label := range []string{"lite.old", "lite.current"} {
		f := &subscriptionTestStore{fakeStore: newFakeStore(), rows: []deltacomm.Row{{"_subscriptionLabel": label, "_countPurchased": float64(1)}}}
		s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
		out := settleSubscription(t, s, "115094001", http.StatusInternalServerError)
		if f.writes != 0 || len(f.gifts) != 0 || !strings.Contains(out["error"].(string), "requires repair") {
			t.Fatalf("legacy save modified: %v", out)
		}
	}
}

func TestSubscriptionOtherPlanUntouched(t *testing.T) {
	other := deltacomm.Row{"_subscriptionLabel": "lite.current", "_purchaseId": "keep"}
	f := &subscriptionTestStore{fakeStore: newFakeStore(), rows: []deltacomm.Row{other}}
	s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
	settleSubscription(t, s, "115094002", http.StatusOK)
	if len(f.rows) != 2 || f.rows[0]["_subscriptionLabel"] != "lite.current" || f.rows[0]["_purchaseId"] != "keep" {
		t.Fatalf("unselected plan changed: %v", f.rows)
	}
}

func TestAndroidSubscriptionSKUsSettleToTheirMasterPlans(t *testing.T) {
	for _, tc := range []struct {
		androidSKU string
		productID  string
	}{
		{"com.heavenburnsred.subscription.lite1", "115094001"},
		{"com.heavenburnsred.subscription.premium1", "115094002"},
	} {
		t.Run(tc.androidSKU, func(t *testing.T) {
			f := &subscriptionTestStore{fakeStore: newFakeStore()}
			s := &Server{store: f, master: subscriptionTestMaster(t)}
			purchaseID, err := s.SettleAndroidSubscriptionPurchase(context.Background(), 1000000, tc.androidSKU)
			if err != nil {
				t.Fatal("Android subscription SKU did not settle", err)
			}
			if !strings.HasPrefix(purchaseID, "local-sub-"+tc.productID+"-") || len(f.rows) != 1 || f.rows[0]["_subscriptionLabel"] != tc.productID {
				t.Fatalf("SKU %q settled to the wrong plan: purchase=%q rows=%v", tc.androidSKU, purchaseID, f.rows)
			}
		})
	}
	f := &subscriptionTestStore{fakeStore: newFakeStore()}
	s := &Server{store: f, master: subscriptionTestMaster(t)}
	if _, err := s.SettleAndroidSubscriptionPurchase(context.Background(), 1000000, "com.heavenburnsred.subscription.unknown"); err == nil || f.writes != 0 {
		t.Fatal("unsupported Android subscription SKU was accepted or mutated the save")
	}
}

func TestAndroidSubscriptionSKUsUseActiveAndroidMasterRows(t *testing.T) {
	for _, tc := range []struct {
		androidSKU string
		productID  string
		label      string
		reward     string
		gifts      int
	}{
		{"com.heavenburnsred.subscription.lite1", "115094001", "subscription.lite.current", "", 0},
		{"com.heavenburnsred.subscription.premium1", "115094002", "subscription.premium.current", "trial", 1},
	} {
		t.Run(tc.androidSKU, func(t *testing.T) {
			f := &subscriptionTestStore{fakeStore: newFakeStore()}
			s := &Server{store: f, master: androidSubscriptionTestMaster(t)}
			purchaseID, err := s.SettleAndroidSubscriptionPurchase(context.Background(), 1000000, tc.androidSKU)
			if err != nil {
				t.Fatal("Android master row did not settle", err)
			}
			if !strings.HasPrefix(purchaseID, "local-sub-"+tc.productID+"-") || len(f.rows) != 1 || f.rows[0]["_subscriptionLabel"] != tc.productID {
				t.Fatalf("SKU %q settled to the wrong canonical save key: purchase=%q rows=%v", tc.androidSKU, purchaseID, f.rows)
			}
			if len(f.gifts) != tc.gifts {
				t.Fatalf("SKU %q minted %d gifts, want %d", tc.androidSKU, len(f.gifts), tc.gifts)
			}
			if f.rows[0]["_purchaseId"] != purchaseID {
				t.Fatalf("purchase ID was not stored in subscription row: %v", f.rows[0])
			}
			if tc.reward == "" {
				if len(f.gifts) != 0 {
					t.Fatalf("first lite term should use its empty free reward group: %v", f.gifts)
				}
			} else if fmt.Sprint(f.gifts[0].Row["_itemId"]) != "21" {
				t.Fatalf("premium first term did not use active Android free reward group %q: %v", tc.reward, f.gifts)
			}
			// The active row wins over a higher priority closed historical row.
			if got := s.subscriptionValidRow(s.gameNow(context.Background()).Unix(), tc.androidSKU)["label"]; got != tc.label {
				t.Fatalf("selected master label %v, want %q", got, tc.label)
			}
		})
	}
}

func TestAndroidSubscriptionStatusUsesGameLibWireEnums(t *testing.T) {
	now := time.Now().Unix()
	f := &subscriptionTestStore{
		fakeStore: newFakeStore(),
		rows: []deltacomm.Row{
			{
				"_subscriptionLabel": "115094001", "_startTimestamp": float64(now - 60), "_endTimestamp": float64(now + 3600),
				"_isAutoRenew": true, "_isEnabled": true, "_isFreeTerm": true, "_isGracePeriod": false, "_countPurchased": float64(2),
			},
			{
				"_subscriptionLabel": "115094002", "_startTimestamp": float64(now - 86400), "_endTimestamp": float64(now - 1),
				"_isAutoRenew": false, "_isEnabled": true, "_isFreeTerm": false, "_isGracePeriod": true, "_countPurchased": float64(3),
			},
		},
	}
	s := &Server{store: f}
	rows, err := s.AndroidSubscriptionStatus(context.Background(), 1000000)
	if err != nil || len(rows) != 2 {
		t.Fatalf("subscription status rows=%v err=%v", rows, err)
	}
	byProduct := map[string]map[string]any{}
	for _, row := range rows {
		label, _ := row["subscription_label"].(string)
		byProduct[label] = row
	}
	active := byProduct["115094001"]
	if asInt(active["status"]) != 0 || asInt(active["auto_renew"]) != 0 || asInt(active["term_type"]) != 1 || asInt(active["grace_period_type"]) != 0 || asInt(active["count_purchase"]) != 2 || active["provider"] != "lilypad" {
		t.Fatalf("active subscription used incorrect GameLib enum values: %v", active)
	}
	expired := byProduct["115094002"]
	if asInt(expired["status"]) != 1 || asInt(expired["auto_renew"]) != 1 || asInt(expired["term_type"]) != 0 || asInt(expired["grace_period_type"]) != 1 || asInt(expired["count_purchase"]) != 3 {
		t.Fatalf("expired subscription used incorrect GameLib enum values: %v", expired)
	}
}

func TestSubscriptionRealMasterRewards(t *testing.T) {
	dir := os.Getenv("LILYPAD_DATA_DIR")
	if dir == "" {
		t.Skip("LILYPAD_DATA_DIR not set")
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := &subscriptionTestStore{fakeStore: newFakeStore()}
	s := &Server{store: f, master: md, adminToken: "test-only"}
	settleSubscription(t, s, "115094001", http.StatusOK)
	if len(f.gifts) != 0 {
		t.Fatal("lite trial received paid rewards")
	}
	settleSubscription(t, s, "115094002", http.StatusOK)
	if len(f.gifts) != 1 || f.gifts[0].Row["_masterRewardId"] != int64(1003002006) || f.gifts[0].Row["_itemId"] != int64(159000003) || f.gifts[0].Row["_itemNum"] != int64(1) {
		t.Fatalf("premium trial rewards=%v", f.gifts)
	}
	settleSubscription(t, s, "115094002", http.StatusOK)
	if len(f.gifts) != 4 || f.registrationCalls != 0 || f.lifetime != 30*24*3600 {
		t.Fatalf("renewal rewards=%v", f.gifts)
	}
	for i, want := range []int64{1003002007, 1003002008, 1003002009} {
		if f.gifts[i+1].Row["_masterRewardId"] != want {
			t.Fatalf("renewal reward %d=%v", i, f.gifts[i+1])
		}
	}
}

func TestSubscriptionPurchaseRequiresAuthorizationAndActiveProduct(t *testing.T) {
	f := &subscriptionTestStore{fakeStore: newFakeStore()}
	s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
	r := httptest.NewRequest(http.MethodPost, "/admin/subscription/purchase", strings.NewReader(`{"productId":"115094002","userId":1000000}`))
	w := httptest.NewRecorder()
	s.handleAdminSubscriptionPurchase(w, r)
	if w.Code != http.StatusUnauthorized || f.writes != 0 {
		t.Fatalf("unauthorized=%d", w.Code)
	}
	settleSubscription(t, s, "missing", http.StatusNotFound)
	if f.writes != 0 || len(f.gifts) != 0 {
		t.Fatal("invalid product mutated save")
	}
}

func requestSubscriptionConfirm(t *testing.T, s *Server, productID, adminToken string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/api/admin/subscription/confirm-request", strings.NewReader(fmt.Sprintf(`{"productId":%q}`, productID)))
	if adminToken != "" {
		r.Header.Set("X-Admin-Token", adminToken)
	}
	w := httptest.NewRecorder()
	s.handleAdminSubscriptionConfirmRequest(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return w, out
}

func TestSubscriptionConfirmRequestUsesActivePlanAndStoresToken(t *testing.T) {
	for _, tc := range []struct {
		productID string
		name      string
		price     string
	}{
		{"115094001", "Lite plan", "¥600/月"},
		{"115094002", "Premium plan", "¥1200/月"},
	} {
		t.Run(tc.productID, func(t *testing.T) {
			f := &subscriptionTestStore{fakeStore: newFakeStore(), resolverID: 1000000, resolverFound: true}
			s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
			var launched purchaseConfirm
			var launchedToken string
			s.confirmLauncher = func(_ *http.Request, info purchaseConfirm, token string) {
				launched, launchedToken = info, token
			}
			w, out := requestSubscriptionConfirm(t, s, tc.productID, "test-only")
			if w.Code != http.StatusOK || out["ok"] != true || out["token"] != launchedToken {
				t.Fatalf("confirm request status=%d response=%v token=%q", w.Code, out, launchedToken)
			}
			if launched.Kind != "subscription" || launched.ProductID != tc.productID || launched.UserID != 1000000 || launched.Account != "1000000" || launched.Name != tc.name || launched.Price != tc.price {
				t.Fatalf("wrong confirmation details: %+v", launched)
			}
			t.Cleanup(func() {
				confirmMu.Lock()
				delete(purchaseConfirms, launchedToken)
				confirmMu.Unlock()
			})

			r := httptest.NewRequest(http.MethodGet, "/api/admin/subscription/confirm-status?token="+launchedToken, nil)
			r.Header.Set("X-Admin-Token", "test-only")
			status := httptest.NewRecorder()
			s.handleAdminPackConfirmStatus(status, r)
			var statusOut map[string]any
			if err := json.Unmarshal(status.Body.Bytes(), &statusOut); err != nil {
				t.Fatal(err)
			}
			if status.Code != http.StatusOK || statusOut["ok"] != true || statusOut["decided"] != false {
				t.Fatalf("confirm status=%d response=%v", status.Code, statusOut)
			}
		})
	}
}

func TestSubscriptionConfirmRequestRejectsInvalidRequests(t *testing.T) {
	cases := []struct {
		name      string
		productID string
		token     string
		found     bool
		want      int
	}{
		{"unauthorized", "115094001", "", true, http.StatusUnauthorized},
		{"inactive product", "missing", "test-only", true, http.StatusNotFound},
		{"no account", "115094001", "test-only", false, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &subscriptionTestStore{fakeStore: newFakeStore(), resolverID: 1000000, resolverFound: tc.found}
			s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
			launched := false
			s.confirmLauncher = func(*http.Request, purchaseConfirm, string) { launched = true }
			w, _ := requestSubscriptionConfirm(t, s, tc.productID, tc.token)
			if w.Code != tc.want || launched {
				t.Fatalf("status=%d launched=%t, want status=%d without launch", w.Code, launched, tc.want)
			}
		})
	}
}

func addPurchaseConfirm(t *testing.T, c purchaseConfirm) string {
	t.Helper()
	token := fmt.Sprintf("subscription-test-%d", time.Now().UnixNano())
	c.CreatedAt = time.Now()
	confirmMu.Lock()
	purchaseConfirms[token] = &c
	confirmMu.Unlock()
	t.Cleanup(func() {
		confirmMu.Lock()
		delete(purchaseConfirms, token)
		confirmMu.Unlock()
	})
	return token
}

func decidePurchaseConfirm(t *testing.T, s *Server, token, decision string) map[string]any {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/confirm/"+token+"/decide", strings.NewReader(fmt.Sprintf(`{"decision":%q}`, decision)))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("token", token)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	s.handlePurchaseConfirmDecide(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("decision status=%d body=%s", w.Code, w.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSubscriptionConfirmationCancelDoesNotSettle(t *testing.T) {
	f := &subscriptionTestStore{fakeStore: newFakeStore()}
	s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
	token := addPurchaseConfirm(t, purchaseConfirm{
		Kind: "subscription", ProductID: "115094002", UserID: 1000000,
	})
	out := decidePurchaseConfirm(t, s, token, "cancel")
	if out["decision"] != "cancel" || out["settled"] != false || f.writes != 0 || len(f.gifts) != 0 {
		t.Fatalf("cancel result=%v writes=%d gifts=%d", out, f.writes, len(f.gifts))
	}
	out = decidePurchaseConfirm(t, s, token, "ok")
	if out["decision"] != "cancel" || out["settled"] != false || f.writes != 0 {
		t.Fatalf("cancel replay result=%v writes=%d", out, f.writes)
	}
}

func TestSubscriptionConfirmationSettlesOnlyOnce(t *testing.T) {
	f := &subscriptionTestStore{fakeStore: newFakeStore()}
	s := &Server{store: f, master: subscriptionTestMaster(t), adminToken: "test-only"}
	token := addPurchaseConfirm(t, purchaseConfirm{
		Kind: "subscription", ProductID: "115094002", UserID: 1000000,
	})
	out := decidePurchaseConfirm(t, s, token, "ok")
	if out["decision"] != "ok" || out["settled"] != true || f.writes != 1 || len(f.gifts) != 1 {
		t.Fatalf("first confirmation result=%v writes=%d gifts=%d", out, f.writes, len(f.gifts))
	}
	out = decidePurchaseConfirm(t, s, token, "ok")
	if out["decision"] != "ok" || out["settled"] != true || f.writes != 1 || len(f.gifts) != 1 {
		t.Fatalf("replayed confirmation result=%v writes=%d gifts=%d", out, f.writes, len(f.gifts))
	}
}
