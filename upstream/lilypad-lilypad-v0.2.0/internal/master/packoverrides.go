package master

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Pack overrides mirror the lottery-shop overrides (httpapi/pools.go): each
// configured pack may be force-opened, force-closed, or carry an admin-edited
// JST wall-clock window that replaces the effective MasterRelease verdict.
// The overrides file is loaded on demand (mtime check) so hand edits and
// admin-panel writes both take effect without a restart, and the portal shim's
// ProductList path sees them immediately because the state lives in Data.
const (
	PackOverrideOpen   = "open"
	PackOverrideClosed = "closed"
	PackOverrideAuto   = "auto"
	PackOverrideWindow = "window"
	packOverrideMax    = 4096
)

// PackStatusOff marks delisted catalog items that are not on the shelf and
// carry no override — their open-ended release labels are historical, not a
// sale verdict (ShopStatus* would misleadingly report "open"/"always").
const PackStatusOff = "off"

// PackOverride is one pack's manual override. For mode "window" the bounds
// are canonicalized "YYYY-MM-DD HH:MM:SS" JST wall-clock strings; an empty
// bound means unbounded on that side. LimitedCount (0 = unset) overrides the
// payload purchase cap independent of the window mode; a record may carry
// only a LimitedCount with no window override at all.
type PackOverride struct {
	Mode         string `json:"mode"`
	OpenAt       string `json:"openAt,omitempty"`
	CloseAt      string `json:"closeAt,omitempty"`
	LimitedCount int    `json:"limitedCount,omitempty"`
}

// SetPackOverridesPath installs the overrides JSON file (called at startup
// when configured). Until set, overrides are in-memory only.
func (d *Data) SetPackOverridesPath(path string) {
	if d == nil {
		return
	}
	d.packOvMu.Lock()
	d.packOverridesPath = path
	d.packOverridesMT = time.Time{}
	d.packOvMu.Unlock()
}

// ensurePackOverrides reloads the overrides file when its mtime changed.
// Callers must hold d.packOvMu.
func (d *Data) ensurePackOverridesLocked() {
	if d.packOverridesPath == "" {
		if d.packOverrides == nil {
			d.packOverrides = map[int64]PackOverride{}
		}
		return
	}
	fi, err := os.Stat(d.packOverridesPath)
	if errors.Is(err, fs.ErrNotExist) {
		d.packOverrides = map[int64]PackOverride{}
		d.packOverridesMT = time.Time{}
		return
	}
	if err != nil {
		return
	}
	if !d.packOverridesMT.IsZero() && fi.ModTime().Equal(d.packOverridesMT) && d.packOverrides != nil {
		return
	}
	raw, err := os.ReadFile(d.packOverridesPath)
	if err != nil {
		return
	}
	var doc struct {
		Overrides map[string]PackOverride `json:"overrides"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return
	}
	parsed := make(map[int64]PackOverride, len(doc.Overrides))
	for k, v := range doc.Overrides {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			continue
		}
		switch v.Mode {
		case PackOverrideOpen, PackOverrideClosed:
			v.OpenAt, v.CloseAt = "", ""
		case PackOverrideWindow:
			o, okO := NormalizeWindowTime(v.OpenAt)
			c, okC := NormalizeWindowTime(v.CloseAt)
			if !okO && !okC {
				// 无有效窗口界：只有同时带次数覆盖才保留（降级为纯次数记录）
				if v.LimitedCount <= 0 {
					continue
				}
				v.Mode, v.OpenAt, v.CloseAt = "", "", ""
			} else {
				v.OpenAt, v.CloseAt = o, c
			}
		case "":
			// 纯次数覆盖记录（无窗口覆盖）
			if v.LimitedCount <= 0 {
				continue
			}
		default:
			continue
		}
		parsed[id] = v
	}
	d.packOverrides = parsed
	d.packOverridesMT = fi.ModTime()
}

// SetPackOverride applies one pack override and persists the overrides file.
// mode "auto" removes the override, reverting the pack to its default
// effective window.
func (d *Data) SetPackOverride(id int64, mode, openAt, closeAt string) error {
	if d == nil {
		return errors.New("master data not loaded")
	}
	switch mode {
	case PackOverrideAuto, PackOverrideOpen, PackOverrideClosed, PackOverrideWindow:
	default:
		return errors.New("invalid override mode")
	}
	ov := PackOverride{Mode: mode}
	if mode == PackOverrideWindow {
		o, okO := NormalizeWindowTime(openAt)
		c, okC := NormalizeWindowTime(closeAt)
		if !okO && !okC {
			return errors.New("openAt or closeAt required for window mode")
		}
		ov.OpenAt, ov.CloseAt = o, c
	}
	d.packOvMu.Lock()
	defer d.packOvMu.Unlock()
	if d.packOverrides == nil {
		d.packOverrides = map[int64]PackOverride{}
	}
	if mode == PackOverrideAuto {
		delete(d.packOverrides, id)
	} else {
		if len(d.packOverrides) >= packOverrideMax && d.packOverrides[id] == (PackOverride{}) {
			return errors.New("too many overrides")
		}
		// 窗口覆盖不清理已设置的次数覆盖
		ov.LimitedCount = d.packOverrides[id].LimitedCount
		d.packOverrides[id] = ov
	}
	return d.savePackOverridesLocked()
}

// SetPackLimitedCount overrides one pack's payload purchase cap
// (limited_count). count > 0 sets the cap (creating a count-only record if
// the pack has no window override); count <= 0 clears it, removing the whole
// record when no window override remains.
func (d *Data) SetPackLimitedCount(id int64, count int) error {
	if d == nil {
		return errors.New("master data not loaded")
	}
	d.packOvMu.Lock()
	defer d.packOvMu.Unlock()
	if d.packOverrides == nil {
		d.packOverrides = map[int64]PackOverride{}
	}
	ov := d.packOverrides[id]
	if count > 0 {
		if len(d.packOverrides) >= packOverrideMax && ov == (PackOverride{}) {
			return errors.New("too many overrides")
		}
		ov.LimitedCount = count
		d.packOverrides[id] = ov
	} else {
		if _, ok := d.packOverrides[id]; !ok {
			return nil
		}
		ov.LimitedCount = 0
		if ov.Mode == "" {
			delete(d.packOverrides, id)
		} else {
			d.packOverrides[id] = ov
		}
	}
	return d.savePackOverridesLocked()
}

// savePackOverridesLocked persists the overrides file atomically; callers
// hold d.packOvMu.
func (d *Data) savePackOverridesLocked() error {
	if d.packOverridesPath == "" {
		return errors.New("shopPackOverridesFile not configured")
	}
	doc := struct {
		Overrides map[string]PackOverride `json:"overrides"`
	}{Overrides: make(map[string]PackOverride, len(d.packOverrides))}
	for pid, v := range d.packOverrides {
		doc.Overrides[strconv.FormatInt(pid, 10)] = v
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.packOverridesPath), 0o755); err != nil {
		return err
	}
	tmp := d.packOverridesPath + "." + strconv.FormatInt(time.Now().UnixNano(), 10) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, d.packOverridesPath); err != nil {
		return err
	}
	d.packOverridesMT = time.Time{} // force reload on next read
	return nil
}

// activeOverrideShelfIds returns master product ids whose override currently
// puts them on the shelf: force-open, or a custom window that is open at now.
// Used to inject delisted catalog items when the admin force-opens them.
func (d *Data) activeOverrideShelfIds(now int64) []int64 {
	if d == nil {
		return nil
	}
	d.packOvMu.Lock()
	defer d.packOvMu.Unlock()
	d.ensurePackOverridesLocked()
	t := time.Unix(now, 0)
	out := make([]int64, 0, len(d.packOverrides))
	for id, ov := range d.packOverrides {
		switch ov.Mode {
		case PackOverrideOpen:
			out = append(out, id)
		case PackOverrideWindow:
			if packOverrideWindowOpen(&ov, t) {
				out = append(out, id)
			}
		}
	}
	return out
}

// packOverrideFor returns the active override for one master product id, or
// nil when none. Refreshes the file if it changed on disk.
func (d *Data) packOverrideFor(id int64) *PackOverride {
	if d == nil {
		return nil
	}
	d.packOvMu.Lock()
	defer d.packOvMu.Unlock()
	d.ensurePackOverridesLocked()
	if ov, ok := d.packOverrides[id]; ok {
		return &ov
	}
	return nil
}

// packOverrideWindowOpen classifies an override window at now, both bounds
// inclusive — the same semantics as the lottery-shop custom windows.
func packOverrideWindowOpen(ov *PackOverride, now time.Time) bool {
	open, hasOpen := ParseWindowTime(ov.OpenAt)
	closeAt, hasClose := ParseWindowTime(ov.CloseAt)
	if hasOpen && now.Before(open) {
		return false
	}
	if hasClose && now.After(closeAt) {
		return false
	}
	return true
}

// normalizeOverrideStatus classifies the effective window for display.
func normalizeOverrideStatus(ov *PackOverride, now time.Time) string {
	open, hasOpen := ParseWindowTime(ov.OpenAt)
	closeAt, hasClose := ParseWindowTime(ov.CloseAt)
	if hasOpen && now.Before(open) {
		return ShopStatusUpcoming
	}
	if hasClose && now.After(closeAt) {
		return ShopStatusEnded
	}
	if !hasOpen && !hasClose {
		return ShopStatusAlways
	}
	return ShopStatusOpen
}

// trimUnset returns s with surrounding spaces removed; empty stays empty.
func trimUnset(s string) string {
	return strings.TrimSpace(s)
}
