package portal

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type purchaseFixture struct {
	xuid        string
	productID   string
	purchaseID  string
	statusXUID  string
	statusRows  []map[string]any
	purchaseErr error
}

func (f *purchaseFixture) Purchase(_ context.Context, xuid, productID string) (string, error) {
	f.xuid, f.productID = xuid, productID
	return f.purchaseID, f.purchaseErr
}

func (f *purchaseFixture) SubscriptionPurchase(_ context.Context, xuid, productID string) (string, error) {
	f.xuid, f.productID = xuid, productID
	return f.purchaseID, f.purchaseErr
}

func (f *purchaseFixture) SubscriptionStatus(_ context.Context, xuid string) ([]map[string]any, error) {
	f.statusXUID = xuid
	return f.statusRows, nil
}

func TestLocalPurchaseUsesOnlyBoundLoopbackRequestor(t *testing.T) {
	const xuid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab"
	store := NewMemoryStore()
	if err := store.BindRequestor(context.Background(), "bound-device", xuid); err != nil {
		t.Fatal(err)
	}
	svc := NewService(store, nil, "", false)
	provider := &purchaseFixture{purchaseID: "local-order-1"}
	shim := NewShim(svc, nil, nil)
	shim.SetPurchaseProvider(provider)

	req := httptest.NewRequest(http.MethodPost, "/payment/purchase", strings.NewReader(`{"product_id":"com.heavenburnsred.gem130","userId":99,"xuid":"`+strings.Repeat("b", 32)+`"}`))
	req.RemoteAddr = "127.0.0.1:43001"
	req.Header.Set("Authorization", `OAuth xoauth_requestor_id="bound-device"`)
	rec := httptest.NewRecorder()
	shim.Routes().ServeHTTP(rec, req)
	var response struct {
		Result    string `json:"result"`
		ProductID string `json:"product_id"`
		Entry     struct {
			PurchaseID string `json:"purchase_id"`
			Caution    bool   `json:"need_caution_for_minors"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Result != "OK" || response.ProductID != "com.heavenburnsred.gem130" || response.Entry.PurchaseID != "local-order-1" || response.Entry.Caution {
		t.Fatalf("unexpected local purchase response: %s", rec.Body.String())
	}
	if provider.xuid != xuid || provider.productID != response.ProductID {
		t.Fatalf("settlement used xuid=%q product=%q", provider.xuid, provider.productID)
	}
}

func TestLocalSubscriptionPurchaseUsesOnlyBoundLoopbackRequestor(t *testing.T) {
	const xuid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab"
	store := NewMemoryStore()
	if err := store.BindRequestor(context.Background(), "bound-device", xuid); err != nil {
		t.Fatal(err)
	}
	shim := NewShim(NewService(store, nil, "", false), nil, nil)
	provider := &purchaseFixture{purchaseID: "local-subscription-order-1"}
	shim.SetPurchaseProvider(provider)
	req := httptest.NewRequest(http.MethodPost, "/payment/subscription/purchase", strings.NewReader(`{"productId":"com.heavenburnsred.subscription.lite1","userId":99,"xuid":"`+strings.Repeat("b", 32)+`"}`))
	req.RemoteAddr = "127.0.0.1:43001"
	req.Header.Set("Authorization", `OAuth xoauth_requestor_id="bound-device"`)
	rec := httptest.NewRecorder()
	shim.Routes().ServeHTTP(rec, req)
	var response struct {
		Result    string `json:"result"`
		ProductID string `json:"product_id"`
		Entry     struct {
			PurchaseID string `json:"purchase_id"`
			Caution    bool   `json:"need_caution_for_minors"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Result != "OK" || response.ProductID != "com.heavenburnsred.subscription.lite1" || response.Entry.PurchaseID != "local-subscription-order-1" || response.Entry.Caution {
		t.Fatalf("unexpected local subscription purchase response: %s", rec.Body.String())
	}
	if provider.xuid != xuid || provider.productID != response.ProductID {
		t.Fatalf("subscription settlement used xuid=%q product=%q", provider.xuid, provider.productID)
	}
}

func TestLocalPurchaseRejectsUnboundAndRemoteRequestors(t *testing.T) {
	const xuid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab"
	store := NewMemoryStore()
	if err := store.BindRequestor(context.Background(), "bound-device", xuid); err != nil {
		t.Fatal(err)
	}
	shim := NewShim(NewService(store, nil, "", false), nil, nil)
	provider := &purchaseFixture{purchaseID: "must-not-settle"}
	shim.SetPurchaseProvider(provider)
	for _, tc := range []struct {
		name      string
		remote    string
		requestor string
	}{
		{"unbound alias cannot claim suffix", "127.0.0.1:43001", "lilypad-" + xuid},
		{"remote caller cannot spoof a bound device", "192.0.2.15:43001", "bound-device"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/payment/purchase", strings.NewReader(`{"product_id":"com.heavenburnsred.gem130"}`))
			req.RemoteAddr = tc.remote
			req.Header.Set("Authorization", `OAuth xoauth_requestor_id="`+tc.requestor+`"`)
			rec := httptest.NewRecorder()
			shim.Routes().ServeHTTP(rec, req)
			requireShimFailure(t, rec)
		})
	}
	if provider.productID != "" {
		t.Fatal("an untrusted request reached purchase settlement")
	}
}

func TestSubscriptionStatusUsesBoundRequestor(t *testing.T) {
	const xuid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaab"
	store := NewMemoryStore()
	if err := store.BindRequestor(context.Background(), "bound-device", xuid); err != nil {
		t.Fatal(err)
	}
	provider := &purchaseFixture{statusRows: []map[string]any{{"subscription_label": "115094001", "status": 0}}}
	shim := NewShim(NewService(store, nil, "", false), nil, nil)
	shim.SetPurchaseProvider(provider)
	req := httptest.NewRequest(http.MethodGet, "/payment/subscription/status", nil)
	req.RemoteAddr = "127.0.0.1:43001"
	req.Header.Set("Authorization", `OAuth xoauth_requestor_id="bound-device"`)
	rec := httptest.NewRecorder()
	shim.Routes().ServeHTTP(rec, req)
	var response struct {
		Result string           `json:"result"`
		Entry  []map[string]any `json:"entry"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Result != "OK" || len(response.Entry) != 1 || provider.statusXUID != xuid {
		t.Fatalf("subscription status did not use the bound XUID: response=%s xuid=%q", rec.Body.String(), provider.statusXUID)
	}
}
