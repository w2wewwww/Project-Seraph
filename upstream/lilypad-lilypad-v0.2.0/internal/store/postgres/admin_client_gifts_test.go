package postgres

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/store"
)

func syntheticClientGift(key string, id int64) store.RegistrationGift {
	return store.RegistrationGift{Key: key, Row: Row{
		"_giftId": id, "_masterRewardId": int64(10), "_masterReasonId": int64(20),
		"_campaignRate": int64(10000), "_isReceived": false, "_receivedAt": int64(0),
	}}
}

func TestPGAdminClientGiftKeysSurviveInboxCleanup(t *testing.T) {
	s := freshStore(t, nil)
	ctx := context.Background()
	a, err := s.GetOrCreate(ctx, "synthetic-story-gifts")
	if err != nil {
		t.Fatal(err)
	}
	gift := syntheticClientGift("admin-story-reward/quest/1/10", 100)
	count, err := s.MintAdminClientGifts(ctx, a.UserID, 1000, []store.RegistrationGift{gift, gift})
	if err != nil || count != 1 {
		t.Fatal("duplicate batch issuance", count, err)
	}
	if _, err := s.ApplyDeltas(ctx, a.UserID, deltacomm.Deltas{
		DeleteItems: map[string][]Row{"user_client_gift": {{"_giftId": int64(100)}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	gift.Row["_giftId"] = int64(101)
	count, err = s.MintAdminClientGifts(ctx, a.UserID, 1000, []store.RegistrationGift{gift})
	if err != nil || count != 0 {
		t.Fatal("cleaned gift was issued again", count, err)
	}
	rows, _ := s.GetTables(ctx, a.UserID, []string{"user_client_gift"})
	if len(rows["user_client_gift"]) != 0 {
		t.Fatal("repeated issuance changed inbox")
	}
}

func TestPGAdminClientGiftCollisionAndExpiryRollback(t *testing.T) {
	s := freshStore(t, nil)
	ctx := context.Background()
	a, _ := s.GetOrCreate(ctx, "synthetic-collision")
	first := syntheticClientGift("admin-story-reward/quest/1/10", 100)
	if _, err := s.MintAdminClientGifts(ctx, a.UserID, 1000, []store.RegistrationGift{first}); err != nil {
		t.Fatal(err)
	}
	before, _ := s.ExportSnapshot(ctx, a.UserID)
	collision := syntheticClientGift("admin-story-reward/quest/2/10", 100)
	if _, err := s.MintAdminClientGifts(ctx, a.UserID, 1000, []store.RegistrationGift{collision}); err == nil {
		t.Fatal("gift identity collision accepted")
	}
	if _, err := s.MintAdminClientGifts(ctx, a.UserID, math.MaxInt64, []store.RegistrationGift{collision}); err == nil {
		t.Fatal("overflowing expiry accepted")
	}
	after, _ := s.ExportSnapshot(ctx, a.UserID)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("failed issuance changed save")
	}
	collision.Row["_giftId"] = int64(101)
	if count, err := s.MintAdminClientGifts(ctx, a.UserID, 1000, []store.RegistrationGift{collision}); err != nil || count != 1 {
		t.Fatal("failure consumed the issuance key", count, err)
	}
}

func TestPGPlayerTransactionRollsBackNestedSaveWalletAndGifts(t *testing.T) {
	s := freshStore(t, nil)
	ctx := context.Background()
	a, _ := s.GetOrCreate(ctx, "synthetic-admin-rollback")
	if err := s.ImportTables(ctx, a.UserID, map[string][]Row{"user_profile": {{"_rank": int64(1)}}}); err != nil {
		t.Fatal(err)
	}
	before, _ := s.ExportSnapshot(ctx, a.UserID)
	wantErr := errors.New("synthetic outer failure")
	gift := syntheticClientGift("admin-story-reward/memory/1/10", 100)
	err := s.RunPlayerTransaction(ctx, a.UserID, func(ctx context.Context) error {
		if count, err := s.MintAdminClientGifts(ctx, a.UserID, 1000, []store.RegistrationGift{gift}); err != nil || count != 1 {
			return errors.New("gift setup failed")
		}
		if _, err := s.MutateWithGems(ctx, a.UserID, []string{"user_profile"}, func(tables map[string][]Row) (deltacomm.Deltas, store.GemChange, error) {
			tables["user_profile"][0]["_rank"] = int64(2)
			return deltacomm.Deltas{PutItems: map[string][]Row{"user_profile": tables["user_profile"]}}, store.GemChange{Add: 50}, nil
		}); err != nil {
			return err
		}
		return wantErr
	})
	if !errors.Is(err, wantErr) {
		t.Fatal(err)
	}
	after, _ := s.ExportSnapshot(ctx, a.UserID)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("nested mutations escaped the outer transaction")
	}
	balance, _ := s.Get(ctx, a.UserID)
	if balance != (gem.Balance{}) {
		t.Fatal("rolled-back wallet credit remained", balance)
	}
	if count, err := s.MintAdminClientGifts(ctx, a.UserID, 1000, []store.RegistrationGift{gift}); err != nil || count != 1 {
		t.Fatal("outer failure consumed issuance key", count, err)
	}
}
