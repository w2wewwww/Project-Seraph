package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lilypad/internal/config"
	"lilypad/internal/gem"
	"lilypad/internal/master"
	"lilypad/internal/sign"
	"lilypad/internal/store/postgres"
)

func TestQuartzSalePurchaseLimitAndLedger(t *testing.T) {
	dsn := os.Getenv("LILYPAD_TEST_DSN")
	if dsn == "" {
		t.Skip("LILYPAD_TEST_DSN required")
	}
	ctx := context.Background()
	pg, err := postgres.New(ctx, dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	dir := t.TempDir()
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
	now := time.Now()
	write("MasterGamelibProduct", []master.Row{{"id": 9001, "label": "synthetic.quartz.sale", "type": 0,
		"isSale": true, "name": "Seasonal quartz", "description": "・有償クォーツ × 1350",
		"webShopTagList": []any{"1人5回まで"}, "releaseLabel": "release.quartz.sale"}})
	write("MasterRelease", []master.Row{
		{"id": 1, "label": "release.quartz.sale", "openAt": "", "closeAt": ""},
		{"id": 2, "label": "release.quartz.sale_home", "openAt": masterClock(now.Add(-time.Hour)), "closeAt": masterClock(now.Add(time.Hour))},
	})
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Constants.AdminToken = "synthetic-purchase-admin"
	cfg.Constants.PurchaseLedgerFile = filepath.Join(t.TempDir(), "purchases.json")
	// The SKU pins the synthetic store price; the cap must come from master tags.
	cfg.Constants.ShopPacks = []config.ShopPack{{ProductID: 9001, Price: 1350, ChargeGem: 1350}}
	s := New(cfg, sign.NoopSigner{}, pg, pg, md, nil)
	owner, err := pg.GetOrCreate(ctx, fmt.Sprintf("quartz-sale-owner-%d", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Set(ctx, owner.UserID, gem.Balance{Free: 123}); err != nil {
		t.Fatal(err)
	}
	purchase := func(userID int64) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"productId": 9001, "userId": userID, "times": 1})
		req := httptest.NewRequest(http.MethodPost, "/api/admin/shop-packs/purchase", bytes.NewReader(body))
		req.Header.Set("X-Admin-Token", cfg.Constants.AdminToken)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("purchase HTTP status=%d", rec.Code)
		}
		var result map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	for count := 1; count <= 5; count++ {
		result := purchase(owner.UserID)
		if result["ok"] != true || asInt(result["purchased"]) != int64(count) || asInt(result["remaining"]) != int64(5-count) || asInt(result["giftsMinted"]) != 0 {
			t.Fatalf("purchase %d failed or cap differs: %v", count, result)
		}
	}
	result := purchase(owner.UserID)
	if result["ok"] != false || result["error"] != "purchase limit reached" || asInt(result["limited"]) != 5 {
		t.Fatalf("sixth purchase was not rejected: %v", result)
	}
	balance, err := pg.Get(ctx, owner.UserID)
	if err != nil || balance != (gem.Balance{Free: 123, Paid: 6750}) {
		t.Fatalf("rejected purchase changed wallet: %+v, %v", balance, err)
	}
	reloaded := &purchaseLedger{path: cfg.Constants.PurchaseLedgerFile}
	if reloaded.count(owner.UserID, "9001") != 5 {
		t.Fatal("five-purchase cap was not persisted")
	}
	other, err := pg.GetOrCreate(ctx, fmt.Sprintf("quartz-sale-other-%d", time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	if result := purchase(other.UserID); result["ok"] != true || asInt(result["remaining"]) != 4 {
		t.Fatalf("purchase cap leaked to another account: %v", result)
	}
}
