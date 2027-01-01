package httpapi

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/gem"
	"lilypad/internal/master"
	"lilypad/internal/store"
	"lilypad/internal/store/postgres"
)

func mainStoryRepairDefs() map[string][]map[string]any {
	defs := storyRewardDefs()
	defs["MasterLuaReward"] = []map[string]any{{"id": reviewedMainStoryLuaRewardID, "label": reviewedMainStoryLuaLabel, "receivableCondition": "", "rewardGroupLabel": reviewedMainStoryRewardGroup, "releaseLabel": "release.default"}}
	defs["MasterStory"] = []map[string]any{
		{"id": 800, "label": "MC05B2_10", "order": 117, "releaseLabel": "release.default"},
		{"id": 801, "label": reviewedMainStoryLabel, "order": 118, "releaseLabel": "release.default"},
		{"id": 802, "label": "MC05C_10", "order": 129, "releaseLabel": "release.default"},
	}
	defs["MasterCard"] = []map[string]any{{"id": 901, "label": reviewedMainStoryCardLabel, "rarity": 3, "releaseLabel": "release.default"}}
	defs["MasterReward"] = append(defs["MasterReward"], map[string]any{"id": 1001, "groupLabel": reviewedMainStoryRewardGroup, "category": 9, "num": 1, "masterLabel": reviewedMainStoryCardLabel, "receiveOnce": true, "valueList": nil, "releaseLabel": "release.default"})
	defs["MasterMission"] = []map[string]any{{"id": 79046001, "missionType": 126, "missionUnlockingType": 8, "unlockingTriggerLabel": reviewedMainStoryCardLabel, "conditionLabel": reviewedMainStoryCardLabel, "conditionValue": 84, "isLoop": false, "periodLimited": false, "releaseLabel": "release.default"}}
	defs["MasterRelease"] = []map[string]any{{"id": 1101, "label": "release.default", "releaseStatus": 2}}
	return defs
}

func newMainStoryRepairAdmin(t *testing.T) (*Server, *postgres.Store, int64) {
	t.Helper()
	s, pg, uid := newStoryAdmin(t, true)
	s.master = writeMasterDefs(t, mainStoryRepairDefs())
	tables := storySave(true)
	tables["user_profile"][0]["_clearedMainStoryId"] = int64(802)
	tables["user_card"] = []store.Row{{"_masterCardId": int64(902), "_limitBreakLevel": int64(2), "future": "card preserved"}}
	tables["user_lua_reward"] = []store.Row{{"_masterLuaRewardId": reviewedMainStoryLuaRewardID, "_acquired": false, "future": "lua preserved"}}
	groupDigest := md5.Sum([]byte(reviewedMainStoryRewardGroup))
	tables["user_reward_group"] = []store.Row{{"_masterRewardGroupLabel": fmt.Sprintf("%X", groupDigest), "_originalKey": reviewedMainStoryRewardGroup, "_grantedCount": int64(0), "future": "group preserved"}}
	for id := int64(79046002); id <= 79046005; id++ {
		tables["user_mission"] = append(tables["user_mission"], store.Row{"_masterMissionId": id, "_state": int64(2), "_progress": int64(140), "_expireAt": int64(0), "_isDisplayed": true, "future": "mission preserved"})
	}
	if err := pg.ImportTables(context.Background(), uid, tables); err != nil {
		t.Fatal(err)
	}
	return s, pg, uid
}

func mainStoryRepairRequest() map[string]any {
	return map[string]any{"mainStoryRewardRepairs": []int64{reviewedMainStoryLuaRewardID, reviewedMainStoryLuaRewardID}}
}

func mainStoryRepairCount(t *testing.T, uid int64) int {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, integrityDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var count int
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM registration_gift_grants WHERE user_id=$1 AND gift_key LIKE 'main-story-repair/lua/%'`, uid).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func assertMainStoryRepair(t *testing.T, pg *postgres.Store, uid int64, before store.Snapshot) store.Snapshot {
	t.Helper()
	after, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	if after.Balance != before.Balance || len(after.Tables) != len(before.Tables) {
		t.Fatal("main-story repair changed wallet or removed tables")
	}
	allowed := map[string]string{"user_card": "_masterCardId", "user_lua_reward": "_masterLuaRewardId", "user_reward_group": "_masterRewardGroupLabel", "user_mission": "_masterMissionId"}
	for table, rows := range before.Tables {
		key, changed := allowed[table]
		if !changed {
			if !reflect.DeepEqual(rows, after.Tables[table]) {
				t.Fatalf("unrelated table %s changed", table)
			}
			continue
		}
		byKey := map[string]store.Row{}
		for _, row := range after.Tables[table] {
			byKey[fmt.Sprint(row[key])] = row
		}
		for _, row := range rows {
			current := byKey[fmt.Sprint(row[key])]
			if table == "user_lua_reward" || table == "user_reward_group" {
				for field, value := range row {
					if field != "_acquired" && field != "_grantedCount" && !reflect.DeepEqual(value, current[field]) {
						t.Fatalf("existing %s field %s changed", table, field)
					}
				}
			} else if !reflect.DeepEqual(row, current) {
				t.Fatalf("existing %s row changed", table)
			}
		}
	}
	cards := indexByInt(after.Tables["user_card"], "_masterCardId")
	card := cards[901]
	if len(cards) != len(before.Tables["user_card"])+1 || asInt(card["_limitBreakLevel"]) != 0 || asInt(card["_level"]) != 0 || len(card["_abilityTreeParts"].([]any)) != 0 || asInt(card["_joinedAt"]) <= 0 {
		t.Fatal("missing card or forged cultivation progress", card)
	}
	mission := indexByInt(after.Tables["user_mission"], "_masterMissionId")[79046001]
	if len(after.Tables["user_mission"]) != len(before.Tables["user_mission"])+1 || asInt(mission["_state"]) != 1 || asInt(mission["_progress"]) != 0 {
		t.Fatal("ability mission missing or incorrectly completed", mission)
	}
	if !asBool(after.Tables["user_lua_reward"][0]["_acquired"]) || asInt(after.Tables["user_reward_group"][0]["_grantedCount"]) != 1 || mainStoryRepairCount(t, uid) != 1 {
		t.Fatal("missing main-story reward receipt evidence")
	}
	return after
}

func TestAdminMainStoryRepairAddsCardAndMissionOnceAndFencesSession(t *testing.T) {
	s, pg, uid := newMainStoryRepairAdmin(t)
	ctx := context.Background()
	if err := pg.BeginSession(ctx, uid, "main-story-old-process", 1); err != nil {
		t.Fatal(err)
	}
	before, _ := pg.ExportSnapshot(ctx, uid)
	status, out := storyAdminRequest(s, uid, mainStoryRepairRequest())
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 1 || asInt(out["mainStoryMissionsOpened"]) != 1 || asInt(out["storyRewardGifts"]) != 0 {
		t.Fatal("mandatory main-story reward repair failed", status, out)
	}
	after := assertMainStoryRepair(t, pg, uid, before)
	if _, err := pg.CheckSession(ctx, uid, "main-story-old-process", 9999); !errors.Is(err, store.ErrSession) {
		t.Fatal("pre-repair session can overwrite repaired save", err)
	}
	if err := pg.BeginSession(ctx, uid, "main-story-old-process", 9999); !errors.Is(err, store.ErrSession) {
		t.Fatal("retired process can reopen", err)
	}
	backup, err := os.ReadFile(filepath.Join("..", "backups", out["backup"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	var archive struct {
		Tables map[string][]store.Row `json:"tables"`
	}
	decoder := json.NewDecoder(bytes.NewReader(backup))
	decoder.UseNumber()
	if err := decoder.Decode(&archive); err != nil || !reflect.DeepEqual(before.Tables, archive.Tables) {
		t.Fatal("repair backup does not contain exact prior save", err)
	}
	status, out = storyAdminRequest(s, uid, mainStoryRepairRequest())
	repeated, _ := pg.ExportSnapshot(ctx, uid)
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 0 || asInt(out["mainStoryMissionsOpened"]) != 0 || !reflect.DeepEqual(after, repeated) {
		t.Fatal("repeat main-story repair changed save", status, out)
	}
	if err := pg.ImportTables(ctx, uid, before.Tables); err != nil {
		t.Fatal(err)
	}
	restored, _ := pg.ExportSnapshot(ctx, uid)
	status, out = storyAdminRequest(s, uid, mainStoryRepairRequest())
	repeated, _ = pg.ExportSnapshot(ctx, uid)
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 0 || !reflect.DeepEqual(restored, repeated) || mainStoryRepairCount(t, uid) != 1 {
		t.Fatal("restored save enabled a second issuance", status, out)
	}
}

func TestAdminMainStoryRepairConcurrentAndAccountIsolation(t *testing.T) {
	s, pg, uid := newMainStoryRepairAdmin(t)
	ctx := context.Background()
	before, _ := pg.ExportSnapshot(ctx, uid)
	other, err := pg.GetOrCreate(ctx, "main-story-unrelated-account")
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.ImportTables(ctx, other.UserID, before.Tables); err != nil {
		t.Fatal(err)
	}
	otherBefore, _ := pg.ExportSnapshot(ctx, other.UserID)
	var wg sync.WaitGroup
	counts := make(chan int64, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, out := storyAdminRequest(s, uid, mainStoryRepairRequest())
			if status != 200 {
				counts <- -100
				return
			}
			counts <- asInt(out["mainStoryRewardRepairs"])
		}()
	}
	wg.Wait()
	close(counts)
	var total int64
	for count := range counts {
		total += count
	}
	if total != 1 {
		t.Fatal("concurrent main-story repairs duplicated or failed", total)
	}
	assertMainStoryRepair(t, pg, uid, before)
	otherAfter, _ := pg.ExportSnapshot(ctx, other.UserID)
	if !reflect.DeepEqual(otherBefore, otherAfter) || mainStoryRepairCount(t, other.UserID) != 0 {
		t.Fatal("repair modified another account")
	}
	status, out := storyAdminRequest(s, other.UserID, mainStoryRepairRequest())
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 1 {
		t.Fatal("one account's receipt blocked another account", status, out)
	}
}

func TestAdminMainStoryRepairRejectsIneligibleOrAmbiguousSaves(t *testing.T) {
	for _, kind := range []string{"incomplete", "unknown-story", "owned-card", "acquired-lua", "granted-group", "optional-id"} {
		t.Run(kind, func(t *testing.T) {
			s, pg, uid := newMainStoryRepairAdmin(t)
			before, _ := pg.ExportSnapshot(context.Background(), uid)
			request := mainStoryRepairRequest()
			switch kind {
			case "incomplete":
				before.Tables["user_profile"][0]["_clearedMainStoryId"] = int64(800)
			case "unknown-story":
				before.Tables["user_profile"][0]["_clearedMainStoryId"] = int64(999)
			case "owned-card":
				before.Tables["user_card"] = append(before.Tables["user_card"], store.Row{"_masterCardId": int64(901), "_limitBreakLevel": int64(2)})
			case "acquired-lua":
				before.Tables["user_lua_reward"][0]["_acquired"] = true
			case "granted-group":
				before.Tables["user_reward_group"][0]["_grantedCount"] = int64(1)
			case "optional-id":
				request = map[string]any{"mainStoryRewardRepairs": []int64{121000014}}
			}
			if err := pg.ImportTables(context.Background(), uid, before.Tables); err != nil {
				t.Fatal(err)
			}
			before, _ = pg.ExportSnapshot(context.Background(), uid)
			status, out := storyAdminRequest(s, uid, request)
			after, _ := pg.ExportSnapshot(context.Background(), uid)
			if status != 400 || !reflect.DeepEqual(before, after) || mainStoryRepairCount(t, uid) != 0 {
				t.Fatal("ineligible or ambiguous repair changed save or receipt", status, out)
			}
		})
	}
}

func TestAdminMainStoryRepairRejectsChangedMasterDefinitions(t *testing.T) {
	for _, kind := range []string{"missing-card", "wrong-lua-group", "reward-category", "reward-count", "card-values", "ability-condition", "closed-release"} {
		t.Run(kind, func(t *testing.T) {
			s, pg, uid := newMainStoryRepairAdmin(t)
			defs := mainStoryRepairDefs()
			reward := defs["MasterReward"][len(defs["MasterReward"])-1]
			switch kind {
			case "missing-card":
				delete(defs, "MasterCard")
			case "wrong-lua-group":
				defs["MasterLuaReward"][0]["rewardGroupLabel"] = "optional"
			case "reward-category":
				reward["category"] = 99
			case "reward-count":
				reward["num"] = 2
			case "card-values":
				reward["valueList"] = []any{4}
			case "ability-condition":
				defs["MasterMission"][0]["conditionValue"] = 1
			case "closed-release":
				defs["MasterLuaReward"][0]["releaseLabel"] = "missing-release"
			}
			s.master = writeMasterDefs(t, defs)
			before, _ := pg.ExportSnapshot(context.Background(), uid)
			status, out := storyAdminRequest(s, uid, mainStoryRepairRequest())
			after, _ := pg.ExportSnapshot(context.Background(), uid)
			if status != 400 || !reflect.DeepEqual(before, after) || mainStoryRepairCount(t, uid) != 0 {
				t.Fatal("changed master definitions allowed an invalid repair", status, out)
			}
		})
	}
}

func TestAdminMainStoryRepairCardWriteFailureRollsBackAndRetries(t *testing.T) {
	s, pg, uid := newMainStoryRepairAdmin(t)
	ctx := context.Background()
	if err := pg.BeginSession(ctx, uid, "main-story-failed-write-process", 1); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, integrityDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	constraint := "main_story_card_write_failure"
	defer func() {
		if _, err := conn.Exec(ctx, "ALTER TABLE user_state DROP CONSTRAINT IF EXISTS "+constraint); err != nil {
			t.Error(err)
		}
	}()
	query := fmt.Sprintf(`ALTER TABLE user_state ADD CONSTRAINT %s CHECK (user_id<>%d OR table_name<>'user_card' OR NOT rows @> '[{"_masterCardId":901}]'::jsonb)`, constraint, uid)
	if _, err := conn.Exec(ctx, query); err != nil {
		t.Fatal(err)
	}
	before, _ := pg.ExportSnapshot(ctx, uid)
	status, out := storyAdminRequest(s, uid, mainStoryRepairRequest())
	after, _ := pg.ExportSnapshot(ctx, uid)
	if status != 500 || !reflect.DeepEqual(before, after) || mainStoryRepairCount(t, uid) != 0 {
		t.Fatal("failed card write committed receipts or save changes", status, out)
	}
	if _, err := pg.CheckSession(ctx, uid, "main-story-failed-write-process", 2); err != nil {
		t.Fatal("failed repair revoked the unchanged session", err)
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE user_state DROP CONSTRAINT "+constraint); err != nil {
		t.Fatal(err)
	}
	status, out = storyAdminRequest(s, uid, mainStoryRepairRequest())
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 1 {
		t.Fatal("failed card write could not retry", status, out)
	}
	assertMainStoryRepair(t, pg, uid, before)
}

func TestAdminMainStoryRepairPreservesExistingAbilityMission(t *testing.T) {
	s, pg, uid := newMainStoryRepairAdmin(t)
	ctx := context.Background()
	before, _ := pg.ExportSnapshot(ctx, uid)
	mission := store.Row{"_masterMissionId": int64(79046001), "_state": int64(1), "_progress": int64(37), "_expireAt": int64(0), "_isDisplayed": true, "future": "kept"}
	before.Tables["user_mission"] = append(before.Tables["user_mission"], mission)
	if err := pg.ImportTables(ctx, uid, before.Tables); err != nil {
		t.Fatal(err)
	}
	before, _ = pg.ExportSnapshot(ctx, uid)
	status, out := storyAdminRequest(s, uid, mainStoryRepairRequest())
	after, _ := pg.ExportSnapshot(ctx, uid)
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 1 || asInt(out["mainStoryMissionsOpened"]) != 0 || !reflect.DeepEqual(before.Tables["user_mission"], after.Tables["user_mission"]) {
		t.Fatal("main-story repair reset existing cultivation progress", status, out)
	}
}

// Supplied saves remain local opt-in inputs. This checks the reviewed repair
// against their actual row shapes; it does not establish live-client parity.
func TestAdminMainStoryRepairSuppliedSave(t *testing.T) {
	path, dir := os.Getenv("LILYPAD_MAIN_STORY_REPAIR_EXPORT"), os.Getenv("LILYPAD_DATA_DIR")
	if path == "" || dir == "" {
		t.Skip("LILYPAD_MAIN_STORY_REPAIR_EXPORT and LILYPAD_DATA_DIR required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var supplied struct {
		Tables  map[string][]store.Row `json:"tables"`
		Balance gem.Balance            `json:"balance"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&supplied); err != nil || len(supplied.Tables) == 0 {
		t.Fatal("supplied save is unreadable or empty", err)
	}
	md, err := master.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	s, pg, uid := newMainStoryRepairAdmin(t)
	s.master = md
	ctx := context.Background()
	if err := pg.ImportTables(ctx, uid, supplied.Tables); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Set(ctx, uid, supplied.Balance); err != nil {
		t.Fatal(err)
	}
	before, _ := pg.ExportSnapshot(ctx, uid)
	status, out := storyAdminRequest(s, uid, mainStoryRepairRequest())
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 1 || asInt(out["mainStoryMissionsOpened"]) != 1 {
		t.Fatal("supplied save did not accept the reviewed repair", status, out)
	}
	after, _ := pg.ExportSnapshot(ctx, uid)
	if after.Balance != before.Balance || len(after.Tables) != len(before.Tables) || mainStoryRepairCount(t, uid) != 1 {
		t.Fatal("supplied save repair changed wallet or table set")
	}
	keys := map[string]string{"user_card": "_masterCardId", "user_mission": "_masterMissionId", "user_lua_reward": "_masterLuaRewardId", "user_reward_group": "_masterRewardGroupLabel"}
	for table, rows := range before.Tables {
		key := keys[table]
		if key == "" {
			if !reflect.DeepEqual(rows, after.Tables[table]) {
				t.Fatalf("supplied save's unrelated table %s changed", table)
			}
			continue
		}
		if len(after.Tables[table]) != len(rows)+1 {
			t.Fatalf("supplied save's %s did not add exactly one row", table)
		}
		index := map[string]store.Row{}
		for _, row := range after.Tables[table] {
			index[fmt.Sprint(row[key])] = row
		}
		for _, row := range rows {
			if !reflect.DeepEqual(row, index[fmt.Sprint(row[key])]) {
				t.Fatalf("supplied save's existing %s row changed", table)
			}
		}
	}
	cardID, _ := md.IDByLabel("MasterCard", reviewedMainStoryCardLabel)
	card := indexByInt(after.Tables["user_card"], "_masterCardId")[cardID]
	mission := indexByInt(after.Tables["user_mission"], "_masterMissionId")[79046001]
	if asInt(card["_limitBreakLevel"]) != 0 || len(card["_abilityTreeParts"].([]any)) != 0 || asInt(mission["_state"]) != 1 || asInt(mission["_progress"]) != 0 {
		t.Fatal("supplied save's repair forged cultivation progress")
	}
	status, out = storyAdminRequest(s, uid, mainStoryRepairRequest())
	repeated, _ := pg.ExportSnapshot(ctx, uid)
	if status != 200 || asInt(out["mainStoryRewardRepairs"]) != 0 || !reflect.DeepEqual(after, repeated) {
		t.Fatal("supplied save's repeat repair changed data", status, out)
	}
}
