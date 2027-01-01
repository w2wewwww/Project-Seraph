package master

import (
	"sort"
	"time"
)

// Status values reported by LotteryShopStatuses.
const (
	ShopStatusAlways   = "always"   // release row has no time bound at all
	ShopStatusOpen     = "open"     // inside the MasterRelease window
	ShopStatusUpcoming = "upcoming" // openAt is in the future
	ShopStatusEnded    = "ended"    // closeAt is in the past
	ShopStatusPeriod   = "period"   // window ok, weekday period closed now
	ShopStatusMissing  = "missing"  // label has no MasterRelease row (closed)
)

// LotteryShopStatus is one MasterLotteryShop row plus its official
// availability at an instant, derived from the MasterRelease window (and,
// for the few labels that have one, the MasterReleasePeriod weekday gate).
type LotteryShopStatus struct {
	ID           int64
	Label        string
	Name         string
	ReleaseLabel string
	OpenAt       string // raw master strings, JST wall clock; "" = unbounded
	CloseAt      string
	Status       string
	Open         bool
}

// LotteryShopStatuses returns every MasterLotteryShop row classified at now
// (unix seconds), sorted by id.
func (d *Data) LotteryShopStatuses(now int64) []LotteryShopStatus {
	if d == nil {
		return nil
	}
	f, ok := d.File("MasterLotteryShop")
	if !ok {
		return nil
	}
	t := time.Unix(now, 0).In(masterZone)
	out := make([]LotteryShopStatus, 0, len(f.Items))
	for _, r := range f.Items {
		id, ok := num(r["id"])
		if !ok {
			continue
		}
		lbl, _ := r["label"].(string)
		name, _ := r["name"].(string)
		rel, _ := r["releaseLabel"].(string)
		st := LotteryShopStatus{ID: id, Label: lbl, Name: name, ReleaseLabel: rel}
		st.Status, st.Open = d.shopAvailability(rel, t, &st)
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// OpenLotteryShopIDs returns the shop ids the official release windows mark
// open at now, ascending.
func (d *Data) OpenLotteryShopIDs(now int64) []int64 {
	statuses := d.LotteryShopStatuses(now)
	out := make([]int64, 0, len(statuses))
	for _, s := range statuses {
		if s.Open {
			out = append(out, s.ID)
		}
	}
	return out
}

// shopAvailability is IsOpenedFor relabeled with the reason a shop is closed,
// filling raw window strings into st for display.
func (d *Data) shopAvailability(rel string, t time.Time, st *LotteryShopStatus) (string, bool) {
	if rel == "" || rel == "release.default" {
		return ShopStatusAlways, true
	}
	rows := d.releaseRows(rel)
	if len(rows) == 0 {
		return ShopStatusMissing, false
	}
	row := rows[0]
	if st != nil {
		st.OpenAt, _ = row["openAt"].(string)
		st.CloseAt, _ = row["closeAt"].(string)
	}
	open, hasOpen := parseReleaseTime(row["openAt"])
	close, hasClose := parseReleaseTime(row["closeAt"])
	if hasOpen && t.Before(open) {
		return ShopStatusUpcoming, false
	}
	if hasClose && t.After(close) {
		return ShopStatusEnded, false
	}
	if !d.releasePeriodOpen(rel, t) {
		return ShopStatusPeriod, false
	}
	if !hasOpen && !hasClose {
		return ShopStatusAlways, true
	}
	return ShopStatusOpen, true
}
