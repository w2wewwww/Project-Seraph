package master

import (
	"encoding/json"
	"io"
	"os"
	"strconv"
	"sync"
)

// Product prices belong to the platform catalog, not to the paid-quartz
// quantity in MasterGamelibProduct. This optional, offline snapshot changes
// only the quoted JPY price. It never changes a wallet, grant or purchase cap.
type productPriceCache struct {
	mu     sync.Mutex
	path   string
	file   os.FileInfo
	prices map[string]int64
}

func (d *Data) SetProductPricesPath(path string) {
	if d == nil {
		return
	}
	c := &d.productPrices
	c.mu.Lock()
	defer c.mu.Unlock()
	c.path, c.file, c.prices = path, nil, nil
}

func (d *Data) displayProductPrice(id string, original int64) int64 {
	if d == nil {
		return original
	}
	c := &d.productPrices
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.path == "" {
		return original
	}
	info, err := os.Lstat(c.path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<20 {
		c.file, c.prices = nil, nil
		return original
	}
	if c.file == nil || !os.SameFile(info, c.file) || !info.ModTime().Equal(c.file.ModTime()) || info.Size() != c.file.Size() {
		c.file, c.prices = info, nil
		f, err := os.Open(c.path)
		if err != nil {
			return original
		}
		after, statErr := f.Stat()
		if statErr != nil || !os.SameFile(info, after) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			f.Close()
			return original
		}
		body, readErr := io.ReadAll(io.LimitReader(f, (1<<20)+1))
		f.Close()
		var document struct {
			SchemaVersion int              `json:"schemaVersion"`
			Currency      string           `json:"currency"`
			Prices        map[string]int64 `json:"prices"`
		}
		if readErr != nil || len(body) > 1<<20 || json.Unmarshal(body, &document) != nil || document.SchemaVersion != 1 || document.Currency != "JPY" || document.Prices == nil || len(document.Prices) > 4096 {
			return original
		}
		for key, price := range document.Prices {
			n, err := strconv.ParseInt(key, 10, 64)
			if err != nil || n <= 0 || strconv.FormatInt(n, 10) != key || price <= 0 || price > 1000000000 {
				return original
			}
		}
		c.prices = document.Prices
	}
	if price := c.prices[id]; price > 0 {
		return price
	}
	return original
}
