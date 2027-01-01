package master

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"time"
)

// Event overrides mirror the pack overrides (packoverrides.go): each event
// (side / score-attack / pickup / conquest) may be force-opened, force-closed,
// or carry an admin-edited JST wall-clock window that replaces the effective
// MasterRelease verdict on every server-side consumer of the event schedule.
// The overrides file is loaded on demand (mtime check) so hand edits and
// admin-panel writes both take effect without a restart. Keyed by the event's
// master label (SideEvent.AC0001, …) — event id namespaces differ per table.
const (
	EventOverrideOpen   = "open"
	EventOverrideClosed = "closed"
	EventOverrideAuto   = "auto"
	EventOverrideWindow = "window"
	eventOverrideMax    = 4096
)

// EventOverride is one event's manual schedule override. For mode "window"
// the bounds are canonicalized "YYYY-MM-DD HH:MM:SS" JST wall-clock strings;
// an empty bound means unbounded on that side.
type EventOverride struct {
	Mode    string `json:"mode"`
	OpenAt  string `json:"openAt,omitempty"`
	CloseAt string `json:"closeAt,omitempty"`
}

// SetEventOverridesPath installs the overrides JSON file (called at startup
// when configured). Until set, overrides are in-memory only.
func (d *Data) SetEventOverridesPath(path string) {
	if d == nil {
		return
	}
	d.eventOvMu.Lock()
	d.eventOverridesPath = path
	d.eventOverridesMT = time.Time{}
	d.eventOvMu.Unlock()
}

// SetEventOverride records one event's override. mode must be one of
// auto/open/closed/window; window requires at least one bound.
func (d *Data) SetEventOverride(label, mode, openAt, closeAt string) error {
	if d == nil {
		return errors.New("master data not loaded")
	}
	if label == "" {
		return errors.New("empty event label")
	}
	ov := EventOverride{Mode: mode}
	switch mode {
	case EventOverrideAuto:
	case EventOverrideOpen, EventOverrideClosed:
	case EventOverrideWindow:
		o, okO := NormalizeWindowTime(openAt)
		c, okC := NormalizeWindowTime(closeAt)
		if !okO && !okC {
			return errors.New("openAt or closeAt required for window mode")
		}
		ov.OpenAt, ov.CloseAt = o, c
	default:
		return errors.New("unknown override mode " + mode)
	}
	d.eventOvMu.Lock()
	defer d.eventOvMu.Unlock()
	if d.eventOverrides == nil {
		d.eventOverrides = map[string]EventOverride{}
	}
	if mode == EventOverrideAuto {
		delete(d.eventOverrides, label)
	} else {
		if _, exists := d.eventOverrides[label]; !exists && len(d.eventOverrides) >= eventOverrideMax {
			return errors.New("too many overrides")
		}
		d.eventOverrides[label] = ov
	}
	return d.saveEventOverridesLocked()
}

// EventOverrideFor returns the active override for one event label, or nil
// when none. Refreshes the file if it changed on disk.
func (d *Data) EventOverrideFor(label string) *EventOverride {
	if d == nil {
		return nil
	}
	d.eventOvMu.Lock()
	defer d.eventOvMu.Unlock()
	d.ensureEventOverridesLocked()
	if ov, ok := d.eventOverrides[label]; ok {
		return &ov
	}
	return nil
}

// EventOpenWithOverride is IsOpened with the event override layer applied:
// force-open/closed wins over the MasterRelease verdict; a window override
// replaces the verdict entirely (empty bound = unbounded on that side).
func (d *Data) EventOpenWithOverride(label string, now int64) bool {
	if ov := d.EventOverrideFor(label); ov != nil {
		switch ov.Mode {
		case EventOverrideOpen:
			return true
		case EventOverrideClosed:
			return false
		case EventOverrideWindow:
			return eventOverrideWindowOpen(ov, time.Unix(now, 0))
		}
	}
	return d.IsOpened(label, now)
}

// EventEffectiveOpen combines the base MasterRelease verdict for the event's
// releaseLabel with the override keyed by the event's own label 窶・overrides
// are stored per event, while the underlying gate is the release label, so
// both keys are needed to apply the layer.
func (d *Data) EventEffectiveOpen(eventLabel, releaseLabel string, now int64) bool {
	if ov := d.EventOverrideFor(eventLabel); ov != nil {
		switch ov.Mode {
		case EventOverrideOpen:
			return true
		case EventOverrideClosed:
			return false
		case EventOverrideWindow:
			return eventOverrideWindowOpen(ov, time.Unix(now, 0))
		}
	}
	return d.IsOpened(releaseLabel, now)
}

// EventOpenWithOverrideFor applies an explicit override to a release label.
// Used for bound rows (exchange shops) that inherit another event's override.
func (d *Data) EventOpenWithOverrideFor(ov *EventOverride, releaseLabel string, now int64) bool {
	if ov != nil {
		switch ov.Mode {
		case EventOverrideOpen:
			return true
		case EventOverrideClosed:
			return false
		case EventOverrideWindow:
			return eventOverrideWindowOpen(ov, time.Unix(now, 0))
		}
	}
	return d.IsOpened(releaseLabel, now)
}

// ensureEventOverrides reloads the overrides file when its mtime changed.
// Callers must hold d.eventOvMu.
func (d *Data) ensureEventOverridesLocked() {
	if d.eventOverridesPath == "" {
		if d.eventOverrides == nil {
			d.eventOverrides = map[string]EventOverride{}
		}
		return
	}
	fi, err := os.Stat(d.eventOverridesPath)
	if errors.Is(err, fs.ErrNotExist) {
		d.eventOverrides = map[string]EventOverride{}
		d.eventOverridesMT = time.Time{}
		return
	}
	if err != nil {
		return
	}
	if !d.eventOverridesMT.IsZero() && fi.ModTime().Equal(d.eventOverridesMT) && d.eventOverrides != nil {
		return
	}
	raw, err := os.ReadFile(d.eventOverridesPath)
	if err != nil {
		return
	}
	var doc struct {
		Overrides map[string]EventOverride `json:"overrides"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return
	}
	d.eventOverrides = doc.Overrides
	if d.eventOverrides == nil {
		d.eventOverrides = map[string]EventOverride{}
	}
	d.eventOverridesMT = fi.ModTime()
}

// saveEventOverridesLocked persists the overrides file atomically; callers
// hold d.eventOvMu.
func (d *Data) saveEventOverridesLocked() error {
	if d.eventOverridesPath == "" {
		return errors.New("eventOverridesFile not configured")
	}
	doc := struct {
		Overrides map[string]EventOverride `json:"overrides"`
	}{Overrides: make(map[string]EventOverride, len(d.eventOverrides))}
	for label, v := range d.eventOverrides {
		doc.Overrides[label] = v
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(eventOverrideDir(d.eventOverridesPath), 0o755); err != nil {
		return err
	}
	tmp := d.eventOverridesPath + "." + strconv.FormatInt(time.Now().UnixNano(), 10) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, d.eventOverridesPath); err != nil {
		return err
	}
	d.eventOverridesMT = time.Time{} // force reload on next read
	return nil
}

// eventOverrideDir is filepath.Dir without importing path/filepath for one call.
func eventOverrideDir(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' || path[i] == '\\' {
			return path[:i]
		}
	}
	return "."
}

// eventOverrideWindowOpen classifies an override window at now, both bounds
// inclusive — the same semantics as the pack custom windows.
func eventOverrideWindowOpen(ov *EventOverride, now time.Time) bool {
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
