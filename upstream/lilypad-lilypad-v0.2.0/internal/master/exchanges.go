package master

import (
	"sort"
	"strings"
	"time"
)

// ExchangeShop describes one non-Satsuki MasterShop. Limited exchanges and
// lottery point exchanges retain their own schedule rather than inheriting an
// activity or a lottery override. Item ownership is used only for time gates;
// purchase costs, stock, progress conditions and rewards remain client-owned.
type ExchangeShop struct {
	ID             int64             `json:"id"`
	Label          string            `json:"label"`
	Name           string            `json:"name"`
	Kind           string            `json:"kind"`
	LimitedLabel   string            `json:"limitedLabel,omitempty"`
	Related        string            `json:"related,omitempty"`
	CurrencyLabel  string            `json:"currencyLabel,omitempty"`
	CurrencyName   string            `json:"currencyName,omitempty"`
	UIType         int64             `json:"uiType"`
	BlockerLabel   string            `json:"blockerLabel,omitempty"`
	ReleaseLabel   string            `json:"releaseLabel"`
	ShopPeriod     string            `json:"shopPeriod,omitempty"`
	ReleaseLabels  []string          `json:"releaseLabels"`
	ItemLabels     []string          `json:"itemLabels"`
	ItemCount      int               `json:"itemCount"`
	OfficialWindow ReleaseWindowInfo `json:"officialWindow"`
	OfficialOpen   bool              `json:"officialOpen"`
	Window         ReleaseWindowInfo `json:"window"`
	Override       *ExchangeOverride `json:"override,omitempty"`
	Status         string            `json:"status"`
	EffectiveOpen  bool              `json:"effectiveOpen"`
}

type ExchangeReleaseOverride struct {
	Label    string           `json:"label"`
	Override ExchangeOverride `json:"override"`
}

func exchangeString(row Row, key string) string {
	s, _ := row[key].(string)
	return s
}

func exchangeStrings(v any) []string {
	var out []string
	switch values := v.(type) {
	case []any:
		for _, value := range values {
			if s, ok := value.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, values...)
	}
	return out
}

func addExchangeLabel(labels []string, label string) []string {
	if label == "" {
		return labels
	}
	for _, existing := range labels {
		if existing == label {
			return labels
		}
	}
	return append(labels, label)
}

func (d *Data) buildExchangeCatalog() {
	d.exchangeAliases = map[string]string{}
	d.exchangeReleaseOwners = map[string][]string{}
	d.exchangeBlockedReleases = map[string]bool{}
	addReleaseOwner := func(release, owner string) {
		if release == "" || release == "release.default" {
			return
		}
		if owner == "" {
			d.exchangeBlockedReleases[release] = true
			return
		}
		d.exchangeReleaseOwners[release] = addExchangeLabel(d.exchangeReleaseOwners[release], owner)
	}
	limited := map[string]Row{}
	side := map[string]Row{}
	lottery := map[int64]Row{}
	if f, ok := d.File("MasterLimitedExchangeShop"); ok {
		for _, row := range f.Items {
			owner := exchangeString(row, "masterShopId")
			limited[owner] = row
			addReleaseOwner(exchangeString(row, "releaseLabel"), owner)
			addReleaseOwner(exchangeString(row, "shopPeriod"), owner)
		}
	}
	if f, ok := d.File("MasterSideEvent"); ok {
		for _, row := range f.Items {
			side[exchangeString(row, "limitedExchangeShopLabel")] = row
		}
	}
	if f, ok := d.File("MasterLotteryShop"); ok {
		for _, row := range f.Items {
			id, _ := num(row["masterShopId"])
			lottery[id] = row
		}
	}
	shopItems := map[string][]string{}
	itemOwners := map[string][]string{}
	if f, ok := d.File("MasterShopItem"); ok {
		for _, row := range f.Items {
			label := exchangeString(row, "label")
			for _, owner := range exchangeStrings(row["masterShopLabelList"]) {
				shopItems[owner] = addExchangeLabel(shopItems[owner], label)
				itemOwners[label] = addExchangeLabel(itemOwners[label], owner)
			}
		}
	}
	if f, ok := d.File("MasterShop"); ok {
		for _, row := range f.Items {
			label := exchangeString(row, "label")
			// Record every shop, including NPC and invalid catalogue rows, so
			// their shared releases cannot be globally overridden by an exchange.
			addReleaseOwner(exchangeString(row, "releaseLabel"), label)
			for _, item := range exchangeStrings(row["masterShopItemLabelList"]) {
				shopItems[label] = addExchangeLabel(shopItems[label], item)
				itemOwners[item] = addExchangeLabel(itemOwners[item], label)
			}
		}
		for _, row := range f.Items {
			if isSatsuki, _ := row["isSatsukiShop"].(bool); isSatsuki {
				continue
			}
			label := exchangeString(row, "label")
			id, _ := num(row["id"])
			if label == "" || id == 0 {
				continue
			}
			typeID, _ := num(row["exchangeShopUIType"])
			shop := ExchangeShop{ID: id, Label: label, Name: exchangeString(row, "name"), Kind: "regular",
				UIType: typeID, BlockerLabel: exchangeString(row, "masterBlockerLabel"), ReleaseLabel: exchangeString(row, "releaseLabel"), ItemLabels: shopItems[label]}
			shop.ReleaseLabels = addExchangeLabel(shop.ReleaseLabels, shop.ReleaseLabel)
			if pool, ok := lottery[id]; ok {
				shop.Kind = "lottery"
				shop.Related = exchangeString(pool, "label")
				if name := exchangeString(pool, "name"); name != "" && (shop.Name == "" || shop.Name == label) {
					shop.Name = name
				}
			}
			if lim, ok := limited[label]; ok {
				shop.Kind = "limited"
				shop.LimitedLabel = exchangeString(lim, "label")
				shop.ShopPeriod = exchangeString(lim, "shopPeriod")
				shop.ReleaseLabel = exchangeString(lim, "releaseLabel")
				shop.ReleaseLabels = addExchangeLabel(shop.ReleaseLabels, shop.ReleaseLabel)
				shop.ReleaseLabels = addExchangeLabel(shop.ReleaseLabels, shop.ShopPeriod)
				if name := exchangeString(lim, "name"); name != "" {
					shop.Name = name
				}
				if parent, ok := side[shop.LimitedLabel]; ok {
					shop.Related = exchangeString(parent, "label")
					if name := exchangeString(parent, "name"); name != "" {
						shop.Name = name
					}
				}
				d.exchangeAliases[shop.LimitedLabel] = label
			}
			shop.CurrencyLabel = exchangeString(row, "consumeMasterCurrencyLabel")
			if shop.CurrencyLabel == "" {
				shop.CurrencyLabel = exchangeString(row, "consumeMasterItemLabel")
			}
			shop.CurrencyName = shop.CurrencyLabel
			for _, file := range []string{"MasterCurrency", "MasterItem"} {
				if f, ok := d.File(file); ok {
					for _, currency := range f.Items {
						if exchangeString(currency, "label") == shop.CurrencyLabel {
							if name := exchangeString(currency, "name"); name != "" {
								shop.CurrencyName = name
							}
							break
						}
					}
				}
			}
			sort.Strings(shop.ItemLabels)
			shop.ItemCount = len(shop.ItemLabels)
			d.exchangeCatalog = append(d.exchangeCatalog, shop)
			d.exchangeAliases[label] = label
			for _, release := range shop.ReleaseLabels {
				addReleaseOwner(release, label)
			}
		}
	}
	if f, ok := d.File("MasterShopItem"); ok {
		for _, row := range f.Items {
			release := exchangeString(row, "releaseLabel")
			if release == "" || release == "release.default" {
				continue
			}
			owners := itemOwners[exchangeString(row, "label")]
			if len(owners) == 0 {
				d.exchangeBlockedReleases[release] = true
			}
			for _, owner := range owners {
				addReleaseOwner(release, owner)
			}
		}
	}
	// Shared NPC/unknown-owner goods are not an exchange-only time gate. Keep
	// their native behavior while retaining the full item count for the panel.
	for i := range d.exchangeCatalog {
		items := make([]string, 0, len(d.exchangeCatalog[i].ItemLabels))
		for _, item := range d.exchangeCatalog[i].ItemLabels {
			managed := true
			for _, owner := range itemOwners[item] {
				if _, known := d.exchangeAliases[owner]; !known {
					managed = false
					break
				}
			}
			if managed {
				items = append(items, item)
			}
		}
		d.exchangeCatalog[i].ItemLabels = items
	}
	// Do not modify a shared release used by stories, lotteries or other game
	// systems. Shop-instance gates still support independent overrides.
	var blockSharedRelease func(any)
	blockSharedRelease = func(value any) {
		switch value := value.(type) {
		case string:
			if len(d.exchangeReleaseOwners[value]) > 0 {
				d.exchangeBlockedReleases[value] = true
			}
		case []any:
			for _, entry := range value {
				blockSharedRelease(entry)
			}
		case []string:
			for _, entry := range value {
				blockSharedRelease(entry)
			}
		case map[string]any:
			for _, entry := range value {
				blockSharedRelease(entry)
			}
		}
	}
	for name, file := range d.files {
		if name == "MasterRelease" || name == "MasterReleasePeriod" || name == "MasterShop" ||
			name == "MasterShopItem" || name == "MasterLimitedExchangeShop" {
			continue
		}
		for _, row := range file.Items {
			for _, value := range row {
				blockSharedRelease(value)
			}
		}
	}
	sort.Slice(d.exchangeCatalog, func(i, j int) bool { return d.exchangeCatalog[i].ID < d.exchangeCatalog[j].ID })
}

// ExchangeShopLabel resolves only a known exchange master identity.
func (d *Data) ExchangeShopLabel(label string) (string, bool) {
	if d == nil {
		return "", false
	}
	d.exchangeOnce.Do(d.buildExchangeCatalog)
	canonical, ok := d.exchangeAliases[label]
	return canonical, ok
}

// ExchangeShops returns schedule copies for one consistent override snapshot.
func (d *Data) ExchangeShops(now int64) ([]ExchangeShop, []ExchangeReleaseOverride, error) {
	d.exchangeOnce.Do(d.buildExchangeCatalog)
	overrides, err := d.exchangeOverridesSnapshot()
	if err != nil {
		return nil, nil, err
	}
	out := make([]ExchangeShop, 0, len(d.exchangeCatalog))
	for _, base := range d.exchangeCatalog {
		shop := base
		shop.ReleaseLabels = append([]string{}, base.ReleaseLabels...)
		shop.ItemLabels = append([]string{}, base.ItemLabels...)
		shop.OfficialWindow, shop.OfficialOpen, shop.Status = d.exchangeOfficialWindow(base.ReleaseLabels, now)
		shop.Window, shop.EffectiveOpen = shop.OfficialWindow, shop.OfficialOpen
		if ov, ok := overrides[base.Label]; ok {
			shop.Override = &ov
			shop.EffectiveOpen = exchangeOverrideOpen(ov, now)
			shop.Window = exchangeOverrideWindow(ov)
			shop.Status = exchangeWindowStatus(shop.Window, shop.EffectiveOpen, now)
		}
		out = append(out, shop)
	}
	releases := make([]ExchangeReleaseOverride, 0)
	for label, owners := range d.exchangeReleaseOwners {
		if label == "" || label == "release.default" || d.exchangeBlockedReleases[label] || len(owners) == 0 {
			continue
		}
		first, ok := overrides[owners[0]]
		if _, managed := d.exchangeAliases[owners[0]]; !ok || !managed {
			continue
		}
		same := true
		for _, owner := range owners[1:] {
			if _, managed := d.exchangeAliases[owner]; !managed {
				same = false
				break
			}
			if ov, exists := overrides[owner]; !exists || ov != first {
				same = false
				break
			}
		}
		if same {
			releases = append(releases, ExchangeReleaseOverride{Label: label, Override: first})
		}
	}
	sort.Slice(releases, func(i, j int) bool { return releases[i].Label < releases[j].Label })
	return out, releases, nil
}

func (d *Data) exchangeOfficialWindow(labels []string, now int64) (ReleaseWindowInfo, bool, string) {
	window := ReleaseWindowInfo{Found: true}
	open := true
	for _, label := range labels {
		if label == "" || label == "release.default" {
			continue
		}
		own := d.ReleaseWindow(label)
		window.Found = window.Found && own.Found
		if own.OpenUnix > window.OpenUnix {
			window.OpenUnix = own.OpenUnix
		}
		if own.CloseUnix > 0 && (window.CloseUnix == 0 || own.CloseUnix < window.CloseUnix) {
			window.CloseUnix = own.CloseUnix
		}
		open = open && d.IsOpened(label, now)
	}
	window.OpenAt = exchangeJST(window.OpenUnix)
	window.CloseAt = exchangeJST(window.CloseUnix)
	return window, open, exchangeWindowStatus(window, open, now)
}

func exchangeJST(unix int64) string {
	if unix == 0 {
		return ""
	}
	return time.Unix(unix, 0).In(overrideZone).Format(releaseTimeLayout)
}

func exchangeWindowStatus(window ReleaseWindowInfo, open bool, now int64) string {
	if !window.Found {
		return "missing"
	}
	if open {
		if window.OpenUnix == 0 && window.CloseUnix == 0 {
			return "always"
		}
		return "open"
	}
	if window.OpenUnix > 0 && now < window.OpenUnix {
		return "upcoming"
	}
	if window.CloseUnix > 0 && now > window.CloseUnix {
		return "ended"
	}
	return "closed"
}

func exchangeOverrideWindow(ov ExchangeOverride) ReleaseWindowInfo {
	window := ReleaseWindowInfo{Found: true, OpenAt: ov.OpenAt, CloseAt: ov.CloseAt}
	if t, ok := ParseWindowTime(ov.OpenAt); ok {
		window.OpenUnix = t.Unix()
	}
	if t, ok := ParseWindowTime(ov.CloseAt); ok {
		window.CloseUnix = t.Unix()
	}
	return window
}

func exchangeOverrideOpen(ov ExchangeOverride, now int64) bool {
	switch ov.Mode {
	case EventOverrideOpen:
		return true
	case EventOverrideClosed:
		return false
	case EventOverrideWindow:
		return eventOverrideWindowOpen(&ov, time.Unix(now, 0))
	}
	return false
}

func validExchangeLabel(label string) bool {
	return label != "" && len(label) <= 256 && strings.TrimSpace(label) == label
}
