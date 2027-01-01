package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/config"
	"lilypad/internal/gem"
	"lilypad/internal/master"
	"lilypad/internal/sign"
	"lilypad/internal/store/postgres"
)

func packPurchaseFixture(t *testing.T) (*Server, *postgres.Store, int64) {
	t.Helper()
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
	write("MasterGamelibProduct", []master.Row{{"id": 4101, "label": "synthetic.pack", "type": 1,
		"name": "Synthetic ticket pack", "rewardGroupLabel": "synthetic.pack.rewards"}})
	write("MasterItem", []master.Row{{"id": 701, "label": "synthetic.ticket", "name": "Synthetic ticket"}})
	write("MasterTermStockItem", []master.Row{{"id": 501, "label": "synthetic.term.ticket", "effectiveDayNum": 30}})
	write("MasterReason", []master.Row{{"id": 901, "label": "reason.synthetic.purchase"}})
	write("MasterReward", []master.Row{
		{"id": 801, "groupLabel": "synthetic.pack.rewards", "category": 1, "num": 2,
			"masterLabel": "synthetic.ticket", "masterReasonLabel": "reason.synthetic.purchase"},
		{"id": 802, "groupLabel": "synthetic.pack.rewards", "category": 12, "num": 1,
			"masterLabel": "synthetic.term.ticket", "masterReasonLabel": "reason.synthetic.purchase"},
	})
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Constants.AdminToken = "synthetic-pack-admin"
	cfg.Constants.PurchaseLedgerFile = filepath.Join(t.TempDir(), "purchases.json")
	cfg.Constants.ShopPacks = []config.ShopPack{{ProductID: 4101, Price: 1000, ChargeGem: 1000, LimitedCount: 4}}
	s := New(cfg, sign.NoopSigner{}, pg, pg, md, nil)
	owner, err := pg.GetOrCreate(ctx, fmt.Sprintf("synthetic-pack-%s-%d", t.Name(), time.Now().UnixNano()))
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `UPDATE accounts SET created_at=now()-INTERVAL '60 days' WHERE user_id=$1`, owner.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Set(ctx, owner.UserID, gem.Balance{Free: 123, Paid: 7}); err != nil {
		t.Fatal(err)
	}
	return s, pg, owner.UserID
}

func TestPackPurchaseGiftsAfterRegistrationWindow(t *testing.T) {
	s, pg, uid := packPurchaseFixture(t)
	ctx := context.Background()
	started := time.Now().Unix()
	for sequence := 1; sequence <= 2; sequence++ {
		result := s.settlePurchase(ctx, uid, "4101", 1)
		if result["ok"] != true || asInt(result["giftsMinted"]) != 2 {
			t.Fatalf("purchase %d did not issue both ticket rewards for an old account: %v", sequence, result)
		}
	}
	rows, err := pg.GetTables(ctx, uid, []string{"user_server_gift"})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows["user_server_gift"]) != 4 {
		t.Fatalf("each purchase must issue its own rewards: %v", rows)
	}
	for _, gift := range rows["user_server_gift"] {
		registered := asInt(gift["_registeredAt"])
		if registered < started || asInt(gift["_startAt"]) != registered || asInt(gift["_expiredAt"]) != registered+30*86400 {
			t.Fatalf("purchase gift lifetime must start at purchase time: %v", gift)
		}
	}
	if n, err := s.mintPackItems(ctx, uid, "4101", "4101-1"); err != nil || n != 0 {
		t.Fatalf("retry reissued purchase rewards: %d, %v", n, err)
	}
	balance, err := pg.Get(ctx, uid)
	if err != nil || balance != (gem.Balance{Free: 123, Paid: 2007}) {
		t.Fatalf("ticket issuance changed purchase quartz settlement: %+v, %v", balance, err)
	}
}
