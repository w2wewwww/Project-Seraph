package master

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func firstAcquiredLimitBreakTestData(t *testing.T, customize func(map[string][]Row)) *Data {
	t.Helper()
	defs := map[string][]Row{
		"MasterLottery": {
			{"id": 100, "masterLotteryShopId": 500},
			{"id": 101, "masterLotteryShopId": 501},
			{"id": 102, "masterLotteryShopId": 502},
			{"id": 103, "masterLotteryShopId": 503},
		},
		"MasterLotteryShop": {
			{"id": 500, "masterLotteryFirstAcquiredLimitBreakGroupLabel": "bonus.pickup"},
			{"id": 501, "masterLotteryFirstAcquiredLimitBreakGroupLabel": "bonus.pickup"},
			{"id": 502, "masterLotteryFirstAcquiredLimitBreakGroupLabel": "bonus.pickup"},
			{"id": 503, "masterLotteryFirstAcquiredLimitBreakGroupLabel": ""},
		},
		"MasterCard": {{"id": 1001, "label": "card.a"}, {"id": 1002, "label": "card.b"}, {"id": 1003, "label": "card.c"}},
		"MasterLotteryFirstAcquiredLimitBreak": {
			{"id": 1, "groupLabel": "bonus.pickup", "masterCardLabel": "card.a", "releaseLabel": "release.bonus"},
			{"id": 2, "groupLabel": "bonus.pickup", "masterCardLabel": "card.b", "releaseLabel": "release.bonus"},
			{"id": 3, "groupLabel": "bonus.pickup.other", "masterCardLabel": "card.c", "releaseLabel": "release.default"},
		},
		"MasterRelease": {{"id": 10, "label": "release.bonus", "openAt": "2026/01/10 12:00:00", "closeAt": "2026/01/20 11:59:59"}},
	}
	if customize != nil {
		customize(defs)
	}
	dir := t.TempDir()
	for name, items := range defs {
		raw, err := json.Marshal(map[string]any{"items": items})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLotteryFirstAcquiredLimitBreakCardsUsesSharedShopGroup(t *testing.T) {
	d := firstAcquiredLimitBreakTestData(t, nil)
	now := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC).Unix()
	for _, lotteryID := range []int64{100, 101, 102} {
		cards, err := d.LotteryFirstAcquiredLimitBreakCards(lotteryID, now)
		if err != nil || len(cards) != 2 || !cards[1001] || !cards[1002] || cards[1003] {
			t.Fatalf("lottery %d bonus = %v, %v", lotteryID, cards, err)
		}
	}
	for _, lotteryID := range []int64{103, 999} {
		cards, err := d.LotteryFirstAcquiredLimitBreakCards(lotteryID, now)
		if err != nil || len(cards) != 0 {
			t.Fatal("unconfigured lottery received a bonus", cards, err)
		}
	}
}

func TestLotteryFirstAcquiredLimitBreakCardsRespectsReleaseBoundaries(t *testing.T) {
	d := firstAcquiredLimitBreakTestData(t, nil)
	open := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC).Unix()
	closeAt := time.Date(2026, 1, 20, 11, 59, 59, 0, time.UTC).Unix()
	for _, tc := range []struct {
		now  int64
		want int
	}{{open - 1, 0}, {open, 2}, {closeAt, 2}, {closeAt + 1, 0}} {
		cards, err := d.LotteryFirstAcquiredLimitBreakCards(100, tc.now)
		if err != nil || len(cards) != tc.want {
			t.Fatalf("bonus at %d = %v, %v", tc.now, cards, err)
		}
	}
}

func TestLotteryFirstAcquiredLimitBreakCardsRejectsIncompleteConfiguredOffer(t *testing.T) {
	for _, kind := range []string{"missing_file", "missing_group", "missing_card", "missing_release", "invalid_group", "invalid_release"} {
		t.Run(kind, func(t *testing.T) {
			d := firstAcquiredLimitBreakTestData(t, func(defs map[string][]Row) {
				switch kind {
				case "missing_file":
					delete(defs, "MasterLotteryFirstAcquiredLimitBreak")
				case "missing_group":
					defs["MasterLotteryShop"][0]["masterLotteryFirstAcquiredLimitBreakGroupLabel"] = "missing"
				case "missing_card":
					defs["MasterLotteryFirstAcquiredLimitBreak"][0]["masterCardLabel"] = "missing"
				case "missing_release":
					delete(defs, "MasterRelease")
				case "invalid_group":
					defs["MasterLotteryShop"][0]["masterLotteryFirstAcquiredLimitBreakGroupLabel"] = 1
				case "invalid_release":
					defs["MasterLotteryFirstAcquiredLimitBreak"][0]["releaseLabel"] = 1
				}
			})
			if cards, err := d.LotteryFirstAcquiredLimitBreakCards(100, time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC).Unix()); err == nil {
				t.Fatal("incomplete first-acquisition offer was accepted", cards)
			}
		})
	}
}
