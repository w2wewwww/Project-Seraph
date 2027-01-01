package sdkgateway

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestAndroidLocalPurchaseRoutesForwardVerifiedOrders(t *testing.T) {
	calls := 0
	var forwardedPaths []string
	var events []Event
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		forwardedPaths = append(forwardedPaths, r.URL.Path)
		var input struct {
			ProductID    string `json:"product_id"`
			ProductIDAlt string `json:"productId"`
		}
		if json.NewDecoder(r.Body).Decode(&input) != nil {
			t.Errorf("purchase body was not valid JSON")
			_, _ = io.WriteString(w, `{"result":"NG","code":17220,"message":"Client Internal Error"}`)
			return
		}
		productID := input.ProductID
		if productID == "" {
			productID = input.ProductIDAlt
		}
		if productID == "" {
			t.Errorf("purchase body did not preserve either SDK product identifier field")
			_, _ = io.WriteString(w, `{"result":"NG","code":17220,"message":"Client Internal Error"}`)
			return
		}
		if r.Header.Get("Authorization") == "" {
			t.Error("verified requestor identity was not forwarded to the isolated service")
		}
		_, _ = io.WriteString(w, `{"result":"OK","entry":{"purchase_id":"local-synthetic-order","need_caution_for_minors":false},"product_id":"`+productID+`"}`)
	}, false, Options{Observer: func(event Event) { events = append(events, event) }})
	key := testKey(t)
	requestor := initializeDevice(t, g, "synthetic-payment-install", "payment-initialize", key)
	cases := []struct {
		path string
		body string
	}{
		{"/v1.0/payment/purchase", `{"product_id":"com.heavenburnsred.gem130","userId":123}`},
		{"/v1.0/payment/subscription/purchase", `{"productId":"com.heavenburnsred.subscription.lite1","xuid":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}`},
	}
	for index, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			r := signedRequest(t, g, http.MethodPost, tc.path, []byte(tc.body), "payment-"+strconv.Itoa(index), requestor, key)
			w := serve(g, r)
			var response struct {
				Result    string `json:"result"`
				ProductID string `json:"product_id"`
				Entry     struct {
					PurchaseID  string `json:"purchase_id"`
					NeedCaution bool   `json:"need_caution_for_minors"`
				} `json:"entry"`
			}
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Result != "OK" {
				t.Fatalf("local purchase did not return an SDK order: status=%d body=%s", w.Code, w.Body.String())
			}
			verifyResponse(t, g, r, w)
			if response.ProductID == "" || response.Entry.PurchaseID == "" || response.Entry.NeedCaution {
				t.Fatalf("local purchase order was malformed: %s", w.Body.String())
			}
			if calls != index+1 {
				t.Fatalf("purchase request count=%d, want %d", calls, index+1)
			}
			if forwardedPaths[index] != tc.path {
				t.Fatalf("purchase route forwarded as %q, want %q", forwardedPaths[index], tc.path)
			}
			if len(events) == 0 || events[len(events)-1].Path != tc.path || events[len(events)-1].Reason != "isolated-result-ok" {
				t.Fatal("purchase result was not classified without request data", events)
			}
			observed := fmt.Sprint(events)
			if strings.Contains(observed, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb") {
				t.Fatal("client account hints reached observer data")
			}
		})
	}
}

func TestAndroidPurchaseCommitRoutesRemainDisabled(t *testing.T) {
	calls := 0
	g, _ := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { calls++ }, false, Options{})
	key := testKey(t)
	requestor := initializeDevice(t, g, "synthetic-purchase-commit-install", "commit-initialize", key)
	for index, tc := range []struct{ path, body string }{
		{"/v1.0/payment/purchase/commit", `{"product_id":"com.heavenburnsred.gem130","purchase_token":"synthetic-token"}`},
		{"/v1.0/payment/subscription/purchase/commit", `{"product_id":"com.heavenburnsred.subscription.lite1","signature":"synthetic-signature"}`},
	} {
		r := signedRequest(t, g, http.MethodPost, tc.path, []byte(tc.body), "commit-"+strconv.Itoa(index), requestor, key)
		w := serve(g, r)
		var response map[string]any
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || response["result"] != "NG" {
			t.Fatalf("commit route was not refused: status=%d body=%s", w.Code, w.Body.String())
		}
		verifyResponse(t, g, r, w)
	}
	if calls != 0 {
		t.Fatal("external purchase commit reached the isolated service")
	}
}

func TestAndroidPurchaseRejectsAResponseForAnotherProduct(t *testing.T) {
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"result":"OK","entry":{"purchase_id":"local-synthetic-order","need_caution_for_minors":false},"product_id":"com.heavenburnsred.gem410"}`)
	}, false, Options{})
	key := testKey(t)
	requestor := initializeDevice(t, g, "synthetic-purchase-mismatch-install", "mismatch-initialize", key)
	r := signedRequest(t, g, http.MethodPost, "/v1.0/payment/purchase", []byte(`{"product_id":"com.heavenburnsred.gem130"}`), "mismatch-order", requestor, key)
	w := serve(g, r)
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "local-synthetic-order") {
		t.Fatalf("mismatched local order was accepted: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestValidatePaymentRequestStripsClientIdentityHints(t *testing.T) {
	clean, err := validatePaymentRequest("/v1.0/payment/purchase", []byte(`{"productId":"com.heavenburnsred.gem130","userId":123,"user_id":"456","xuid":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`))
	if err != nil {
		t.Fatal("valid Android purchase shape rejected", err)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(clean, &fields) != nil || fields["productId"] == nil || fields["userId"] != nil || fields["user_id"] != nil || fields["xuid"] != nil {
		t.Fatal("client identity overrode the authenticated requestor", string(clean))
	}
}

func TestValidatePaymentRequestRejectsExternalStoreCredentialsForLocalPurchase(t *testing.T) {
	if _, err := validatePaymentRequest("/v1.0/payment/purchase", []byte(`{"product_id":"com.heavenburnsred.gem130","purchaseToken":"synthetic-token"}`)); err == nil {
		t.Fatal("local purchase accepted external store evidence")
	}
}

func TestValidatePaymentRequestRejectsConflictingProductIdentifiers(t *testing.T) {
	if _, err := validatePaymentRequest("/v1.0/payment/purchase", []byte(`{"product_id":"com.heavenburnsred.gem130","productId":"com.heavenburnsred.gem410"}`)); err == nil {
		t.Fatal("conflicting SDK product identifiers were accepted")
	}
}
