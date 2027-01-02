package master

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestProductPriceSnapshotDoesNotChangeGrant(t *testing.T) {
	path := filepath.Join(t.TempDir(), "prices.json")
	if err := os.WriteFile(path, []byte(`{"schemaVersion":1,"currency":"JPY","prices":{"11":4900,"12":10000}}`), 0600); err != nil {
		t.Fatal(err)
	}
	d := &Data{shopPacks: []ProductSKU{{ProductID: "11", Price: 4750, ChargeGem: 4750}}}
	d.SetProductPricesPath(path)
	if got := d.displayProductPrice("11", 4750); got != 4900 {
		t.Fatalf("quote = %d", got)
	}
	if got := d.displayProductPrice("12", 4750); got != 10000 {
		t.Fatalf("second quote = %d", got)
	}
	if got := d.displayProductPrice("13", 4750); got != 4750 {
		t.Fatalf("unknown = %d", got)
	}
	if got := d.PackCharge("11"); got != 4750 {
		t.Fatalf("display changed grant = %d", got)
	}
	if d.shopPacks[0].Price != 4750 {
		t.Fatal("snapshot mutated configured SKU")
	}
}

func TestProductPriceSnapshotAtomicRefresh(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "prices.json")
	write := func(price int) {
		t.Helper()
		staged := path + ".new"
		body := fmt.Sprintf(`{"schemaVersion":1,"currency":"JPY","prices":{"11":%d}}`, price)
		if err := os.WriteFile(staged, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(staged, path); err != nil {
			t.Fatal(err)
		}
	}
	write(4900)
	d := &Data{}
	d.SetProductPricesPath(path)
	if d.displayProductPrice("11", 1) != 4900 {
		t.Fatal("initial")
	}
	write(4800)
	if d.displayProductPrice("11", 1) != 4800 {
		t.Fatal("atomic refresh")
	}
}

func TestProductPriceSnapshotRejectsInvalid(t *testing.T) {
	for _, body := range []string{`{}`, `{"schemaVersion":2,"currency":"JPY","prices":{"11":4800}}`, `{"schemaVersion":1,"currency":"USD","prices":{"11":4800}}`, `{"schemaVersion":1,"currency":"JPY","prices":{"11":-1}}`, `{"schemaVersion":1,"currency":"JPY","prices":{"011":4800}}`, `{"schemaVersion":1,"currency":"JPY","prices":{"11":1000000001}}`, `{"schemaVersion":1,"currency":"JPY","prices":{"11":4800.5}}`} {
		t.Run(body, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "prices.json")
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			d := &Data{}
			d.SetProductPricesPath(path)
			if d.displayProductPrice("11", 123) != 123 {
				t.Fatal("invalid price accepted")
			}
		})
	}
}

func TestProductPriceSnapshotRejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.json")
	path := filepath.Join(dir, "prices.json")
	if err := os.WriteFile(target, []byte(`{"schemaVersion":1,"currency":"JPY","prices":{"11":4800}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skip(err)
	}
	d := &Data{}
	d.SetProductPricesPath(path)
	if d.displayProductPrice("11", 123) != 123 {
		t.Fatal("symlink accepted")
	}
}
