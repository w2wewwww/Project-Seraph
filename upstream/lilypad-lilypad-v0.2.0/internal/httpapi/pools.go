package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"lilypad/internal/master"
)

// poolRefreshTTL bounds how stale the computed auto lottery-shop list may get.
// Gacha windows end on the hour/second, so ten seconds is well within the
// official feel while keeping envelope assembly allocation-free.
const poolRefreshTTL = 10 * time.Second

// lotteryShopIDs is the shop id list served to the client (the gacha UI only
// renders these). In auto mode it is derived from MasterLotteryShop release
// windows, replaced by any custom admin windows and adjusted by the
// force-open/closed overrides; otherwise it is the static config allowlist.
func (s *Server) lotteryShopIDs(contexts ...context.Context) []int {
	if !s.poolsAuto || s.master == nil {
		return s.lotteryShop
	}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	ctx := context.Background()
	if len(contexts) > 0 {
		ctx = contexts[0]
	}
	clock := s.clockSnapshot(ctx)
	if time.Since(s.poolsAt) >= poolRefreshTTL || s.poolsClockRevision != clock.Revision {
		s.refreshPoolsLocked(clock.Now, clock.Revision)
	}
	return s.pools
}

// refreshPoolsLocked recomputes the effective auto list and must be held
// under s.poolMu.
func (s *Server) refreshPoolsLocked(now time.Time, revisions ...uint64) {
	s.poolsAt = time.Now()
	s.poolsClockRevision = s.clock.Snapshot().Revision
	if len(revisions) > 0 {
		s.poolsClockRevision = revisions[0]
	}
	if err := s.loadOverridesLocked(); err != nil {
		s.log.Warn("lottery overrides reload failed", "err", err)
	}
	set := map[int64]bool{}
	for _, id := range s.master.OpenLotteryShopIDs(now.Unix()) {
		set[id] = true
	}
	// A custom window replaces the official release verdict for that shop.
	for id, w := range s.poolWindows {
		_, open := windowVerdict(w, now)
		set[id] = open
	}
	// Forced open/closed outranks even a custom window.
	for id, mode := range s.poolOverrides {
		switch mode {
		case overrideOpen:
			set[id] = true
		case overrideClosed:
			set[id] = false
		}
	}
	out := make([]int, 0, len(set))
	for id, on := range set {
		if on {
			out = append(out, int(id))
		}
	}
	sort.Ints(out)
	s.pools = out
}

const (
	overrideOpen    = "open"
	overrideClosed  = "closed"
	overrideAuto    = "auto"
	overrideWindow  = "window"
	poolOverrideMax = 4096
)

// poolWindow replaces one shop's official MasterRelease window with an
// admin-edited JST wall-clock range. An empty bound means unbounded on that
// side; the set path requires at least one bound. Stored values are
// canonicalized to "2006-01-02 15:04:05".
type poolWindow struct {
	OpenAt  string `json:"openAt"`
	CloseAt string `json:"closeAt"`
}

// normalizeWindow validates raw admin time strings. Each bound must either be
// empty (unbounded) or parse as a JST wall-clock time; at least one bound is
// required, because a fully unbounded "window" means "no override" (use auto).
func normalizeWindow(openAt, closeAt string) (poolWindow, error) {
	var w poolWindow
	if v := strings.TrimSpace(openAt); v != "" {
		n, ok := master.NormalizeWindowTime(v)
		if !ok {
			return w, fmt.Errorf("invalid openAt time %q (want 2006-01-02 15:04:05, JST)", v)
		}
		w.OpenAt = n
	}
	if v := strings.TrimSpace(closeAt); v != "" {
		n, ok := master.NormalizeWindowTime(v)
		if !ok {
			return w, fmt.Errorf("invalid closeAt time %q (want 2006-01-02 15:04:05, JST)", v)
		}
		w.CloseAt = n
	}
	if w.OpenAt == "" && w.CloseAt == "" {
		return w, errors.New("openAt or closeAt required for window mode")
	}
	return w, nil
}

// windowVerdict classifies a custom window at t the same way the master
// package classifies official windows: both bounds inclusive.
func windowVerdict(w poolWindow, t time.Time) (string, bool) {
	open, hasOpen := master.ParseWindowTime(w.OpenAt)
	closeAt, hasClose := master.ParseWindowTime(w.CloseAt)
	if hasOpen && t.Before(open) {
		return master.ShopStatusUpcoming, false
	}
	if hasClose && t.After(closeAt) {
		return master.ShopStatusEnded, false
	}
	if !hasOpen && !hasClose {
		return master.ShopStatusAlways, true
	}
	return master.ShopStatusOpen, true
}

// loadOverridesLocked reads the overrides JSON when its mtime changed.
func (s *Server) loadOverridesLocked() error {
	if s.poolOverridesPath == "" {
		if s.poolOverrides == nil {
			s.poolOverrides = map[int64]string{}
		}
		if s.poolWindows == nil {
			s.poolWindows = map[int64]poolWindow{}
		}
		return nil
	}
	fi, err := os.Stat(s.poolOverridesPath)
	if errors.Is(err, fs.ErrNotExist) {
		s.poolOverrides = map[int64]string{}
		s.poolWindows = map[int64]poolWindow{}
		s.poolOverridesMT = time.Time{}
		return nil
	}
	if err != nil {
		return err
	}
	if !s.poolOverridesMT.IsZero() && fi.ModTime().Equal(s.poolOverridesMT) && s.poolOverrides != nil && s.poolWindows != nil {
		return nil
	}
	raw, err := os.ReadFile(s.poolOverridesPath)
	if err != nil {
		return err
	}
	var doc struct {
		Overrides map[string]string     `json:"overrides"`
		Windows   map[string]poolWindow `json:"windows"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	parsed := make(map[int64]string, len(doc.Overrides))
	for k, v := range doc.Overrides {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			continue
		}
		if v != overrideOpen && v != overrideClosed {
			continue
		}
		parsed[id] = v
	}
	// Hand-edited windows are revalidated on load; entries with an unparsable
	// bound or no bound at all are dropped rather than half-applied.
	parsedW := make(map[int64]poolWindow, len(doc.Windows))
	for k, v := range doc.Windows {
		id, err := strconv.ParseInt(k, 10, 64)
		if err != nil {
			continue
		}
		w, err := normalizeWindow(v.OpenAt, v.CloseAt)
		if err != nil {
			continue
		}
		parsedW[id] = w
	}
	s.poolOverrides = parsed
	s.poolWindows = parsedW
	s.poolOverridesMT = fi.ModTime()
	return nil
}

// setPoolOverride applies an override and persists the overrides file. A shop
// carries at most one kind of override: force open/closed, or a custom window
// (which replaces the official release window). mode "auto" removes both,
// reverting the shop to the default MasterRelease window.
func (s *Server) setPoolOverride(id int64, mode, openAt, closeAt string) ([]int, error) {
	switch mode {
	case overrideAuto, overrideOpen, overrideClosed, overrideWindow:
	default:
		return nil, errors.New("invalid override mode")
	}
	var win poolWindow
	if mode == overrideWindow {
		var err error
		if win, err = normalizeWindow(openAt, closeAt); err != nil {
			return nil, err
		}
	}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	if s.poolOverrides == nil {
		s.poolOverrides = map[int64]string{}
	}
	if s.poolWindows == nil {
		s.poolWindows = map[int64]poolWindow{}
	}
	switch mode {
	case overrideAuto:
		delete(s.poolOverrides, id)
		delete(s.poolWindows, id)
	case overrideWindow:
		if len(s.poolWindows) >= poolOverrideMax && s.poolWindows[id] == (poolWindow{}) {
			return nil, errors.New("too many overrides")
		}
		s.poolWindows[id] = win
		delete(s.poolOverrides, id)
	default:
		if len(s.poolOverrides) >= poolOverrideMax && s.poolOverrides[id] == "" {
			return nil, errors.New("too many overrides")
		}
		s.poolOverrides[id] = mode
		delete(s.poolWindows, id)
	}
	if err := s.saveOverridesLocked(); err != nil {
		return nil, err
	}
	clock := s.clock.Snapshot()
	s.refreshPoolsLocked(clock.Now, clock.Revision)
	out := append([]int(nil), s.pools...)
	return out, nil
}

func (s *Server) saveOverridesLocked() error {
	if s.poolOverridesPath == "" {
		return errors.New("lotteryShopOverridesFile not configured")
	}
	doc := struct {
		Overrides map[string]string     `json:"overrides"`
		Windows   map[string]poolWindow `json:"windows,omitempty"`
	}{Overrides: make(map[string]string, len(s.poolOverrides))}
	for id, mode := range s.poolOverrides {
		doc.Overrides[strconv.FormatInt(id, 10)] = mode
	}
	if len(s.poolWindows) > 0 {
		doc.Windows = make(map[string]poolWindow, len(s.poolWindows))
		for id, w := range s.poolWindows {
			doc.Windows[strconv.FormatInt(id, 10)] = w
		}
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.poolOverridesPath), 0o755); err != nil {
		return err
	}
	tmp := s.poolOverridesPath + "." + strconv.FormatInt(time.Now().UnixNano(), 10) + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.poolOverridesPath)
}

// --- admin endpoints (plain JSON, guarded by X-Admin-Token) ---

func (s *Server) adminAuthorized(r *http.Request) bool {
	if s.adminToken == "" {
		return false
	}
	got := r.Header.Get("X-Admin-Token")
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.adminToken)) == 1
}

func writeAdminJSON(w http.ResponseWriter, code int, obj any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(obj)
}

// adminPoolShop is one row of the pool-management table. When a custom
// window is active, OpenAt/CloseAt/Status/Open describe the custom window and
// the official values are kept in MasterOpenAt/MasterCloseAt for reference.
type adminPoolShop struct {
	ID            int64  `json:"id"`
	Label         string `json:"label"`
	Name          string `json:"name"`
	ReleaseLabel  string `json:"releaseLabel"`
	OpenAt        string `json:"openAt"`
	CloseAt       string `json:"closeAt"`
	Status        string `json:"status"`
	Open          bool   `json:"open"`
	Override      string `json:"override"`
	CustomWindow  bool   `json:"customWindow"`
	MasterOpenAt  string `json:"masterOpenAt,omitempty"`
	MasterCloseAt string `json:"masterCloseAt,omitempty"`
}

// handleAdminLotteryShops serves the full shop schedule with overrides and
// the currently effective list, as plain JSON for the server-admin panel.
func (s *Server) handleAdminLotteryShops(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	now := s.gameNow(r.Context())
	resp := map[string]any{
		"ok":                true,
		"auto":              s.poolsAuto && s.master != nil,
		"nowUnix":           now.Unix(),
		"nowJst":            now.In(time.FixedZone("JST", 9*3600)).Format("2006-01-02 15:04:05"),
		"masterLoaded":      s.master != nil,
		"overridesFile":     s.poolOverridesPath,
		"staticLotteryShop": s.lotteryShop,
	}
	resp["effective"] = s.lotteryShopIDs(r.Context())
	shops := []adminPoolShop{}
	var statuses []master.LotteryShopStatus
	if s.master != nil {
		statuses = s.master.LotteryShopStatuses(now.Unix())
	}
	s.poolMu.Lock()
	if err := s.loadOverridesLocked(); err != nil {
		s.log.Warn("lottery overrides reload failed", "err", err)
	}
	overrides := make(map[int64]string, len(s.poolOverrides))
	for id, mode := range s.poolOverrides {
		overrides[id] = mode
	}
	windows := make(map[int64]poolWindow, len(s.poolWindows))
	for id, w := range s.poolWindows {
		windows[id] = w
	}
	s.poolMu.Unlock()
	for _, st := range statuses {
		row := adminPoolShop{
			ID: st.ID, Label: st.Label, Name: st.Name, ReleaseLabel: st.ReleaseLabel,
			OpenAt: st.OpenAt, CloseAt: st.CloseAt, Status: st.Status, Open: st.Open,
			Override: overrides[st.ID],
		}
		if w, ok := windows[st.ID]; ok {
			row.MasterOpenAt, row.MasterCloseAt = st.OpenAt, st.CloseAt
			row.OpenAt, row.CloseAt = w.OpenAt, w.CloseAt
			row.Status, row.Open = windowVerdict(w, now)
			row.CustomWindow = true
			if row.Override == "" {
				row.Override = overrideWindow
			}
		}
		shops = append(shops, row)
	}
	resp["shops"] = shops
	writeAdminJSON(w, http.StatusOK, resp)
}

type poolOverrideRequest struct {
	ShopID  int64  `json:"shopId"`
	Mode    string `json:"mode"`
	OpenAt  string `json:"openAt"`
	CloseAt string `json:"closeAt"`
}

// handleAdminLotteryOverride pins one shop open/closed, replaces its release
// window with a custom one (mode "window"), or reverts to the official window
// (mode "auto").
func (s *Server) handleAdminLotteryOverride(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	var req poolOverrideRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	if req.ShopID <= 0 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "shopId required"})
		return
	}
	known := false
	if s.master != nil {
		for _, st := range s.master.LotteryShopStatuses(s.gameNow(r.Context()).Unix()) {
			if st.ID == req.ShopID {
				known = true
				break
			}
		}
		if !known {
			writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "unknown shop id"})
			return
		}
	}
	applied, err := s.setPoolOverride(req.ShopID, req.Mode, req.OpenAt, req.CloseAt)
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok": true, "shopId": req.ShopID, "mode": req.Mode,
		"effective": applied, "auto": s.poolsAuto && s.master != nil,
	})
}
