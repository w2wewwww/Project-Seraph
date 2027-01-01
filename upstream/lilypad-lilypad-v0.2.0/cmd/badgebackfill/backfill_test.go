package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
)

func writeDefs(t *testing.T, defs map[string][]map[string]any) *master.Data {
	t.Helper()
	dir := t.TempDir()
	for name, items := range defs {
		raw, err := json.Marshal(map[string]any{"items": items})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	return md
}

func TestComputeOwedCountsClaimedMissions(t *testing.T) {
	md := writeDefs(t, map[string][]map[string]any{
		"MasterMission": {
			{"id": 10, "label": "mission.A", "masterRewardGroupLabel": "g.A"},
			{"id": 11, "label": "mission.B", "masterRewardGroupLabel": "g.B"},
			{"id": 12, "label": "mission.C", "masterRewardGroupLabel": "g.C"},
			{"id": 130, "label": "mission.Loop", "masterRewardGroupLabel": "g.loop"},
		},
		"MasterReward": {
			{"id": 1, "groupLabel": "g.A", "category": 16, "masterLabel": "Alice", "num": 100},
			{"id": 2, "groupLabel": "g.A", "category": 1, "masterLabel": "item", "num": 5},
			{"id": 3, "groupLabel": "g.B", "category": 1, "masterLabel": "item", "num": 5},
			{"id": 4, "groupLabel": "g.C", "category": 16, "masterLabel": "Ghost", "num": 50},
			{"id": 5, "groupLabel": "g.loop", "category": 16, "masterLabel": "Alice", "num": 30},
		},
		"MasterCharacter": {
			{"id": 1001, "label": "Alice"},
			{"id": 1002, "label": "Bob"},
		},
	})
	missions := []deltacomm.Row{
		{"_masterMissionId": int64(10), "_state": int64(3)}, // claimed
		{"_masterMissionId": int64(11), "_state": int64(2)}, // pending, owed nothing
		{"_masterMissionId": int64(12), "_state": int64(3)}, // unknown character
		{"_masterMissionId": int64(99), "_state": int64(3)}, // not in master
	}
	loops := []deltacomm.Row{
		{"_masterMissionId": int64(130), "_receivedCount": int64(2)},
	}
	owed, entries, problems := computeOwed(md, missions, loops)
	if owed[1001] != 100+60 {
		t.Fatalf("Alice owed = %d, want 160: %v", owed[1001], owed)
	}
	if len(owed) != 1 {
		t.Fatalf("unexpected characters owed: %v", owed)
	}
	if len(entries) != 2 {
		t.Fatalf("want 2 entries, got %v", entries)
	}
	// Two problems: the unknown-character mission and the mission master lost.
	if len(problems) != 2 {
		t.Fatalf("want 2 problems, got %v", problems)
	}
}

func TestPlanCreditsDeltaAndMissing(t *testing.T) {
	owed := map[int64]int64{1001: 150, 1002: 50, 1003: 40}
	chars := []deltacomm.Row{
		{"_masterCharacterId": int64(1001), "_titleBadgeExp": json.Number("50")},
		{"_masterCharacterId": int64(1002), "_titleBadgeExp": json.Number("50")},
		// 1003 is owed but not held; 1004 is held and owed nothing.
		{"_masterCharacterId": int64(1004), "_titleBadgeExp": json.Number("0")},
	}
	deltas, missing := planCredits(owed, chars)
	if deltas[1001] != 100 {
		t.Fatalf("delta Alice = %d, want 100: %v", deltas[1001], deltas)
	}
	if _, ok := deltas[1002]; ok {
		t.Fatalf("already-owed character re-credited: %v", deltas)
	}
	if len(missing) != 1 || missing[0] != 1003 {
		t.Fatalf("missing list wrong: %v", missing)
	}
	if len(deltas) != 1 {
		t.Fatalf("want only the deficit credited: %v", deltas)
	}
}

func TestAddExpOverflowRejected(t *testing.T) {
	row := deltacomm.Row{"_titleBadgeExp": int64(9223372036854775807 - 5)}
	if _, err := addExp(row, 10); err == nil {
		t.Fatal("overflow accepted")
	}
	if got := row["_titleBadgeExp"]; got != int64(9223372036854775807-5) {
		t.Fatalf("rejected credit mutated the row: %v", got)
	}
	total, err := addExp(row, 5)
	if err != nil || total != 9223372036854775807 {
		t.Fatalf("exact fit rejected: %d %v", total, err)
	}
}
