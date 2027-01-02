// Package master loads decoded master game data (read-only, in RAM) and exposes
// the typed lookups the economy RPCs need. Each source file is {"items":[...]}.
// Master data is never written and never committed; it is supplied at runtime
// via the configured data directory.
package master

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Row is one master-data record.
type Row = map[string]any

// File is a loaded master file: its rows plus an id index.
type File struct {
	Name         string
	Items        []Row
	ByID         map[int64]Row
	sourceSHA256 string
	gameDocument map[string]any
	gameError    error
}

// Data is the in-memory master-data set with gacha indices precomputed.
type Data struct {
	files         map[string]*File
	fingerprint   string
	compatibility Compatibility

	lotteryByID   map[int64]Row   // MasterLottery: id -> row
	rateByGroup   map[int64][]Row // MasterLotteryRate: groupId -> rows
	rewardByGroup map[int64][]Row // MasterLotteryReward: groupId -> rows

	rewardByLabel  map[string][]Row // MasterReward: groupLabel -> rows
	releaseByLabel map[string][]Row // MasterRelease: label -> rows
	currencyByLbl  map[string]int64 // MasterCurrency: label -> id
	itemByLbl      map[string]int64 // MasterItem: label -> id
	characterByLbl map[string]int64 // MasterCharacter: label -> id
	accessoryByLbl map[string]int64 // MasterAccessory: label -> id
	badgeByLbl     map[string]int64 // MasterTitleBadge: label -> id
	badgeByMission map[string]int64 // MasterTitleBadge: missionLabel -> id
	cardByLbl      map[string]int64 // MasterCard: label -> id
	cardConvert    map[int64]cardConvert

	shopPacks     []ProductSKU      // configured pack SKUs, installed at startup (see SetShopPacks)
	productPrices productPriceCache // optional original platform-price snapshot; no wallet changes

	// shopPacksAuto enables master-data pack discovery on top of shopPacks
	// (see SetShopPacksAuto); shopPacksAutoPrice is the fallback yen price.
	shopPacksAuto      bool
	shopPacksAutoPrice int64

	// Pack overrides (force open/closed or custom window), mirrored from the
	// lottery-shop override machinery; see packoverrides.go.
	packOverridesPath string
	packOverrides     map[int64]PackOverride
	packOverridesMT   time.Time
	packOvMu          sync.Mutex

	// Event schedule overrides (force open/closed or custom window), keyed by
	// event label; see eventoverrides.go.
	eventOverrides     map[string]EventOverride
	eventOverridesPath string
	eventOverridesMT   time.Time
	eventOvMu          sync.Mutex

	exchangeOnce            sync.Once
	exchangeCatalog         []ExchangeShop
	exchangeAliases         map[string]string
	exchangeReleaseOwners   map[string][]string
	exchangeBlockedReleases map[string]bool
	exchangeOverrides       map[string]ExchangeOverride
	exchangeOverridesPath   string
	exchangeOverridesMT     time.Time
	exchangeOverridesSize   int64
	exchangeOvMu            sync.Mutex
}

// cardConvert is the style-piece a duplicate gacha card converts into.
type cardConvert struct {
	Label  string
	ItemID int64
}

// Load reads every *.json master file under dir into memory and builds indices.
func Load(dir string) (*Data, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("master: read dir %s: %w", dir, err)
	}
	d := &Data{
		files:          map[string]*File{},
		lotteryByID:    map[int64]Row{},
		rateByGroup:    map[int64][]Row{},
		rewardByGroup:  map[int64][]Row{},
		rewardByLabel:  map[string][]Row{},
		releaseByLabel: map[string][]Row{},
		currencyByLbl:  map[string]int64{},
		itemByLbl:      map[string]int64{},
		accessoryByLbl: map[string]int64{},
		badgeByLbl:     map[string]int64{},
		badgeByMission: map[string]int64{},
		cardConvert:    map[int64]cardConvert{},
	}
	identity := strings.Builder{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		f, err := loadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		name := strings.TrimSuffix(e.Name(), ".json")
		d.files[name] = f
		identity.WriteString(e.Name() + ":" + f.sourceSHA256 + "\n")
	}
	digest := sha256.Sum256([]byte(identity.String()))
	d.fingerprint = hex.EncodeToString(digest[:])
	d.loadCompatibility(dir)
	d.buildIndices()
	return d, nil
}

func loadFile(path string) (*File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("master: read %s: %w", path, err)
	}
	var doc struct {
		Items []Row `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("master: parse %s: %w", path, err)
	}
	digest := sha256.Sum256(raw)
	f := &File{Name: filepath.Base(path), Items: doc.Items, ByID: make(map[int64]Row, len(doc.Items)), sourceSHA256: hex.EncodeToString(digest[:])}
	var shape map[string]json.RawMessage
	if json.Unmarshal(raw, &shape) == nil {
		if _, game := shape["items"]; game {
			f.gameDocument, f.gameError = gameDocument(raw)
		}
	}
	for _, it := range doc.Items {
		if id, ok := num(it["id"]); ok {
			f.ByID[id] = it
		}
	}
	return f, nil
}

// Fingerprint identifies the exact JSON files loaded into this process. Changes
// on disk do not change it until a new Data instance has successfully loaded.
func (d *Data) Fingerprint() string {
	if d == nil {
		return ""
	}
	return d.fingerprint
}

func (d *Data) buildIndices() {
	if f := d.files["MasterLottery"]; f != nil {
		d.lotteryByID = f.ByID
	}
	if f := d.files["MasterLotteryRate"]; f != nil {
		for _, r := range f.Items {
			if g, ok := num(r["groupId"]); ok {
				d.rateByGroup[g] = append(d.rateByGroup[g], r)
			}
		}
	}
	if f := d.files["MasterLotteryReward"]; f != nil {
		for _, r := range f.Items {
			if g, ok := num(r["groupId"]); ok {
				d.rewardByGroup[g] = append(d.rewardByGroup[g], r)
			}
		}
	}
	if f := d.files["MasterReward"]; f != nil {
		for _, r := range f.Items {
			if lbl, ok := r["groupLabel"].(string); ok && lbl != "" {
				d.rewardByLabel[lbl] = append(d.rewardByLabel[lbl], r)
			}
		}
	}
	if f := d.files["MasterRelease"]; f != nil {
		for _, r := range f.Items {
			if lbl, _ := r["label"].(string); lbl != "" {
				d.releaseByLabel[lbl] = append(d.releaseByLabel[lbl], r)
			}
		}
	}
	if f := d.files["MasterCurrency"]; f != nil {
		for _, r := range f.Items {
			if lbl, ok := r["label"].(string); ok {
				if id, ok := num(r["id"]); ok {
					d.currencyByLbl[lbl] = id
				}
			}
		}
	}
	if f := d.files["MasterItem"]; f != nil {
		for _, r := range f.Items {
			if lbl, ok := r["label"].(string); ok && lbl != "" {
				if id, ok := num(r["id"]); ok {
					d.itemByLbl[lbl] = id
				}
			}
		}
	}
	// Mission rewards name accessories by master label, so the grant paths resolve
	// them the same way items are resolved.
	if f := d.files["MasterAccessory"]; f != nil {
		for _, r := range f.Items {
			lbl, _ := r["label"].(string)
			if lbl == "" {
				continue
			}
			if id, ok := num(r["id"]); ok {
				d.accessoryByLbl[lbl] = id
			}
		}
	}
	// Title badges are referenced two ways: the mission reward group spells out
	// "Reward.<badge label>", and the badge row names the mission that grants it.
	// The label suffix disagrees with the reward group for some badges, so the
	// mission link is the primary resolution and the label a fallback.
	if f := d.files["MasterTitleBadge"]; f != nil {
		for _, r := range f.Items {
			id, ok := num(r["id"])
			if !ok {
				continue
			}
			if lbl, _ := r["label"].(string); lbl != "" {
				d.badgeByLbl[lbl] = id
			}
			if mission, _ := r["missionLabel"].(string); mission != "" {
				d.badgeByMission[mission] = id
			}
		}
	}
	if f := d.files["MasterCard"]; f != nil {
		if d.cardConvert == nil {
			d.cardConvert = map[int64]cardConvert{}
		}
		if d.cardByLbl == nil {
			d.cardByLbl = map[string]int64{}
		}
		for id, r := range f.ByID {
			if cl, _ := r["label"].(string); cl != "" {
				d.cardByLbl[cl] = id
			}
			lbl, _ := r["masterItemLabel"].(string)
			if lbl == "" {
				continue
			}
			itemID, ok := d.itemByLbl[lbl]
			if !ok {
				continue
			}
			d.cardConvert[id] = cardConvert{Label: lbl, ItemID: itemID}
		}
	}
	// Title badge exp rewards (MasterReward category 16) name their target by
	// character label, so mission settlement resolves characters the same way
	// items and currencies are resolved.
	if f := d.files["MasterCharacter"]; f != nil {
		if d.characterByLbl == nil {
			d.characterByLbl = map[string]int64{}
		}
		for _, r := range f.Items {
			if lbl, _ := r["label"].(string); lbl != "" {
				if id, ok := num(r["id"]); ok {
					d.characterByLbl[lbl] = id
				}
			}
		}
	}
}

// File returns a loaded master file by logical name (e.g. "MasterCard").
func (d *Data) File(name string) (*File, bool) {
	f, ok := d.files[name]
	return f, ok
}

// FileCount reports how many master files were loaded.
func (d *Data) FileCount() int {
	if d == nil {
		return 0
	}
	return len(d.files)
}

// num coerces a JSON number/string into int64.
func num(v any) (int64, bool) {
	switch t := v.(type) {
	case float64:
		return int64(t), true
	case json.Number:
		n, err := t.Int64()
		return n, err == nil
	case int64:
		return t, true
	case int:
		return int64(t), true
	case string:
		if t == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(t, 10, 64)
		return n, err == nil
	default:
		return 0, false
	}
}
