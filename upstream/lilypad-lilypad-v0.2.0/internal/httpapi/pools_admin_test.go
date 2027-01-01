package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lilypad/internal/account"
	"lilypad/internal/config"
	"lilypad/internal/master"
	"lilypad/internal/sign"
)

// masterClock renders t as a MasterRelease timestamp string (slash format,
// like the shipped data). Shipped master strings are UTC wall-clock (proven
// against official in-game windows), so this renders in UTC.
func masterClock(t time.Time) string {
	return t.UTC().Format("2006/01/02 15:04:05")
}

// jstClock renders t as an admin override window string: those use official
// in-game (JST) wall clock, unlike the master strings (UTC).
func jstClock(t time.Time) string {
	return t.In(time.FixedZone("JST", 9*3600)).Format("2006/01/02 15:04:05")
}

func newPoolTestServer(t *testing.T, auto bool, token string) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	now := time.Now()
	write := func(name string, items []master.Row) {
		raw, err := json.Marshal(map[string]any{"items": items})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("MasterLotteryShop", []master.Row{
		{"id": 201, "label": "lotteryShop_201", "name": "live window", "releaseLabel": "release.p_open"},
		{"id": 202, "label": "lotteryShop_202", "name": "ended", "releaseLabel": "release.p_end"},
		{"id": 203, "label": "lotteryShop_203", "name": "permanent", "releaseLabel": "release.p_always"},
	})
	write("MasterRelease", []master.Row{
		{"id": 1, "label": "release.p_open", "openAt": masterClock(now.Add(-time.Hour)), "closeAt": masterClock(now.Add(time.Hour)), "platform": 0, "region": 0},
		{"id": 2, "label": "release.p_end", "openAt": masterClock(now.Add(-2 * time.Hour)), "closeAt": masterClock(now.Add(-time.Hour)), "platform": 0, "region": 0},
		{"id": 3, "label": "release.p_always", "openAt": "", "closeAt": "", "platform": 0, "region": 0},
	})
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Constants.LotteryShop = []any{999}
	cfg.Constants.LotteryShopAuto = auto
	cfg.Constants.AdminToken = token
	ovPath := filepath.Join(t.TempDir(), "lottery-overrides.json")
	cfg.Constants.LotteryShopOverridesFile = ovPath
	s := New(cfg, sign.NoopSigner{}, account.NewMemory(0), nil, md, nil)
	return s, ovPath
}

func TestPoolAutoListAndStaticFallback(t *testing.T) {
	s, _ := newPoolTestServer(t, true, "t0ken")
	got := s.lotteryShopIDs()
	has := func(id int) bool {
		for _, v := range got {
			if v == id {
				return true
			}
		}
		return false
	}
	if !has(201) || !has(203) {
		t.Fatalf("window-open shops missing: %v", got)
	}
	if has(202) || has(999) {
		t.Fatalf("ended/static-only shops leaked: %v", got)
	}
	// Static mode serves the configured list unchanged.
	s2, _ := newPoolTestServer(t, false, "t0ken")
	ids := s2.lotteryShopIDs()
	if len(ids) != 1 || ids[0] != 999 {
		t.Fatalf("static mode ids=%v", ids)
	}
	// app/start envelope carries the same live list.
	out := do(t, s, "/api/app/start", map[string]any{"hdr": ""})
	ls, ok := out["lotteryShop"].([]any)
	if !ok {
		t.Fatalf("app/start lotteryShop missing/wrong type: %T", out["lotteryShop"])
	}
	if len(ls) != len(got) {
		t.Fatalf("app/start lotteryShop=%v want %v", ls, got)
	}
}

func adminGet(t *testing.T, s *Server, token string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/admin/lottery-shops", nil)
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func adminOverride(t *testing.T, s *Server, token string, shopID int64, mode string) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"shopId": shopID, "mode": mode})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/lottery-shops/override", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestAdminPoolsAuthAndOverride(t *testing.T) {
	s, ovPath := newPoolTestServer(t, true, "t0ken")
	if code, _ := adminGet(t, s, ""); code != http.StatusUnauthorized {
		t.Fatalf("missing token code=%d", code)
	}
	if code, _ := adminGet(t, s, "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("bad token code=%d", code)
	}
	code, body := adminGet(t, s, "t0ken")
	if code != http.StatusOK || body["ok"] != true {
		t.Fatalf("admin get code=%d body=%v", code, body)
	}
	if body["auto"] != true {
		t.Fatalf("auto flag=%v", body["auto"])
	}
	shops, _ := body["shops"].([]any)
	if len(shops) != 3 {
		t.Fatalf("shops=%v", body["shops"])
	}

	// Force-close a window-open shop.
	code, res := adminOverride(t, s, "t0ken", 201, "closed")
	if code != http.StatusOK || res["ok"] != true {
		t.Fatalf("override code=%d res=%v", code, res)
	}
	ids := s.lotteryShopIDs()
	for _, id := range ids {
		if id == 201 {
			t.Fatalf("force-closed shop still listed: %v", ids)
		}
	}
	raw, err := os.ReadFile(ovPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Overrides map[string]string `json:"overrides"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Overrides["201"] != "closed" {
		t.Fatalf("overrides file=%s", raw)
	}

	// Force-open an ended shop.
	if code, res := adminOverride(t, s, "t0ken", 202, "open"); code != http.StatusOK || res["ok"] != true {
		t.Fatalf("force open code=%d res=%v", code, res)
	}
	found := false
	for _, id := range s.lotteryShopIDs() {
		if id == 202 {
			found = true
		}
	}
	if !found {
		t.Fatalf("force-opened shop missing: %v", s.lotteryShopIDs())
	}

	// Back to auto: both overrides cleared one at a time.
	if code, _ := adminOverride(t, s, "t0ken", 202, "auto"); code != http.StatusOK {
		t.Fatalf("auto reset code=%d", code)
	}
	if code, _ := adminOverride(t, s, "t0ken", 201, "auto"); code != http.StatusOK {
		t.Fatalf("auto reset code=%d", code)
	}
	ids = s.lotteryShopIDs()
	if len(ids) != 2 || ids[0] != 201 || ids[1] != 203 {
		t.Fatalf("after auto reset ids=%v", ids)
	}

	// Unknown shop and bad mode are rejected.
	if code, _ := adminOverride(t, s, "t0ken", 123456, "open"); code != http.StatusNotFound {
		t.Fatalf("unknown shop code=%d", code)
	}
	if code, _ := adminOverride(t, s, "t0ken", 201, "wat"); code != http.StatusBadRequest {
		t.Fatalf("bad mode code=%d", code)
	}
	// Wrong token cannot write.
	if code, _ := adminOverride(t, s, "bad", 201, "closed"); code != http.StatusUnauthorized {
		t.Fatalf("bad token write code=%d", code)
	}
}

func TestAdminDisabledWithoutToken(t *testing.T) {
	s, _ := newPoolTestServer(t, true, "")
	if code, _ := adminGet(t, s, ""); code != http.StatusForbidden {
		t.Fatalf("disabled admin code=%d", code)
	}
	if code, _ := adminOverride(t, s, "", 201, "closed"); code != http.StatusForbidden {
		t.Fatalf("disabled admin write code=%d", code)
	}
}

func TestOverridesFileExternalEditPicksUp(t *testing.T) {
	s, ovPath := newPoolTestServer(t, true, "t0ken")
	// Pin 202 open out-of-band (as the admin panel does through this same
	// server, but simulate the read path) and force a refresh.
	doc := map[string]any{"overrides": map[string]string{"202": "open"}}
	raw, _ := json.Marshal(doc)
	if err := os.WriteFile(ovPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	s.poolMu.Lock()
	s.poolsAt = time.Time{} // expire the TTL
	s.poolOverridesMT = time.Time{}
	s.poolMu.Unlock()
	found := false
	for _, id := range s.lotteryShopIDs() {
		if id == 202 {
			found = true
		}
	}
	if !found {
		t.Fatalf("external override not picked up: %v", s.lotteryShopIDs())
	}
}

func adminWindow(t *testing.T, s *Server, token string, shopID int64, openAt, closeAt string) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"shopId": shopID, "mode": "window", "openAt": openAt, "closeAt": closeAt})
	req := httptest.NewRequest(http.MethodPost, "/api/admin/lottery-shops/override", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func servedHas(ids []int, id int) bool {
	for _, v := range ids {
		if v == id {
			return true
		}
	}
	return false
}

func readOverrideDoc(t *testing.T, path string) (map[string]string, map[string]poolWindow) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Overrides map[string]string     `json:"overrides"`
		Windows   map[string]poolWindow `json:"windows"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("overrides file not json: %s", raw)
	}
	return doc.Overrides, doc.Windows
}

func TestAdminWindowOverrideLifecycle(t *testing.T) {
	s, ovPath := newPoolTestServer(t, true, "t0ken")
	now := time.Now()

	// Custom window reopens a shop whose official window already ended.
	code, res := adminWindow(t, s, "t0ken", 202, jstClock(now.Add(-time.Hour)), jstClock(now.Add(time.Hour)))
	if code != http.StatusOK || res["ok"] != true {
		t.Fatalf("window set code=%d res=%v", code, res)
	}
	if !servedHas(s.lotteryShopIDs(), 202) {
		t.Fatalf("window-opened shop not served: %v", s.lotteryShopIDs())
	}
	_, win := readOverrideDoc(t, ovPath)
	want, ok := master.NormalizeWindowTime(jstClock(now.Add(time.Hour)))
	if !ok || win["202"].CloseAt != want {
		t.Fatalf("persisted windows=%+v want closeAt=%s", win, want)
	}
	if ov, _ := readOverrideDoc(t, ovPath); ov["202"] != "" {
		t.Fatalf("window set should not pin a force override: %+v", ov)
	}

	// The admin row reports the custom window, not the official one.
	_, body := adminGet(t, s, "t0ken")
	for _, raw := range body["shops"].([]any) {
		row := raw.(map[string]any)
		if row["id"].(float64) != 202 {
			continue
		}
		if row["customWindow"] != true || row["override"] != "window" || row["status"] != master.ShopStatusOpen {
			t.Fatalf("window row=%v", row)
		}
		if row["masterOpenAt"] == "" {
			t.Fatalf("window row lost official bounds: %v", row)
		}
	}

	// Window in the past: dropped from the served list, status ended.
	if code, _ := adminWindow(t, s, "t0ken", 202, jstClock(now.Add(-2*time.Hour)), jstClock(now.Add(-time.Hour))); code != http.StatusOK {
		t.Fatalf("past window code=%d", code)
	}
	if servedHas(s.lotteryShopIDs(), 202) {
		t.Fatalf("ended custom window still served: %v", s.lotteryShopIDs())
	}

	// Upcoming window: not served yet.
	if code, _ := adminWindow(t, s, "t0ken", 202, jstClock(now.Add(time.Hour)), jstClock(now.Add(2*time.Hour))); code != http.StatusOK {
		t.Fatalf("upcoming window code=%d", code)
	}
	if servedHas(s.lotteryShopIDs(), 202) {
		t.Fatalf("upcoming custom window served early: %v", s.lotteryShopIDs())
	}

	// Custom window overrides even an official window that is OPEN: close it
	// in the past and the shop disappears.
	if code, _ := adminWindow(t, s, "t0ken", 201, "", jstClock(now.Add(-time.Minute))); code != http.StatusOK {
		t.Fatalf("close-only window code=%d", code)
	}
	if servedHas(s.lotteryShopIDs(), 201) {
		t.Fatalf("shop with expired custom window served: %v", s.lotteryShopIDs())
	}

	// Force outranks the custom window; setting force clears the window.
	if code, _ := adminOverride(t, s, "t0ken", 201, "open"); code != http.StatusOK {
		t.Fatalf("force open code=%d", code)
	}
	if !servedHas(s.lotteryShopIDs(), 201) {
		t.Fatalf("force-opened shop with cleared window not served: %v", s.lotteryShopIDs())
	}
	_, win = readOverrideDoc(t, ovPath)
	if _, bad := win["201"]; bad {
		t.Fatalf("force open must clear custom window: %+v", win)
	}

	// Revert to auto: official window applies again.
	if code, _ := adminOverride(t, s, "t0ken", 201, "auto"); code != http.StatusOK {
		t.Fatalf("auto reset code=%d", code)
	}
	if code, _ := adminOverride(t, s, "t0ken", 202, "auto"); code != http.StatusOK {
		t.Fatalf("auto reset code=%d", code)
	}
	ids := s.lotteryShopIDs()
	if len(ids) != 2 || !servedHas(ids, 201) || !servedHas(ids, 203) {
		t.Fatalf("after revert ids=%v", ids)
	}
	_, win = readOverrideDoc(t, ovPath)
	if len(win) != 0 {
		t.Fatalf("windows left after revert: %+v", win)
	}
}

func TestAdminWindowValidation(t *testing.T) {
	s, _ := newPoolTestServer(t, true, "t0ken")
	if code, res := adminWindow(t, s, "t0ken", 202, "", ""); code != http.StatusBadRequest || res["ok"] == true {
		t.Fatalf("empty window code=%d res=%v", code, res)
	}
	if code, _ := adminWindow(t, s, "t0ken", 202, "not a time", ""); code != http.StatusBadRequest {
		t.Fatalf("bad openAt code=%d", code)
	}
	if code, _ := adminWindow(t, s, "t0ken", 202, jstClock(time.Now()), "2026-13-45 99:99:99"); code != http.StatusBadRequest {
		t.Fatalf("bad closeAt code=%d", code)
	}
	if code, _ := adminWindow(t, s, "t0ken", 123456, jstClock(time.Now()), ""); code != http.StatusNotFound {
		t.Fatalf("unknown shop window code=%d", code)
	}
	// Slash and dash separators both accepted, seconds optional is NOT (400).
	if code, _ := adminWindow(t, s, "t0ken", 202, "2026-11-06 02:00:00", ""); code != http.StatusOK {
		t.Fatalf("dash form rejected code=%d", code)
	}
	if code, _ := adminWindow(t, s, "t0ken", 202, "2026/11/06 02:00:00", ""); code != http.StatusOK {
		t.Fatalf("slash form rejected code=%d", code)
	}
}

func TestOverridesFileV2ExternalEdit(t *testing.T) {
	s, ovPath := newPoolTestServer(t, true, "t0ken")
	now := time.Now()
	doc := map[string]any{
		"overrides": map[string]string{"203": "closed"},
		"windows": map[string]map[string]string{
			"202": {"openAt": jstClock(now.Add(-time.Hour)), "closeAt": jstClock(now.Add(time.Hour))},
			"777": {"openAt": "garbage"},
		},
	}
	raw, _ := json.Marshal(doc)
	if err := os.WriteFile(ovPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	s.poolMu.Lock()
	s.poolsAt = time.Time{}
	s.poolOverridesMT = time.Time{}
	s.poolMu.Unlock()
	ids := s.lotteryShopIDs()
	if !servedHas(ids, 202) {
		t.Fatalf("external window not applied: %v", ids)
	}
	if servedHas(ids, 203) {
		t.Fatalf("force close lost with v2 file: %v", ids)
	}
	s.poolMu.Lock()
	_, bad := s.poolWindows[777]
	forceClosed := s.poolOverrides[203]
	s.poolMu.Unlock()
	if bad {
		t.Fatalf("garbage window survived load: %+v", s.poolWindows)
	}
	if forceClosed != overrideClosed {
		t.Fatalf("force override lost with v2 file: %+v", s.poolOverrides)
	}
}
