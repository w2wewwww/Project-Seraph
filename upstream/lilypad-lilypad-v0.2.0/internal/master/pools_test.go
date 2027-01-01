package master

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeMasterRows(t *testing.T, dir, name string, items []Row) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"items": items})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestParseReleaseTimeSeparators(t *testing.T) {
	ts, ok := parseReleaseTime("2026/11/06 01:59:59")
	if !ok {
		t.Fatal("slash date must parse (shipped master data format)")
	}
	want := time.Date(2026, 11, 6, 1, 59, 59, 0, masterZone)
	if !ts.Equal(want) {
		t.Fatalf("slash parsed to %v want %v", ts, want)
	}
	if _, ok := parseReleaseTime("2026-11-06 01:59:59"); !ok {
		t.Fatal("dash date must still parse (fixture format)")
	}
	if _, ok := parseReleaseTime(""); ok {
		t.Fatal("empty string must mean unbounded")
	}
	if _, ok := parseReleaseTime("garbage"); ok {
		t.Fatal("garbage must mean unbounded")
	}
}

func TestLotteryShopStatuses(t *testing.T) {
	dir := t.TempDir()
	// Wednesday 2026-11-04 12:00 JST.
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, masterZone).Unix()
	writeMasterRows(t, dir, "MasterLotteryShop", []Row{
		{"id": 101, "label": "lotteryShop_101", "name": "open slash", "releaseLabel": "release.w_open"},
		{"id": 102, "label": "lotteryShop_102", "name": "ended", "releaseLabel": "release.w_ended"},
		{"id": 103, "label": "lotteryShop_103", "name": "upcoming", "releaseLabel": "release.w_upcoming"},
		{"id": 104, "label": "lotteryShop_104", "name": "no label", "releaseLabel": ""},
		{"id": 105, "label": "lotteryShop_105", "name": "default", "releaseLabel": "release.default"},
		{"id": 106, "label": "lotteryShop_106", "name": "missing row", "releaseLabel": "release.nope"},
		{"id": 107, "label": "lotteryShop_107", "name": "openAt only", "releaseLabel": "release.w_openat"},
		{"id": 108, "label": "lotteryShop_108", "name": "open dash", "releaseLabel": "release.w_dash"},
		{"id": 109, "label": "lotteryShop_109", "name": "weekday gated", "releaseLabel": "release.w_week"},
	})
	writeMasterRows(t, dir, "MasterRelease", []Row{
		{"id": 1, "label": "release.w_open", "openAt": "2026/11/01 02:00:00", "closeAt": "2026/11/10 01:59:59", "platform": 0, "region": 0},
		{"id": 2, "label": "release.w_ended", "openAt": "2026/10/01 02:00:00", "closeAt": "2026/11/01 01:59:59", "platform": 0, "region": 0},
		{"id": 3, "label": "release.w_upcoming", "openAt": "2026/11/10 02:00:00", "closeAt": "2026/11/17 01:59:59", "platform": 0, "region": 0},
		{"id": 7, "label": "release.w_openat", "openAt": "2026/11/01 02:00:00", "closeAt": "", "platform": 0, "region": 0},
		{"id": 8, "label": "release.w_dash", "openAt": "2026-11-01 02:00:00", "closeAt": "2026-11-10 01:59:59", "platform": 0, "region": 0},
		{"id": 9, "label": "release.w_week", "openAt": "2026/11/01 02:00:00", "closeAt": "2026/11/10 01:59:59", "platform": 0, "region": 0},
	})
	// Mondays only (bit 2): the Wednesday instant falls outside.
	writeMasterRows(t, dir, "MasterReleasePeriod", []Row{
		{"id": 1, "releaseLabel": "release.w_week", "week": 2, "offset": 4, "isLocal": true},
	})
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]string{
		101: ShopStatusOpen,
		102: ShopStatusEnded,
		103: ShopStatusUpcoming,
		104: ShopStatusAlways,
		105: ShopStatusAlways,
		106: ShopStatusMissing,
		107: ShopStatusOpen,
		108: ShopStatusOpen,
		109: ShopStatusPeriod,
	}
	statuses := d.LotteryShopStatuses(now)
	if len(statuses) != len(want) {
		t.Fatalf("statuses=%d want=%d", len(statuses), len(want))
	}
	for _, st := range statuses {
		if want[st.ID] != st.Status {
			t.Errorf("shop %d status=%s want=%s", st.ID, st.Status, want[st.ID])
		}
		if st.Open != d.IsOpened(st.ReleaseLabel, now) {
			t.Errorf("shop %d Open=%v disagrees with IsOpened", st.ID, st.Open)
		}
	}
	got := d.OpenLotteryShopIDs(now)
	exp := []int64{101, 104, 105, 107, 108}
	if len(got) != len(exp) {
		t.Fatalf("open ids=%v want %v", got, exp)
	}
	for i := range got {
		if got[i] != exp[i] {
			t.Fatalf("open ids=%v want %v", got, exp)
		}
	}
}

// TestOpenLotteryShopIDsRealData pins the window-derived shop list at a fixed
// instant against the curated live whitelist (67 ids), proving the auto
// schedule reproduces official behavior on shipped master data.
func TestOpenLotteryShopIDsRealData(t *testing.T) {
	dir := os.Getenv("LILYPAD_DATA_DIR")
	if dir == "" {
		t.Skip("LILYPAD_DATA_DIR not set")
	}
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 6, 1, 0, 0, 0, masterZone).Unix()
	want := []int64{
		65000013, 65000016, 65000151, 65000494, 65000664, 65000671, 65000672,
		65000683, 65000711, 65000712, 65000713, 65000714, 65000715, 65000724,
		65000754, 65000843, 65000865, 65000888, 65000899, 65000923, 65000934,
		65000946, 65000947, 65000967, 65000975, 65001005, 65001006, 65001015,
		65001024, 65001043, 65001054, 65001096, 65001149, 65001156, 65001165,
		65001186, 65001205, 65001227, 65001235, 65001243, 65001285, 65001296,
		65001297, 65001303, 65001325, 65001335, 65001360, 65001469, 65001473,
		65001483, 65001502, 65001526, 65001527, 65001531, 65001532, 65001535,
		65001604, 65001605, 65001611, 65001612, 65001614, 65800011, 65912611,
		65922611, 65932611, 65942611, 65952611,
	}
	got := d.OpenLotteryShopIDs(now)
	if len(got) != len(want) {
		t.Fatalf("open=%d want=%d (got=%v)", len(got), len(want), got)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("mismatch at %d: got %d want %d", i, got[i], want[i])
		}
	}
	// The four 2022 launch commemoration pools must classify as ended.
	for _, id := range []int64{65000011, 65000012, 65000015} {
		found := false
		for _, st := range d.LotteryShopStatuses(now) {
			if st.ID == id {
				found = true
				if st.Status != ShopStatusEnded {
					t.Fatalf("shop %d status=%s want ended", id, st.Status)
				}
			}
		}
		if !found {
			t.Fatalf("shop %d absent from statuses", id)
		}
	}
}
