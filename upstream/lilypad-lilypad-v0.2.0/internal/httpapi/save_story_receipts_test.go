package httpapi

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/deltacomm"
	"lilypad/internal/store"
	"lilypad/internal/store/postgres"
)

func queuedStoryReceiptClaims(t *testing.T, s *Server, pg *postgres.Store, uid int64, legacyReceived bool) ([]saveStoryReceiptRepair, []int64) {
	t.Helper()
	status, out := storyAdminRequest(s, uid, map[string]any{"storyRewardRepairs": map[string]any{"questIds": []int64{102}, "memoryStoryIds": []int64{201}}})
	if status != 200 || asInt(out["storyRewardGifts"]) != 6 {
		t.Fatal("story gift issuance failed", status, out)
	}
	snap, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	var claims []saveStoryReceiptRepair
	var ids []int64
	for _, gift := range snap.Tables["user_client_gift"] {
		id, reward := asInt(gift["_giftId"]), asInt(gift["_masterRewardId"])
		ids = append(ids, id)
		category, _, _, _ := s.master.RewardByID(reward)
		if category == 99 {
			continue
		}
		kind, story := "quest", int64(102)
		if reward == 305 {
			kind, story = "memory", 201
		}
		claims = append(claims, saveStoryReceiptRepair{Kind: kind, StoryID: story, RewardID: reward, GiftID: id})
	}
	if legacyReceived {
		_, err := pg.MutateWithGems(context.Background(), uid, []string{"user_client_gift"}, func(cur map[string][]deltacomm.Row) (deltacomm.Deltas, store.GemChange, error) {
			for _, gift := range cur["user_client_gift"] {
				gift["_isReceived"], gift["_receivedAt"] = true, int64(1)
			}
			return deltacomm.Deltas{PutItems: cur}, store.GemChange{Add: 400}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return claims, ids
}

func assertStoryReceiptMaterials(t *testing.T, pg *postgres.Store, uid int64) store.Snapshot {
	t.Helper()
	snap, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	profile := snap.Tables["user_profile"][0]
	if snap.Balance.Free != 450 || snap.Balance.Paid != 20 || len(snap.Tables["user_accessory"]) != 1 || asInt(snap.Tables["user_item"][0]["_num"]) != 10 || asInt(profile["_rank"]) != 2 || asInt(profile["_overagePlayerRankExp"]) != 0 || asInt(snap.Tables["user_character"][0]["_tieLevel"]) != 2 || snap.Tables["opaque_future_table"][0]["opaque"] != "retained" {
		t.Fatal("missing, duplicated or unrelated reward changes", snap)
	}
	return snap
}

func TestAdminStoryReceiptRepairOnlyPaysMissingMaterialsOnce(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, true)
	claims, _ := queuedStoryReceiptClaims(t, s, pg, uid, true)
	request := map[string]any{"storyRewardReceiptRepairs": claims}
	status, out := storyAdminRequest(s, uid, request)
	if status != 200 || asInt(out["storyRewardReceiptRepairs"]) != 4 || asInt(out["storyRewardGifts"]) != 0 {
		t.Fatal("legacy receipt repair failed", status, out)
	}
	after := assertStoryReceiptMaterials(t, pg, uid)
	status, out = storyAdminRequest(s, uid, request)
	repeated, _ := pg.ExportSnapshot(context.Background(), uid)
	if status != 200 || asInt(out["storyRewardReceiptRepairs"]) != 0 || !reflect.DeepEqual(after, repeated) || storyGrantCount(t, uid) != 6 {
		t.Fatal("receipt repair repeated payment", status, out)
	}
	// Paid evidence outlives removal of old inbox rows.
	if err := pg.ImportTables(context.Background(), uid, map[string][]store.Row{
		"user_profile": after.Tables["user_profile"], "user_character": after.Tables["user_character"],
		"user_stock_system": after.Tables["user_stock_system"], "user_quest": after.Tables["user_quest"],
		"user_memory_story": after.Tables["user_memory_story"], "user_item": after.Tables["user_item"],
		"user_accessory": after.Tables["user_accessory"], "opaque_future_table": after.Tables["opaque_future_table"],
	}); err != nil {
		t.Fatal(err)
	}
	status, out = storyAdminRequest(s, uid, request)
	if status != 200 || asInt(out["storyRewardReceiptRepairs"]) != 0 {
		t.Fatal("cleaned inbox enabled another repair", status, out)
	}
	assertStoryReceiptMaterials(t, pg, uid)
}

func TestAdminStoryReceiptRepairConcurrentPaysOnce(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, true)
	claims, _ := queuedStoryReceiptClaims(t, s, pg, uid, true)
	request := map[string]any{"storyRewardReceiptRepairs": claims}
	var wg sync.WaitGroup
	results := make(chan int64, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, out := storyAdminRequest(s, uid, request)
			if status != 200 {
				results <- -100
				return
			}
			results <- asInt(out["storyRewardReceiptRepairs"])
		}()
	}
	wg.Wait()
	close(results)
	var total int64
	for count := range results {
		total += count
	}
	if total != 4 {
		t.Fatal("concurrent repair duplicated or failed", total)
	}
	assertStoryReceiptMaterials(t, pg, uid)
}

func TestAdminStoryReceiptRepairRejectsPaidPendingForeignAndQuartz(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, true)
	claims, ids := queuedStoryReceiptClaims(t, s, pg, uid, false)
	before, _ := pg.ExportSnapshot(context.Background(), uid)
	status, out := storyAdminRequest(s, uid, map[string]any{"storyRewardReceiptRepairs": claims})
	after, _ := pg.ExportSnapshot(context.Background(), uid)
	if status < 400 || !reflect.DeepEqual(before, after) {
		t.Fatal("pending gift incorrectly repaired", status, out)
	}
	if err := pg.BeginSession(context.Background(), uid, "receipt-native-process", 2); err != nil {
		t.Fatal(err)
	}
	status, out = safetyPost(t, s, "/api/gift/receive", fmt.Sprint(uid), "receipt-native-process", 3, map[string]any{"clientGiftIds": ids})
	if status != 200 || asInt(out["code"]) != 0 {
		t.Fatal("normal receipt failed", status, out)
	}
	before = assertStoryReceiptMaterials(t, pg, uid)
	status, out = storyAdminRequest(s, uid, map[string]any{"storyRewardReceiptRepairs": claims})
	after, _ = pg.ExportSnapshot(context.Background(), uid)
	if status < 400 || !reflect.DeepEqual(before, after) {
		t.Fatal("fully paid gift incorrectly repaired", status, out)
	}
	for _, request := range []saveStoryReceiptRepair{
		{Kind: "quest", StoryID: 102, RewardID: 301, GiftID: ids[0]},
		{Kind: "memory", StoryID: 201, RewardID: 302, GiftID: claims[0].GiftID},
	} {
		status, out = storyAdminRequest(s, uid, map[string]any{"storyRewardReceiptRepairs": []saveStoryReceiptRepair{request}})
		if status < 400 {
			t.Fatal("quartz or foreign-story reward accepted", status, out)
		}
	}
}

func TestAdminStoryReceiptRepairFailureRollsBackMarkersAndRewards(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, true)
	claims, _ := queuedStoryReceiptClaims(t, s, pg, uid, true)
	before, _ := pg.ExportSnapshot(context.Background(), uid)
	broken := append([]saveStoryReceiptRepair(nil), claims...)
	broken[len(broken)-1].GiftID = 999999
	status, out := storyAdminRequest(s, uid, map[string]any{"storyRewardReceiptRepairs": broken})
	after, _ := pg.ExportSnapshot(context.Background(), uid)
	if status < 400 || !reflect.DeepEqual(before, after) {
		t.Fatal("failed repair changed save", status, out)
	}
	status, out = storyAdminRequest(s, uid, map[string]any{"storyRewardReceiptRepairs": claims})
	if status != 200 || asInt(out["storyRewardReceiptRepairs"]) != 4 {
		t.Fatal("rollback left payout markers", status, out)
	}
	assertStoryReceiptMaterials(t, pg, uid)
}

func TestStoryGiftReceiveConcurrentOnlyPaysOnce(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, true)
	_, ids := queuedStoryReceiptClaims(t, s, pg, uid, false)
	if err := pg.BeginSession(context.Background(), uid, "concurrent-receipt", 2); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make(chan bool, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			requestIDs := append([]int64(nil), ids...)
			requestIDs = append(requestIDs, ids[0])
			status, out := safetyPost(t, s, "/api/gift/receive", fmt.Sprint(uid), "concurrent-receipt", 3, map[string]any{"clientGiftIds": requestIDs})
			results <- status == 200 && asInt(out["code"]) == 0
		}()
	}
	wg.Wait()
	close(results)
	for ok := range results {
		if !ok {
			t.Fatal("concurrent receive failed")
		}
	}
	assertStoryReceiptMaterials(t, pg, uid)
}

func TestStoryGiftReceiveWriteFailureRollsBackAndCanRetry(t *testing.T) {
	s, pg, uid := newStoryAdmin(t, true)
	_, ids := queuedStoryReceiptClaims(t, s, pg, uid, false)
	ctx := context.Background()
	if err := pg.BeginSession(ctx, uid, "receipt-write-failure", 2); err != nil {
		t.Fatal(err)
	}
	before, err := pg.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, integrityDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	constraint := pgx.Identifier{fmt.Sprintf("receipt_reject_item_%d", uid)}.Sanitize()
	// Reject the inventory write after the callback has recorded settlements.
	// NOT VALID leaves the existing fixture untouched until it is written.
	if _, err := conn.Exec(ctx, fmt.Sprintf("ALTER TABLE user_state ADD CONSTRAINT %s CHECK (user_id <> %d OR table_name <> 'user_item') NOT VALID", constraint, uid)); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := conn.Exec(ctx, "ALTER TABLE user_state DROP CONSTRAINT IF EXISTS "+constraint); err != nil {
			t.Error(err)
		}
	}()
	status, out := safetyPost(t, s, "/api/gift/receive", fmt.Sprint(uid), "receipt-write-failure", 3, map[string]any{"clientGiftIds": ids})
	after, err := pg.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	var markers int
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM registration_gift_grants WHERE user_id=$1 AND gift_key LIKE 'gift-settlement/client/%'`, uid).Scan(&markers); err != nil {
		t.Fatal(err)
	}
	if (status == 200 && asInt(out["code"]) == 0) || !reflect.DeepEqual(before, after) || markers != 0 {
		t.Fatal("failed inventory write committed rewards, receipt flags or paid markers", status, out, markers)
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE user_state DROP CONSTRAINT "+constraint); err != nil {
		t.Fatal(err)
	}
	status, out = safetyPost(t, s, "/api/gift/receive", fmt.Sprint(uid), "receipt-write-failure", 4, map[string]any{"clientGiftIds": ids})
	if status != 200 || asInt(out["code"]) != 0 {
		t.Fatal("receipt could not retry after a failed write", status, out)
	}
	assertStoryReceiptMaterials(t, pg, uid)
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM registration_gift_grants WHERE user_id=$1 AND gift_key LIKE 'gift-settlement/client/%'`, uid).Scan(&markers); err != nil || markers != len(ids) {
		t.Fatal("successful retry did not retain settlement proof", markers, err)
	}
}
