package sdkgateway

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// catalogRows reads only a fixed table inside this gateway's prepared instance.
// Master files are public inputs, unlike the private identity registry.
func (g *Gateway) catalogRows(table string) ([]map[string]json.RawMessage, error) {
	name := filepath.Join("master", table+".json")
	if g.settings.instanceRoot == "" || rejectSymlinkWithin(g.settings.instanceRoot, filepath.Join(g.settings.instanceRoot, name)) != nil {
		return nil, errors.New("catalog master path unavailable")
	}
	root, err := os.OpenRoot(g.settings.instanceRoot)
	if err != nil {
		return nil, errors.New("catalog instance unavailable")
	}
	defer root.Close()
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("catalog master file invalid")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|noFollowFlag, 0)
	if err != nil {
		return nil, errors.New("catalog master file unavailable")
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, errors.New("catalog master file changed")
	}
	body, err := io.ReadAll(io.LimitReader(f, maxSDKResponse+1))
	var doc struct {
		Items []map[string]json.RawMessage `json:"items"`
	}
	if err != nil || len(body) > maxSDKResponse || strictJSON(body, &doc, false) != nil || doc.Items == nil || len(doc.Items) > 100000 {
		return nil, errors.New("catalog master document invalid")
	}
	return doc.Items, nil
}

func (g *Gateway) androidProductIDs() (map[string]string, map[string]bool, error) {
	rows, err := g.catalogRows("MasterGamelibProduct")
	if err != nil {
		return nil, nil, err
	}
	aliases, subscriptions := map[string]string{}, map[string]bool{}
	for _, row := range rows {
		var id int64
		var label string
		if json.Unmarshal(row["id"], &id) != nil || id <= 0 || json.Unmarshal(row["label"], &label) != nil || !strings.HasPrefix(label, "com.heavenburnsred.") {
			continue
		}
		if !printableASCII(label, 1, 256) {
			return nil, nil, errors.New("invalid Android product label")
		}
		key := strconv.FormatInt(id, 10)
		if old, exists := aliases[key]; exists && old != label {
			return nil, nil, errors.New("ambiguous Android product identity")
		}
		aliases[key], aliases[label] = label, label
	}
	rows, err = g.catalogRows("MasterSubscription")
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		var kind int64
		var product string
		if json.Unmarshal(row["subscriptionType"], &kind) != nil || kind < 1 || kind > 2 || json.Unmarshal(row["productId"], &product) != nil || !strings.HasPrefix(product, "com.heavenburnsred.subscription.") {
			continue
		}
		if !printableASCII(product, 1, 256) {
			return nil, nil, errors.New("invalid Android subscription identity")
		}
		// These are the upstream's two synthetic Steam pass IDs. Their Android
		// identities come from the instance's actual typed subscription master.
		key := strconv.FormatInt(115094000+kind, 10)
		if old, exists := aliases[key]; exists && old != product {
			return nil, nil, errors.New("ambiguous Android subscription identity")
		}
		aliases[key], aliases[product] = product, product
		subscriptions[product] = true
	}
	return aliases, subscriptions, nil
}

func (g *Gateway) adaptProductList(output map[string]json.RawMessage, subscriptionOnly bool) error {
	var entry map[string]json.RawMessage
	var products []map[string]json.RawMessage
	if strictJSON(output["entry"], &entry, false) != nil || strictJSON(entry["products"], &products, false) != nil || products == nil || len(products) > 4096 {
		return errors.New("invalid product list")
	}
	aliases, subscriptions, err := g.androidProductIDs()
	if err != nil {
		return err
	}
	adapted := make([]map[string]json.RawMessage, 0, len(products))
	seen := map[string]bool{}
	for _, product := range products {
		var id string
		if json.Unmarshal(product["product_id"], &id) != nil || aliases[id] == "" {
			return errors.New("product absent from Android master")
		}
		id = aliases[id]
		if seen[id] {
			return errors.New("duplicate Android product")
		}
		seen[id] = true
		if subscriptions[id] != subscriptionOnly {
			continue
		}
		product["product_id"], _ = json.Marshal(id)
		adapted = append(adapted, product)
	}
	entry["products"], err = json.Marshal(adapted)
	if err != nil {
		return err
	}
	output["entry"], err = json.Marshal(entry)
	return err
}
