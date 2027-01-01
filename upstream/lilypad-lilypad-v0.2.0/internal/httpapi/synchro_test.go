package httpapi

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"lilypad/internal/deltacomm"
	"lilypad/internal/store"
)

func TestSynchroUnlockAndLevelUpRoundTrip(t *testing.T) {
	s, pg, xuid, uid := newIntegrityServer(t)
	ctx := context.Background()
	baselines, err := pg.ApplyDeltas(ctx, uid, deltacomm.Deltas{PutItems: map[string][]store.Row{
		"user_mission": {{"_masterMissionId": 999, "_state": 1, "_progress": 7}},
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	token := testSessionToken(xuid + "a")
	unlock := map[string]any{
		"trigger": "SynchroMissionOpened", "savedTime": 100, "hashes": baselines,
		"deltas": deltacomm.Deltas{PutItems: map[string][]store.Row{
			"user_synchro": {
				{"_masterSynchroId": 1, "_level": 0, "_displayedLevel": 0, "_future": 7},
				{"_masterSynchroId": 2, "_level": 0, "_displayedLevel": 0},
			},
			"user_team": {
				{"_masterTeamId": 1, "_scoreAttackHighScore": json.Number("9007199254740993"), "_waveBattleHighScore": 0, "_dimensionClearedCentralDifficulty": 40, "_dimensionClearedCentralExtendDifficulty": 0, "_scoreAttackExHighScore": 0},
				{"_masterTeamId": 2, "_scoreAttackHighScore": 100},
			},
			"user_mission": {{"_masterMissionId": 101, "_state": 1, "_progress": 0, "_isDisplayed": false}},
		}},
	}
	_, first := safetyPost(t, s, "/api/user/push", xuid, token, 1001, unlock)
	assertRPCSuccess(t, first)
	_, retry := safetyPost(t, s, "/api/user/push", xuid, token, 1002, unlock)
	if !reflect.DeepEqual(first, retry) {
		t.Fatal("unlock retry changed the committed response")
	}
	levelUp := map[string]any{
		"trigger": "SynchroLevelUp", "savedTime": 101, "hashes": first["hashes"],
		"deltas": deltacomm.Deltas{PutItems: map[string][]store.Row{
			"user_synchro": {{"_masterSynchroId": 1, "_level": 1}},
			"user_team":    {{"_masterTeamId": 1, "_dimensionClearedCentralDifficulty": 50}},
			"user_mission": {{"_masterMissionId": 101, "_state": 2, "_progress": 40}},
		}},
		"logs": map[string][]store.Row{
			"user_synchro_level_up_log": {{"_sequenceNo": 1, "_clientTimeStamp": 101, "_masterSynchroId": 1, "_beforeLevel": 0, "_afterLevel": 1}},
		},
	}
	_, leveled := safetyPost(t, s, "/api/user/push", xuid, token, 1003, levelUp)
	assertRPCSuccess(t, leveled)
	after, err := pg.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	synchros := indexByInt(after.Tables["user_synchro"], "_masterSynchroId")
	teams := indexByInt(after.Tables["user_team"], "_masterTeamId")
	missions := indexByInt(after.Tables["user_mission"], "_masterMissionId")
	if len(synchros) != 2 || asInt(synchros[1]["_level"]) != 1 || asInt(synchros[1]["_displayedLevel"]) != 0 || asInt(synchros[1]["_future"]) != 7 || asInt(synchros[2]["_level"]) != 0 {
		t.Fatal("level update erased sibling or future state")
	}
	if len(teams) != 2 || asInt(teams[1]["_scoreAttackHighScore"]) != 9007199254740993 || asInt(teams[1]["_dimensionClearedCentralDifficulty"]) != 50 || asInt(teams[2]["_scoreAttackHighScore"]) != 100 {
		t.Fatal("team update lost exact scores or unrelated rows")
	}
	if asInt(missions[101]["_state"]) != 2 || asInt(missions[999]["_progress"]) != 7 || after.Balance.Free != 0 || after.Balance.Paid != 0 {
		t.Fatal("save/log sync changed unrelated missions or granted a reward")
	}
	_, pulled := safetyPost(t, s, "/api/user/pull", xuid, token, 1004, map[string]any{"tables": []string{"user_synchro", "user_team"}})
	assertRPCSuccess(t, pulled)
	tables := pulled["tables"].(map[string]any)
	if len(tables["user_synchro"].([]any)) != 2 || len(tables["user_team"].([]any)) != 2 {
		t.Fatal("pull did not return both saved collections")
	}
	_, delayed := safetyPost(t, s, "/api/user/push", xuid, token, 1005, unlock)
	if !reflect.DeepEqual(first, delayed) {
		t.Fatal("delayed unlock retry did not return the original result")
	}
	levelUp["savedTime"] = 102 // A different packet still has the pre-level-up baseline.
	_, stale := safetyPost(t, s, "/api/user/push", xuid, token, 1006, levelUp)
	if stale == nil || asInt(stale["code"]) != 2 {
		t.Fatal("stale Synchro packet bypassed the baseline check")
	}
	final, err := pg.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(after, final) {
		t.Fatal("retry or rejected packet changed committed progress", err)
	}
	other, err := pg.GetOrCreate(ctx, xuid+"-other")
	if err != nil {
		t.Fatal(err)
	}
	otherRows, err := pg.GetTables(ctx, other.UserID, []string{"user_synchro", "user_team"})
	if err != nil || len(otherRows["user_synchro"]) != 0 || len(otherRows["user_team"]) != 0 {
		t.Fatal("Synchro progress leaked to a different account", err)
	}
}

func TestSynchroInvalidSaveBatchRollsBack(t *testing.T) {
	for _, invalid := range []string{"missing_key", "duplicate_key", "unsupported_table"} {
		t.Run(invalid, func(t *testing.T) {
			s, pg, xuid, uid := newIntegrityServer(t)
			ctx := context.Background()
			hashes, err := pg.ApplyDeltas(ctx, uid, deltacomm.Deltas{PutItems: map[string][]store.Row{
				"user_synchro": {{"_masterSynchroId": 1, "_level": 0}},
				"user_mission": {{"_masterMissionId": 101, "_state": 1, "_progress": 0}},
			}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			before, err := pg.ExportSnapshot(ctx, uid)
			if err != nil {
				t.Fatal(err)
			}
			puts := map[string][]store.Row{
				"user_synchro": {{"_masterSynchroId": 1, "_level": 1}},
				"user_mission": {{"_masterMissionId": 101, "_state": 2, "_progress": 40}},
			}
			switch invalid {
			case "missing_key":
				puts["user_synchro"] = []store.Row{{"_level": 1}}
			case "duplicate_key":
				puts["user_synchro"] = append(puts["user_synchro"], store.Row{"_masterSynchroId": 1, "_level": 2})
			case "unsupported_table":
				puts["user_future_synchro"] = []store.Row{{"_id": 1}}
			}
			_, out := safetyPost(t, s, "/api/user/push", xuid, testSessionToken(xuid+"a"), 1001, map[string]any{
				"trigger": "SynchroLevelUp", "savedTime": 100, "hashes": hashes,
				"deltas": deltacomm.Deltas{PutItems: puts},
			})
			if out == nil || asInt(out["code"]) != 1 {
				t.Fatal("malformed save batch succeeded")
			}
			after, err := pg.ExportSnapshot(ctx, uid)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatal("malformed batch committed partial progress", err)
			}
		})
	}
}
