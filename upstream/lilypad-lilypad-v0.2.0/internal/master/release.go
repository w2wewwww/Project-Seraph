package master

import (
	"strings"
	"time"
)

const releaseTimeLayout = "2006-01-02 15:04:05"

// masterZone is the zone MasterRelease openAt/closeAt strings are written
// in. Panel comparison against official in-game windows proved these are
// UTC wall-clock strings (02:00/01:59:59 boundaries = JST 11:00/10:59:59,
// the official 11:00 activity cadence), NOT JST as previously assumed.
var masterZone = time.UTC

// overrideZone is the zone admin-edited override windows are written in:
// official in-game (JST) wall clock, as the panel presents it.
var overrideZone = time.FixedZone("JST", 9*3600)

// IsOpened reports whether a MasterRelease label is active at now (unix seconds).
// Empty labels and "release.default" are always open. Missing rows are closed.
// Weekly labels also consult MasterReleasePeriod (local day + offset hours).
func (d *Data) IsOpened(label string, now int64) bool {
	return d.IsOpenedFor(label, now, 0, 0)
}

// IsOpenedFor is IsOpened with a platform / region filter.
// platform/region 0 on the caller means "don't care". A row with platform/region 0
// matches every caller. Non-zero values must equal (Steam=4, JP=1, AP=2, …).
func (d *Data) IsOpenedFor(label string, now int64, platform, region int64) bool {
	if d == nil || label == "" || label == "release.default" {
		return true
	}
	rows := d.releaseRows(label)
	if len(rows) == 0 {
		return false
	}
	row := rows[0]
	if plat, ok := num(row["platform"]); ok && plat != 0 && platform != 0 && plat != platform {
		return false
	}
	if reg, ok := num(row["region"]); ok && reg != 0 && region != 0 && reg != region {
		return false
	}
	t := time.Unix(now, 0).In(masterZone)
	if open, ok := parseReleaseTime(row["openAt"]); ok && t.Before(open) {
		return false
	}
	if close, ok := parseReleaseTime(row["closeAt"]); ok && t.After(close) {
		return false
	}
	return d.releasePeriodOpen(label, t)
}

// releaseRows returns the MasterRelease rows carrying label. Load builds a
// label index once; hand-constructed Data values (tests) fall back to a scan.
func (d *Data) releaseRows(label string) []Row {
	if d.releaseByLabel != nil {
		return d.releaseByLabel[label]
	}
	f, ok := d.File("MasterRelease")
	if !ok {
		return nil
	}
	var out []Row
	for _, r := range f.Items {
		if s, _ := r["label"].(string); s == label {
			out = append(out, r)
		}
	}
	return out
}

func parseReleaseTime(v any) (time.Time, bool) {
	s, _ := v.(string)
	if s == "" {
		return time.Time{}, false
	}
	// Shipped master data writes its timestamps with slashes ("2026/11/06
	// 01:59:59"); dashes are also accepted for older/fixture data.
	t, err := time.ParseInLocation(releaseTimeLayout, strings.ReplaceAll(s, "/", "-"), masterZone)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// ParseWindowTime parses an override-zone (JST) wall-clock
// "YYYY-MM-DD HH:MM:SS" (the slash separators used by shipped master data are
// accepted too). ok is false for empty or malformed input. Exported for the
// admin window overrides in httpapi. Admin-edited windows use official
// in-game (JST) wall clock, unlike the master strings (UTC).
func ParseWindowTime(s string) (time.Time, bool) {
	return parseIn(s, overrideZone)
}

// NormalizeWindowTime returns the canonical dash-separated form of an
// override-zone (JST) wall-clock string. ok is false for empty or malformed
// input.
func NormalizeWindowTime(s string) (string, bool) {
	t, ok := parseIn(strings.TrimSpace(s), overrideZone)
	if !ok {
		return "", false
	}
	return t.Format(releaseTimeLayout), true
}

// parseIn is parseReleaseTime's lenient slash/dash parsing against an
// explicit zone.
func parseIn(s string, loc *time.Location) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation(releaseTimeLayout, strings.ReplaceAll(s, "/", "-"), loc)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func (d *Data) releasePeriodOpen(label string, t time.Time) bool {
	f, ok := d.File("MasterReleasePeriod")
	if !ok {
		return true
	}
	var periods []Row
	for _, r := range f.Items {
		if s, _ := r["releaseLabel"].(string); s == label {
			periods = append(periods, r)
		}
	}
	if len(periods) == 0 {
		return true
	}
	for _, p := range periods {
		if periodMatches(p, t) {
			return true
		}
	}
	return false
}

func periodMatches(p Row, t time.Time) bool {
	week, _ := num(p["week"])
	if week == 0 {
		return true
	}
	offset, _ := num(p["offset"])
	shifted := t
	if isLocal, _ := p["isLocal"].(bool); isLocal {
		shifted = t.Add(-time.Duration(offset) * time.Hour)
	}
	bit := int64(1) << uint(shifted.Weekday()) // Sunday=0 → 1, Monday=1 → 2, …
	return week&bit != 0
}

// OpenGardenDropIDs returns garden drops whose release label is open at now.
func (d *Data) OpenGardenDropIDs(now int64) []int64 {
	if d == nil {
		return nil
	}
	f, ok := d.File("MasterGardenDropItem")
	if !ok {
		return nil
	}
	var out []int64
	for _, r := range f.Items {
		rel, _ := r["releaseLabel"].(string)
		if !d.IsOpened(rel, now) {
			continue
		}
		id, ok := num(r["id"])
		if ok {
			out = append(out, id)
		}
	}
	return out
}

// ReleaseOpenAt returns a MasterRelease row's openAt as unix seconds.
// ok is false when the label is unknown or has no openAt.
func (d *Data) ReleaseOpenAt(label string) (int64, bool) {
	if d == nil || label == "" {
		return 0, false
	}
	rows := d.releaseRows(label)
	if len(rows) == 0 {
		return 0, false
	}
	t, ok := parseReleaseTime(rows[0]["openAt"])
	if !ok {
		return 0, false
	}
	return t.Unix(), true
}
