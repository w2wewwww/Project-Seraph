package sdkgateway

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeCatalogFixture(t *testing.T, g *Gateway) {
	t.Helper()
	dir := filepath.Join(g.settings.instanceRoot, "master")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(dir, "MasterGamelibProduct.json"), map[string]any{"items": []map[string]any{
		{"id": 10, "label": "com.heavenburnsred.gem130"},
		{"id": 20, "label": "com.heavenburnsred.pack216"},
	}})
	writeJSONFile(t, filepath.Join(dir, "MasterSubscription.json"), map[string]any{"items": []map[string]any{
		{"subscriptionType": 1, "productId": "com.heavenburnsred.subscription.lite1"},
		{"subscriptionType": 1, "productId": "com.heavenburnsred.subscription.lite1"},
		{"subscriptionType": 2, "productId": "com.heavenburnsred.subscription.premium1"},
		{"subscriptionType": 1, "productId": "net.wfs.lily.qa1.subscription.light"},
	}})
}

func TestAndroidCatalogUsesMasterLabelsAndTypedSubscriptionShelf(t *testing.T) {
	const source = `{"result":"OK","entry":{"timestamp":"123","products":[{"product_id":"10","price":"160","charge_gem":"130","free_gem":"0","currency":"JPY"},{"product_id":"20","price":"2900","charge_gem":"2900","free_gem":"1000"},{"product_id":"115094001","price":"600","charge_gem":"0","product_type":"2"},{"product_id":"115094002","price":"2900","charge_gem":"0","product_type":"2"}]}}`
	var requestor string
	calls := 0
	g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		values, err := parseOAuth(r.Header.Get("Authorization"))
		if r.URL.Path != "/v1.0/payment/productlist" || err != nil || len(values) != 1 || values["xoauth_requestor_id"] != requestor {
			t.Error("catalog fetch did not retain authenticated upstream account")
		}
		_, _ = io.WriteString(w, source)
	}, false, Options{})
	writeCatalogFixture(t, g)
	requestor = initializeDevice(t, g, "synthetic-catalog-install", "initialize-catalog", testKey(t))
	for _, c := range []struct {
		path string
		ids  []string
	}{
		{"/v1.0/payment/productlist", []string{"com.heavenburnsred.gem130", "com.heavenburnsred.pack216"}},
		{"/v1.0/payment/subscription/productlist", []string{"com.heavenburnsred.subscription.lite1", "com.heavenburnsred.subscription.premium1"}},
	} {
		r := signedRequest(t, g, http.MethodGet, c.path, nil, c.path, requestor, testKey(t))
		w := serve(g, r)
		if w.Code != 200 {
			t.Fatalf("catalog status %d", w.Code)
		}
		verifyResponse(t, g, r, w)
		var doc struct {
			Entry struct {
				Timestamp string              `json:"timestamp"`
				Products  []map[string]string `json:"products"`
			} `json:"entry"`
		}
		if json.Unmarshal(w.Body.Bytes(), &doc) != nil || len(doc.Entry.Products) != 2 || doc.Entry.Timestamp != "123" {
			t.Fatal("catalog shape or metadata changed")
		}
		for i, id := range c.ids {
			if doc.Entry.Products[i]["product_id"] != id {
				t.Fatal("incorrect Android identity", doc.Entry.Products)
			}
		}
		if c.path == "/v1.0/payment/productlist" && !reflect.DeepEqual(doc.Entry.Products[0], map[string]string{"product_id": c.ids[0], "price": "160", "charge_gem": "130", "free_gem": "0", "currency": "JPY"}) {
			t.Fatal("catalog adapter changed economic values")
		}
	}
	if calls != 2 {
		t.Fatal("catalog fetch unexpectedly repeated")
	}
}

func TestCatalogUnknownProductsAndAmbiguousPlansFailClosed(t *testing.T) {
	for _, kind := range []string{"unknown", "ambiguous", "unbound"} {
		t.Run(kind, func(t *testing.T) {
			g, _ := fixtureGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if kind == "unbound" {
					_, _ = io.WriteString(w, `{"result":"NG","code":17220}`)
					return
				}
				id := "10"
				if kind == "unknown" {
					id = "999"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": "OK", "entry": map[string]any{"products": []map[string]string{{"product_id": id}}}})
			}, false, Options{})
			writeCatalogFixture(t, g)
			if kind == "ambiguous" {
				writeJSONFile(t, filepath.Join(g.settings.instanceRoot, "master", "MasterSubscription.json"), map[string]any{"items": []map[string]any{
					{"subscriptionType": 1, "productId": "com.heavenburnsred.subscription.lite1"},
					{"subscriptionType": 1, "productId": "com.heavenburnsred.subscription.lite2"},
				}})
			}
			uuid := initializeDevice(t, g, "synthetic-catalog-invalid", "initialize-invalid", testKey(t))
			r := signedRequest(t, g, http.MethodGet, "/v1.0/payment/productlist", nil, "read-invalid", uuid, testKey(t))
			w := serve(g, r)
			want := 502
			if kind == "unbound" {
				want = 200
				verifyResponse(t, g, r, w)
			}
			var doc map[string]any
			if w.Code != want || json.Unmarshal(w.Body.Bytes(), &doc) != nil || doc["result"] != "NG" {
				t.Fatal("invalid catalog became success", w.Code, w.Body.String())
			}
		})
	}
}
