package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lilypad/internal/account"
	"lilypad/internal/config"
	"lilypad/internal/gameclock"
	"lilypad/internal/master"
	"lilypad/internal/portal"
	"lilypad/internal/sign"
	"lilypad/internal/store"
)

func clockAdminRequest(t *testing.T, s *Server, method, path, body, token string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, req)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if path == "/api/admin/server-clock" && w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("clock response can be cached")
	}
	return w.Code, out
}

func TestServerClockAdminAuthAndExactMilliseconds(t *testing.T) {
	s := newTestServer()
	s.adminToken = "clock-fixture"
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if code, _ := clockAdminRequest(t, s, method, "/api/admin/server-clock", `{}`, ""); code != 401 {
			t.Fatal("unguarded clock adjustment", code)
		}
	}
	s.adminToken = ""
	if code, _ := clockAdminRequest(t, s, http.MethodGet, "/api/admin/server-clock", "", ""); code != 403 {
		t.Fatal("disabled admin accepted clock access", code)
	}
	s.adminToken = "clock-fixture"
	if _, err := s.clock.Change("shift", -90, nil); err != nil {
		t.Fatal(err)
	}
	code, out := clockAdminRequest(t, s, http.MethodGet, "/api/admin/server-clock", "", s.adminToken)
	if code != 200 || out["ok"] != true || out["mode"] != "adjusted" || out["persistent"] != false ||
		asInt(out["nowUnixMs"])-asInt(out["realUnixMs"]) != -90000 || asInt(out["nowUnixMs"])/1000 != asInt(out["nowUnix"]) {
		t.Fatal("clock sample precision or metadata mismatch", code, out)
	}
}

func TestServerClockAdminSetShiftResetAndConflict(t *testing.T) {
	s := newTestServer()
	s.adminToken = "clock-fixture"
	path := filepath.Join(t.TempDir(), "state.json")
	clock, err := gameclock.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.SetGameClock(clock)
	code, set := clockAdminRequest(t, s, "POST", "/api/admin/server-clock", `{"mode":"set","atJst":"2026-01-15 12:30:00","expectedRevision":0}`, s.adminToken)
	want := time.Date(2026, 1, 15, 12, 30, 0, 0, time.FixedZone("JST", 9*3600)).Unix()
	if code != 200 || asInt(set["nowUnix"])-want > 1 || asInt(set["nowUnix"]) < want || set["persistent"] != true {
		t.Fatal("absolute JST adjustment failed", code, set)
	}
	if code, _ := clockAdminRequest(t, s, "POST", "/api/admin/server-clock", `{"mode":"shift","seconds":60,"expectedRevision":0}`, s.adminToken); code != 409 {
		t.Fatal("stale admin page overwrote clock", code)
	}
	code, shifted := clockAdminRequest(t, s, "POST", "/api/admin/server-clock", `{"mode":"shift","seconds":3600,"expectedRevision":1}`, s.adminToken)
	if code != 200 || asInt(shifted["offsetSeconds"]) != asInt(set["offsetSeconds"])+3600 || asInt(shifted["revision"]) != 2 {
		t.Fatal(code, shifted)
	}
	code, reset := clockAdminRequest(t, s, "POST", "/api/admin/server-clock", `{"mode":"realtime","expectedRevision":2}`, s.adminToken)
	if code != 200 || reset["mode"] != "realtime" || reset["nowUnixMs"] != reset["realUnixMs"] || asInt(reset["revision"]) != 3 {
		t.Fatal(code, reset)
	}
	reopened, err := gameclock.Open(path)
	if err != nil || reopened.Snapshot().Revision != 3 || reopened.Snapshot().OffsetSeconds != 0 {
		t.Fatal("admin clock changes were not durable", err)
	}
}

func TestServerClockAdminRejectsMalformedOrFailedChanges(t *testing.T) {
	s := newTestServer()
	s.adminToken = "clock-fixture"
	for _, body := range []string{
		`null`, `{}`, `{"mode":"pause"}`, `{"mode":"shift"}`, `{"mode":"shift","seconds":1.5}`,
		`{"mode":"set","atJst":"2026-02-30 00:00:00"}`, `{"mode":"set","atJst":"1999-12-31 23:59:59"}`,
		`{"mode":"set","atJst":"2100-01-01 00:00:00"}`, `{"mode":"set","atJst":"2026-01-01T00:00:00"}`,
		`{"mode":"shift","seconds":9223372036854775807}`, `{"mode":"shift","seconds":60,"atJst":"2026-01-01 00:00:00"}`,
		`{"mode":"realtime","seconds":0}`, `{"mode":"realtime","unknown":true}`, `{"mode":"realtime"} {}`,
		`{"mode":"realtime","expectedRevision":-1}`, strings.Repeat(" ", 4097) + `{"mode":"realtime"}`,
	} {
		if code, _ := clockAdminRequest(t, s, "POST", "/api/admin/server-clock", body, s.adminToken); code != 400 {
			t.Fatalf("malformed clock edit accepted: %s status %d", body, code)
		}
		if s.clock.Snapshot().Revision != 0 {
			t.Fatal("invalid edit changed live clock")
		}
	}
	path := filepath.Join(t.TempDir(), "clock.json")
	clock, err := gameclock.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.SetGameClock(clock)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if code, _ := clockAdminRequest(t, s, "POST", "/api/admin/server-clock", `{"mode":"shift","seconds":60}`, s.adminToken); code != 503 || clock.Snapshot().Revision != 0 {
		t.Fatal("unpersisted adjustment was published", code)
	}
}

func TestServerClockImmediatelyUpdatesEveryCatalog(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	defs := map[string][]master.Row{
		"MasterLotteryShop": {{"id": 201, "label": "lotteryShop_201", "releaseLabel": "release.calendar"}},
		"MasterShop":        {{"id": 202, "label": "Shop.Clock", "name": "clock exchange", "releaseLabel": "release.calendar"}},
		"MasterSideEvent":   {{"id": 203, "label": "SideEvent.Clock", "name": "clock event", "releaseLabel": "release.calendar"}},
		"MasterGamelibProduct": {{"id": 115004359, "label": "com.heavenburnsred.item39", "type": 1, "name": "clock pack",
			"description": "有償クォーツ × 1350", "releaseLabel": "release.pack_clock"}},
		"MasterRelease": {
			{"id": 1, "label": "release.calendar", "openAt": masterClock(now.Add(-time.Hour)), "closeAt": masterClock(now.Add(time.Hour))},
			{"id": 2, "label": "release.pack_clock", "openAt": "", "closeAt": ""},
			{"id": 3, "label": "release.pack_clock_home", "openAt": masterClock(now.Add(-time.Hour)), "closeAt": masterClock(now.Add(time.Hour))},
		},
	}
	for name, rows := range defs {
		raw, _ := json.Marshal(map[string]any{"items": rows})
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{}
	cfg.Constants.AdminToken = "clock-fixture"
	cfg.Constants.LotteryShopAuto, cfg.Constants.ShopPacksAuto = true, true
	cfg.Constants.ExchangeOverridesFile = filepath.Join(t.TempDir(), "exchanges.json")
	s := New(cfg, sign.NoopSigner{}, account.NewMemory(0), nil, md, nil)
	shim := portal.NewShimWithMaster(nil, nil, md, nil, nil)
	shim.SetGameClock(s.clock)
	for _, stage := range []struct {
		mode  string
		shift int64
		open  bool
	}{{"realtime", 0, true}, {"shift", 7200, false}, {"realtime", 0, true}, {"shift", -7200, false}} {
		if _, err := s.clock.Change(stage.mode, stage.shift, nil); err != nil {
			t.Fatal(err)
		}
		ids := s.lotteryShopIDs()
		if (len(ids) == 1 && ids[0] == 201) != stage.open || (!stage.open && len(ids) != 0) {
			t.Fatal("lottery cache did not react to clock revision", stage, ids)
		}
		out := do(t, s, "/api/app/start", map[string]any{"hdr": ""})
		if len(out["lotteryShop"].([]any)) != len(ids) {
			t.Fatal("client envelope disagrees with live lottery catalog", out)
		}
		for _, route := range []string{"/api/admin/exchange-shops", "/api/admin/shop-packs", "/api/admin/events"} {
			code, catalog := clockAdminRequest(t, s, "GET", route, "", cfg.Constants.AdminToken)
			if code != 200 {
				t.Fatal(route, code, catalog)
			}
			var opened bool
			switch route {
			case "/api/admin/exchange-shops":
				opened = asInt(catalog["open"]) == 1
			case "/api/admin/shop-packs":
				opened = len(catalog["active"].([]any)) == 1
			case "/api/admin/events":
				opened = catalog["events"].([]any)[0].(map[string]any)["effectiveOpen"] == true
			}
			if opened != stage.open {
				t.Fatal("catalog ignored adjustable clock", route, stage, catalog)
			}
		}
		w := httptest.NewRecorder()
		shim.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/payment/productlist", nil))
		var productList map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &productList); err != nil {
			t.Fatal(err)
		}
		products := productList["entry"].(map[string]any)["products"].([]any)
		found := false
		for _, product := range products {
			if product.(map[string]any)["product_id"] == "115004359" {
				found = true
			}
		}
		if found != stage.open {
			t.Fatal("platform shelf ignored adjustable clock", stage, products)
		}
		w = httptest.NewRecorder()
		before := time.Now().Unix()
		shim.Routes().ServeHTTP(w, httptest.NewRequest("GET", "/auth/now", nil))
		var auth map[string]any
		dec := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
		dec.UseNumber()
		if err := dec.Decode(&auth); err != nil {
			t.Fatal(err)
		}
		if _, ok := auth["t"].(json.Number); !ok || asInt(auth["t"]) < before || asInt(auth["t"]) > time.Now().Unix() {
			t.Fatal("transport/auth time was adjusted or changed its number type", auth)
		}
	}
}

func TestServerClockDailyResetUsesGameDateWithoutRollbackRewards(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServerWithMaster(t, func(defs map[string][]map[string]any) {
		defs["MasterLoginBonus"] = []map[string]any{{"id": 900, "loginBonusContentGroupLabel": "days", "releaseLabel": "release.default", "canLoop": true}}
		defs["MasterLoginBonusContent"] = []map[string]any{{"id": 901, "groupLabel": "days", "day": 1, "rewardGroupLabel": "reward"}}
	})
	ctx := context.Background()
	if err := pg.ImportTables(ctx, uid, map[string][]store.Row{"user_profile": {{"_userName": "synthetic"}}}); err != nil {
		t.Fatal(err)
	}
	date := time.Date(2026, 1, 15, 3, 30, 0, 0, time.FixedZone("JST", 9*3600)).Unix()
	for i, stage := range []struct {
		date  int64
		gifts int
	}{{date, 1}, {date + 3600, 2}, {date - 86400, 2}, {date + 3600, 2}, {date + 86400, 2}, {date + 90000, 3}} {
		if _, err := s.clock.Change("set", stage.date, nil); err != nil {
			t.Fatal(err)
		}
		assertRPCSuccess(t, post(t, s, "/api/daily/update", xuid, nil))
		snapshot, err := pg.ExportSnapshot(ctx, uid)
		if err != nil || len(snapshot.Tables["user_server_gift"]) != stage.gifts {
			t.Fatal("JST reset or rollback duplicated daily rewards", i, snapshot, err)
		}
		for _, record := range snapshot.Tables["user_record"] {
			if asInt(record["_type"]) == recordLoginDays && asInt(record["_value"]) != int64(stage.gifts) {
				t.Fatal("rollback advanced login record", i, record)
			}
		}
	}
}

func TestServerClockSaveOrderingAndSessionsKeepRealTime(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServer(t)
	ctx := context.Background()
	token := testSessionToken(xuid + "a")
	if _, err := s.clock.Change("shift", 86400, nil); err != nil {
		t.Fatal(err)
	}
	initial := safetyStory(false, map[string]string{})
	initial["savedTime"] = time.Now().Unix()
	_, first := safetyPost(t, s, "/api/user/push", xuid, token, 1001, initial)
	assertRPCSuccess(t, first)
	before, _ := pg.AllHashes(ctx, uid)
	future := safetyStory(true, first["hashes"])
	future["savedTime"] = s.gameNow(ctx).Unix()
	_, refused := safetyPost(t, s, "/api/user/push", xuid, token, 1002, future)
	if refused == nil || asInt(refused["code"]) != 2 {
		t.Fatal("game date bypassed real save ordering", refused)
	}
	after, _ := pg.AllHashes(ctx, uid)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("refused future save changed versions")
	}
	if _, err := s.clock.Change("shift", -172800, nil); err != nil {
		t.Fatal(err)
	}
	real := safetyStory(true, first["hashes"])
	real["savedTime"] = time.Now().Unix()
	_, written := safetyPost(t, s, "/api/user/push", xuid, token, 1003, real)
	assertRPCSuccess(t, written)
	if err := pg.InvalidateSessions(ctx, uid); err != nil {
		t.Fatal(err)
	}
	status, _ := safetyPost(t, s, "/api/user/push", xuid, token, 1004, real)
	if status != http.StatusConflict && status != http.StatusUnauthorized {
		t.Fatal("clock rollback revived a retired session", status)
	}
}
