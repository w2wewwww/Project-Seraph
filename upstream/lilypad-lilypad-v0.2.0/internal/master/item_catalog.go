package master

import "sort"

// ItemEntry is one row of the admin item catalog. Category/subCategory expose
// the MasterItem classification so the admin UIs can group and filter the
// catalog; rarity is surfaced for display only.
type ItemEntry struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Label       string `json:"label,omitempty"`
	Category    int64  `json:"category"`
	SubCategory int64  `json:"subCategory,omitempty"`
	Rarity      int64  `json:"rarity,omitempty"`
}

// asI64 normalizes the JSON-decoded numeric shapes found in master rows.
func asI64(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int64:
		return n
	case int:
		return int64(n)
	}
	return 0
}

// ItemCatalog returns every master item (id + display name + classification),
// sorted by id — the admin UIs' item search/select data source.
func (d *Data) ItemCatalog() []ItemEntry {
	f, ok := d.File("MasterItem")
	if !ok {
		return nil
	}
	out := make([]ItemEntry, 0, len(f.Items))
	seen := map[int64]bool{}
	add := func(row Row) {
		id := asI64(row["id"])
		if id == 0 || seen[id] {
			return
		}
		name, _ := row["name"].(string)
		label, _ := row["label"].(string)
		seen[id] = true
		out = append(out, ItemEntry{
			ID:          id,
			Name:        name,
			Label:       label,
			Category:    asI64(row["category"]),
			SubCategory: asI64(row["subCategory"]),
			Rarity:      asI64(row["rarity"]),
		})
	}
	for _, row := range f.Items {
		add(row)
	}
	for _, row := range f.ByID {
		add(row)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
