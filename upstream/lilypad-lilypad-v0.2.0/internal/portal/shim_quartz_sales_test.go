package portal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lilypad/internal/master"
)

type quartzSaleTestCounts map[string]int

func (counts quartzSaleTestCounts) PaidPurchaseCount(_ context.Context, xuid, productID string) int {
	if productID == "9001" {
		return counts[xuid]
	}
	return 0
}

func TestShimQuartzSaleSoldOutPerAccount(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	write := func(name string, rows []master.Row) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"items": rows})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("MasterGamelibProduct", []master.Row{{"id": 9001, "label": "synthetic.quartz.sale", "type": 0,
		"isSale": true, "name": "Seasonal quartz", "webShopTagList": []any{"1人5回まで"}, "releaseLabel": "release.quartz.sale"}})
	write("MasterRelease", []master.Row{{"id": 1, "label": "release.quartz.sale", "openAt": now.Add(-time.Hour).Format("2006/01/02 15:04:05"), "closeAt": now.Add(time.Hour).Format("2006/01/02 15:04:05")}})
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	md.SetShopPacks([]master.ProductSKU{{ProductID: "9001", Price: 1350, ChargeGem: 1350, Consumable: 1}})
	svc := NewService(NewMemoryStore(), nil, "", false)
	owner, err := svc.Register(context.Background(), "quartz-owner@example.test", "synthetic-password")
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Register(context.Background(), "quartz-other@example.test", "synthetic-password")
	if err != nil {
		t.Fatal(err)
	}
	for device, xuid := range map[string]string{"quartz-owner-device": owner.XUID, "quartz-other-device": other.XUID} {
		if err := svc.BindRequestor(context.Background(), device, xuid); err != nil {
			t.Fatal(err)
		}
	}
	counts := quartzSaleTestCounts{}
	sh := NewShimWithMaster(svc, nil, md, counts, nil)
	present := func(device string) bool {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/payment/productlist", nil)
		req.Header.Set("Authorization", `OAuth xoauth_requestor_id="`+device+`"`)
		rec := httptest.NewRecorder()
		sh.Routes().ServeHTTP(rec, req)
		var result struct {
			Entry struct {
				Products []map[string]any `json:"products"`
			} `json:"entry"`
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("productlist HTTP status=%d", rec.Code)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		for _, product := range result.Entry.Products {
			if product["product_id"] == "9001" {
				remaining := 5 - counts[owner.XUID]
				if device == "quartz-other-device" {
					remaining = 5
				}
				if product["limited_count"] != fmt.Sprint(remaining) || product["product_type"] != "0" {
					t.Fatalf("quartz sale cap/type wrong: %v", product)
				}
				return true
			}
		}
		return false
	}
	for _, count := range []int{0, 4, 5, 6} {
		counts[owner.XUID] = count
		if got := present("quartz-owner-device"); got != (count < 5) {
			t.Fatalf("purchase count=%d present=%v", count, got)
		}
	}
	if !present("quartz-other-device") {
		t.Fatal("one account's sold-out sale disappeared for another account")
	}
}
