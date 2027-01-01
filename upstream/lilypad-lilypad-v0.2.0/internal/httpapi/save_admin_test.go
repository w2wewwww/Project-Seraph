package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/config"
	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/sign"
	"lilypad/internal/store"
	"lilypad/internal/store/postgres"
)

func storyRewardDefs() map[string][]map[string]any {
	return map[string][]map[string]any{
		"MasterMemoryStory": {{"id": 201, "rewardGroupLabel": "memory"}},
		"MasterQuest": {
			{"id": 101, "firstClearMasterRewardLabel": "quest", "masterCharacterLabel": "Test"},
			{"id": 102, "firstClearMasterRewardLabel": "quest", "masterCharacterLabel": "Test"},
			{"id": 103, "firstClearMasterRewardLabel": "quest", "masterCharacterLabel": "Test"},
			{"id": 104, "firstClearMasterRewardLabel": ""},
		},
		"MasterReward": {
			{"id": 301, "groupLabel": "quest", "category": 99, "num": 200},
			{"id": 302, "groupLabel": "quest", "category": 1, "num": 10, "masterLabel": "fragment"},
			{"id": 303, "groupLabel": "quest", "category": 3, "num": 100},
			{"id": 304, "groupLabel": "quest", "category": 6, "num": 1, "masterLabel": "Test"},
			{"id": 305, "groupLabel": "memory", "category": 2, "num": 1, "masterLabel": "soul", "lotteryPattern": 1, "valueList": []any{100, 0, 0, 0}},
			{"id": 306, "groupLabel": "memory", "category": 99, "num": 200},
		},
		"MasterItem":       {{"id": 401, "label": "fragment"}},
		"MasterAccessory":  {{"id": 501, "label": "soul", "accessoryCategory": 5}},
		"MasterCharacter":  {{"id": 601, "label": "Test"}},
		"MasterReason":     {{"id": 701, "label": "Reason.QuestReward"}},
		"MasterPlayerRank": {{"id": 801, "rank": 1, "exp": 0}, {"id": 802, "rank": 2, "exp": 100}},
	}
}

func storySave(completed bool) map[string][]store.Row {
	count := int64(0)
	if completed {
		count = 1
	}
	return map[string][]store.Row{
		"user_profile":      {{"_rank": int64(1), "_playerRankExp": int64(0), "_overagePlayerRankExp": int64(0), "future": "kept"}},
		"user_stock_system": {{"_lastUserAccessoryId": int64(0), "future": "kept"}},
		"user_character":    {{"_masterCharacterId": int64(601), "_tieLevel": int64(1), "future": "kept"}},
		"user_memory_story": {{"_masterMemoryStoryId": int64(201), "_acquired": completed}},
		"user_quest": {
			{"_masterQuestId": int64(101), "_clearCount": int64(3), "future": "kept"},
			{"_masterQuestId": int64(102), "_clearCount": count},
		},
		"opaque_future_table": {{"opaque": "retained"}},
	}
}

func newStoryAdmin(t *testing.T, completed bool) (*Server, *postgres.Store, int64) {
	t.Helper()
	pg, err := postgres.New(context.Background(), integrityDSN(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	account, err := pg.GetOrCreate(context.Background(), "story-admin-"+t.Name())
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.ImportTables(context.Background(), account.UserID, storySave(completed)); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Set(context.Background(), account.UserID, gem.Balance{Free: 50, Paid: 20}); err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{}, sign.NoopSigner{}, pg, pg, writeMasterDefs(t, storyRewardDefs()), nil)
	s.adminToken = "synthetic-admin-token"
	runtime := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(runtime)
	return s, pg, account.UserID
}

func storyAdminRequest(s *Server, uid int64, body any) (int, map[string]any) {
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/save/modify?userId=%d", uid), bytes.NewReader(raw))
	r.Header.Set("X-Admin-Token", "synthetic-admin-token")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func storyGrantCount(t *testing.T, uid int64) int {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), integrityDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var count int
	if err := conn.QueryRow(context.Background(), `SELECT COUNT(*) FROM registration_gift_grants WHERE user_id=$1 AND gift_key LIKE 'admin-story-reward/%'`, uid).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAdminStoryCompletionRewardsOnceAndFencesOldClient(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, false)
	ctx := context.Background()
	if err := pg.BeginSession(ctx, uid, "old-process", 1); err != nil {
		t.Fatal(err)
	}
	status, out := storyAdminRequest(s, uid, map[string]any{"memoryAll": true, "questsAll": true})
	if status != 200 || asInt(out["storyRewardGifts"]) != 10 {
		t.Fatal(status, out)
	}
	after, err := pg.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Tables["user_client_gift"]) != 10 || after.Balance != (gem.Balance{Free: 50, Paid: 20}) || storyGrantCount(t, uid) != 10 {
		t.Fatal("gifts or wallet", after.Balance, after.Tables["user_client_gift"])
	}
	if after.Tables["opaque_future_table"][0]["opaque"] != "retained" || after.Tables["user_quest"][0]["future"] != "kept" {
		t.Fatal("unrelated save fields lost")
	}
	if _, err := pg.CheckSession(ctx, uid, "old-process", 999999); !errors.Is(err, store.ErrSession) {
		t.Fatal("old session admitted", err)
	}
	if err := pg.BeginSession(ctx, uid, "old-process", 999999); !errors.Is(err, store.ErrSession) {
		t.Fatal("retired process reopened", err)
	}
	backup, err := os.ReadFile(filepath.Join("..", "backups", out["backup"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	var archive map[string]any
	if err := json.Unmarshal(backup, &archive); err != nil {
		t.Fatal(err)
	}
	payment := archive["extras"].(map[string]any)["paymentBalance"].(map[string]any)
	if payment["balance_free_gem"] != "50" || payment["balance_charge_gem"] != "20" || payment["balance_total_gem"] != "70" {
		t.Fatal("backup omitted quartz")
	}
	status, out = storyAdminRequest(s, uid, map[string]any{"memoryAll": true, "questsAll": true})
	repeated, _ := pg.ExportSnapshot(ctx, uid)
	if status != 200 || asInt(out["storyRewardGifts"]) != 0 || !reflect.DeepEqual(after, repeated) {
		t.Fatal("repeat changed save", status, out)
	}
	// Gift receipt persists materials and progression along with HC. Repeating
	// the receive cannot credit any of those categories again.
	var ids []int64
	for _, gift := range after.Tables["user_client_gift"] {
		ids = append(ids, asInt(gift["_giftId"]))
	}
	if err := pg.BeginSession(ctx, uid, "new-process", 2); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		status, response := safetyPost(t, s, "/api/gift/receive", fmt.Sprint(uid), "new-process", 3, map[string]any{"clientGiftIds": ids})
		if status != 200 || asInt(response["code"]) != 0 {
			t.Fatal("receive failed", status, response)
		}
	}
	balance, _ := pg.Get(ctx, uid)
	if balance.Free != 650 || balance.Paid != 20 {
		t.Fatal("incorrect or duplicate HC credit", balance)
	}
	received, err := pg.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if asInt(received.Tables["user_item"][0]["_num"]) != 20 || len(received.Tables["user_accessory"]) != 1 || asInt(received.Tables["user_stock_system"][0]["_lastUserAccessoryId"]) != 1 {
		t.Fatal("material gifts missing or duplicated", received.Tables)
	}
	profile := received.Tables["user_profile"][0]
	if asInt(profile["_rank"]) != 2 || asInt(profile["_playerRankExp"]) != 0 || asInt(profile["_overagePlayerRankExp"]) != 100 || asInt(received.Tables["user_character"][0]["_tieLevel"]) != 3 {
		t.Fatal("rank or bond gifts missing", received.Tables)
	}
	for _, gift := range received.Tables["user_client_gift"] {
		if !asBool(gift["_isReceived"]) {
			t.Fatal("gift remained pending", gift)
		}
	}
}

func TestAdminStoryRepairConcurrentAndAccountIsolation(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, true)
	body := map[string]any{"storyRewardRepairs": map[string]any{"questIds": []int64{102, 102}, "memoryStoryIds": []int64{201, 201}}}
	var wg sync.WaitGroup
	results := make(chan map[string]any, 8)
	statuses := make(chan int, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, out := storyAdminRequest(s, uid, body)
			statuses <- status
			results <- out
		}()
	}
	wg.Wait()
	close(results)
	close(statuses)
	var total int64
	for status := range statuses {
		if status != 200 {
			t.Fatal("concurrent repair failed", status)
		}
	}
	for result := range results {
		total += asInt(result["storyRewardGifts"])
	}
	if total != 6 || storyGrantCount(t, uid) != 6 {
		t.Fatal("duplicate story issuance", total)
	}
	other, err := pg.GetOrCreate(context.Background(), "story-repair-other")
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.ImportTables(context.Background(), other.UserID, storySave(true)); err != nil {
		t.Fatal(err)
	}
	status, out := storyAdminRequest(s, other.UserID, body)
	if status != 200 || asInt(out["storyRewardGifts"]) != 6 || storyGrantCount(t, other.UserID) != 6 {
		t.Fatal("another player's issuance was suppressed", status, out)
	}
}

func TestAdminStoryInvalidRewardsAndBackupFailureKeepSave(t *testing.T) {
	for _, failure := range []string{"group", "item", "accessory", "character", "rank", "reason", "category", "amount", "backup"} {
		t.Run(failure, func(t *testing.T) {
			s, pg, uid := newStoryAdmin(t, false)
			defs := storyRewardDefs()
			switch failure {
			case "group":
				defs["MasterMemoryStory"][0]["rewardGroupLabel"] = "absent"
			case "item":
				delete(defs, "MasterItem")
			case "accessory":
				delete(defs, "MasterAccessory")
			case "character":
				delete(defs, "MasterCharacter")
			case "rank":
				delete(defs, "MasterPlayerRank")
			case "reason":
				delete(defs, "MasterReason")
			case "category":
				defs["MasterReward"][0]["category"] = 88
			case "amount":
				defs["MasterReward"][0]["num"] = int64(1) << 40
			case "backup":
				if err := os.WriteFile(filepath.Join("..", "backups"), []byte("blocked"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			s.master = writeMasterDefs(t, defs)
			before, _ := pg.ExportSnapshot(context.Background(), uid)
			status, out := storyAdminRequest(s, uid, map[string]any{"rank": 50, "memoryAll": true, "questsAll": true})
			after, _ := pg.ExportSnapshot(context.Background(), uid)
			if status < 400 || !reflect.DeepEqual(before, after) || storyGrantCount(t, uid) != 0 {
				t.Fatal("failed edit partially committed", failure, status, out)
			}
		})
	}
}

type failingStoryImport struct {
	*postgres.Store
	fail bool
}

func (s *failingStoryImport) ImportTables(ctx context.Context, uid int64, tables map[string][]store.Row) error {
	if s.fail {
		return errors.New("synthetic import failure")
	}
	return s.Store.ImportTables(ctx, uid, tables)
}

func TestAdminStoryImportFailureRollsBackGiftsAndReceipts(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, false)
	wrapped := &failingStoryImport{Store: pg, fail: true}
	s.store = wrapped
	before, _ := pg.ExportSnapshot(context.Background(), uid)
	body := map[string]any{"memoryAll": true, "questsAll": true}
	status, out := storyAdminRequest(s, uid, body)
	after, _ := pg.ExportSnapshot(context.Background(), uid)
	if status != 500 || !reflect.DeepEqual(before, after) || storyGrantCount(t, uid) != 0 {
		t.Fatal("issued rewards escaped rollback", status, out)
	}
	wrapped.fail = false
	status, out = storyAdminRequest(s, uid, body)
	if status != 200 || asInt(out["storyRewardGifts"]) != 10 {
		t.Fatal("retry did not recover", status, out)
	}
}

type blockedStoryExport struct {
	*postgres.Store
	exported chan struct{}
	resume   chan struct{}
}

func (s *blockedStoryExport) ExportSnapshot(ctx context.Context, uid int64) (store.Snapshot, error) {
	snapshot, err := s.Store.ExportSnapshot(ctx, uid)
	close(s.exported)
	select {
	case <-s.resume:
		return snapshot, err
	case <-ctx.Done():
		return store.Snapshot{}, ctx.Err()
	}
}

func TestAdminStorySnapshotAndImportSharePlayerLock(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, false)
	wrapped := &blockedStoryExport{Store: pg, exported: make(chan struct{}), resume: make(chan struct{})}
	s.store = wrapped
	adminDone := make(chan int, 1)
	go func() {
		status, _ := storyAdminRequest(s, uid, map[string]any{"memoryAll": true, "questsAll": true})
		adminDone <- status
	}()
	<-wrapped.exported
	writeDone := make(chan error, 1)
	go func() {
		_, err := pg.MutateUnderLock(context.Background(), uid, []string{"user_profile"}, func(current map[string][]store.Row) (deltacomm.Deltas, error) {
			current["user_profile"][0]["concurrentProgress"] = "retained"
			return deltacomm.Deltas{PutItems: map[string][]store.Row{"user_profile": current["user_profile"]}}, nil
		})
		writeDone <- err
	}()
	select {
	case err := <-writeDone:
		t.Fatal("concurrent write passed a released snapshot lock", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(wrapped.resume)
	if status := <-adminDone; status != 200 {
		t.Fatal("admin edit failed", status)
	}
	if err := <-writeDone; err != nil {
		t.Fatal(err)
	}
	rows, _ := pg.GetTables(context.Background(), uid, []string{"user_profile"})
	if rows["user_profile"][0]["concurrentProgress"] != "retained" {
		t.Fatal("concurrent progress overwritten")
	}
}

func TestAdminStoryRepairRejectsUncompletedAndUnknownStories(t *testing.T) {
	md := writeMasterDefs(t, storyRewardDefs())
	s := &Server{master: md}
	tables := storySave(false)
	for _, repairs := range []saveStoryRepairs{{QuestIDs: []int64{102}}, {MemoryStoryIDs: []int64{201}}, {QuestIDs: []int64{999}}} {
		if _, err := s.adminStoryGifts(completedAdminStories(tables), tables, repairs); err == nil {
			t.Fatal("uncompleted repair accepted", repairs)
		}
	}
	tables["user_quest"] = append(tables["user_quest"], store.Row{"_masterQuestId": int64(999), "_clearCount": int64(1)})
	if _, err := s.adminStoryGifts(completedAdminStories(tables), tables, saveStoryRepairs{QuestIDs: []int64{999}}); err == nil {
		t.Fatal("unknown completed quest accepted")
	}
}
