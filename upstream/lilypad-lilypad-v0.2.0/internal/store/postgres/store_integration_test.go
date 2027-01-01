package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/store"
)

// dsnOrSkip returns the test DSN or skips the test when none is configured, so
// the suite stays green without a database.
func dsnOrSkip(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("LILYPAD_TEST_DSN")
	if dsn == "" {
		t.Skip("LILYPAD_TEST_DSN not set; skipping Postgres integration test")
	}
	return dsn
}

func freshStore(t *testing.T, seed map[string][]Row) *Store {
	t.Helper()
	ctx := context.Background()
	s, err := New(ctx, dsnOrSkip(t), seed)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// Isolate: clear state tables (dedicated test database).
	if err := s.withTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM user_state; DELETE FROM gems; DELETE FROM gem_transactions; DELETE FROM user_state_tokens; DELETE FROM player_data_history; DELETE FROM accounts; DELETE FROM platform_requestor_bindings; DELETE FROM request_results`)
		return err
	}); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestPGGems(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, _ := s.GetOrCreate(ctx, "xuid-gem")

	// Absent row reads as zero.
	b, err := s.Get(ctx, acc.UserID)
	if err != nil || b.Free != 0 || b.Paid != 0 {
		t.Fatalf("empty balance: %+v err=%v", b, err)
	}
	// Add free.
	if b, err = s.Add(ctx, acc.UserID, 500); err != nil || b.Free != 500 || b.Paid != 0 {
		t.Fatalf("add: %+v err=%v", b, err)
	}
	// Consume within free.
	if b, err = s.Consume(ctx, acc.UserID, 300); err != nil || b.Free != 200 {
		t.Fatalf("consume: %+v err=%v", b, err)
	}
	// Insufficient -> ErrInsufficient, balance unchanged.
	if _, err = s.Consume(ctx, acc.UserID, 1000); !errors.Is(err, gem.ErrInsufficient) {
		t.Fatalf("want ErrInsufficient, got %v", err)
	}
	if b, _ = s.Get(ctx, acc.UserID); b.Free != 200 {
		t.Fatalf("balance changed after insufficient: %+v", b)
	}
}

func TestPGGemsConcurrentConsume(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, _ := s.GetOrCreate(ctx, "xuid-gem-cc")
	if _, err := s.Add(ctx, acc.UserID, 10); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var okCount int64
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Consume(ctx, acc.UserID, 1); err == nil {
				atomic.AddInt64(&okCount, 1)
			}
		}()
	}
	wg.Wait()
	if okCount != 10 {
		t.Fatalf("want exactly 10 successful consumes, got %d", okCount)
	}
	if b, _ := s.Get(ctx, acc.UserID); b.Free != 0 || b.Paid != 0 {
		t.Fatalf("balance not drained to zero: %+v", b)
	}
}

func TestPGUserExists(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, _ := s.GetOrCreate(ctx, "xuid-ue")
	if ok, err := s.UserExists(ctx, acc.UserID); err != nil || !ok {
		t.Fatalf("existing user: ok=%v err=%v", ok, err)
	}
	if ok, err := s.UserExists(ctx, 424242); err != nil || ok {
		t.Fatalf("absent user should be false: ok=%v err=%v", ok, err)
	}
}

func TestPGGetOrCreateStable(t *testing.T) {
	s := freshStore(t, nil)
	ctx := context.Background()
	a1, err := s.GetOrCreate(ctx, "xuid-1")
	if err != nil {
		t.Fatal(err)
	}
	a2, err := s.GetOrCreate(ctx, "xuid-1")
	if err != nil {
		t.Fatal(err)
	}
	if a1.UserID != a2.UserID {
		t.Fatalf("userId not stable: %d vs %d", a1.UserID, a2.UserID)
	}
	b, _ := s.GetOrCreate(ctx, "xuid-2")
	if b.UserID == a1.UserID {
		t.Fatal("distinct xuids must get distinct userIds")
	}
}

func TestPGRequestorBindingPersistsAcrossStore(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	if err := s.BindRequestor(ctx, "requestor-1", "xuid-1"); err != nil {
		t.Fatal(err)
	}
	got, err := s.XUIDForRequestor(ctx, "requestor-1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "xuid-1" {
		t.Fatalf("binding xuid = %q, want xuid-1", got)
	}

	dsn := os.Getenv("LILYPAD_TEST_DSN")
	s2, err := New(ctx, dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s2.Close)
	got, err = s2.XUIDForRequestor(ctx, "requestor-1")
	if err != nil {
		t.Fatal(err)
	}
	if got != "xuid-1" {
		t.Fatalf("binding after reopen = %q, want xuid-1", got)
	}
}

func TestPGPushPullRoundTripAndPersist(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, _ := s.GetOrCreate(ctx, "xuid-rt")

	d := deltacomm.Deltas{
		PutItems: map[string][]Row{
			"user_card":    {{"_masterCardId": 1001101, "lvl": 1}, {"_masterCardId": 1001201, "lvl": 1}},
			"user_version": {{"_bundleVersion": "1.1.0"}},
		},
	}
	hashes, err := s.ApplyDeltas(ctx, acc.UserID, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(hashes) != 2 || len(hashes["user_card"]) != 32 {
		t.Fatalf("push hashes wrong: %v", hashes)
	}

	got, err := s.GetTables(ctx, acc.UserID, []string{"user_card", "user_version", "user_item"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got["user_card"]) != 2 {
		t.Fatalf("user_card rows: %v", got["user_card"])
	}
	if len(got["user_item"]) != 0 {
		t.Fatalf("absent table must be empty: %v", got["user_item"])
	}

	// Upsert one card; row count stays 2.
	_, err = s.ApplyDeltas(ctx, acc.UserID, deltacomm.Deltas{
		PutItems: map[string][]Row{"user_card": {{"_masterCardId": 1001101, "lvl": 9}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	got2, _ := s.GetTables(ctx, acc.UserID, []string{"user_card"})
	if len(got2["user_card"]) != 2 {
		t.Fatalf("upsert changed row count: %v", got2["user_card"])
	}

	// Reopen the store: state must survive (persistence).
	s.Close()
	s2, err := New(ctx, os.Getenv("LILYPAD_TEST_DSN"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s2.Close)
	persisted, _ := s2.GetTables(ctx, acc.UserID, []string{"user_card"})
	if len(persisted["user_card"]) != 2 {
		t.Fatalf("state did not persist across restart: %v", persisted)
	}
	h, _ := s2.AllHashes(ctx, acc.UserID)
	if h["user_version"] == "" {
		t.Fatalf("hashes missing after restart: %v", h)
	}
}

func TestPGConcurrencyBaselineConflict(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, _ := s.GetOrCreate(ctx, "xuid-cc")
	h, err := s.ApplyDeltas(ctx, acc.UserID,
		deltacomm.Deltas{PutItems: map[string][]Row{"user_version": {{"_bundleVersion": "1"}}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Correct baseline succeeds.
	if _, err := s.ApplyDeltas(ctx, acc.UserID,
		deltacomm.Deltas{PutItems: map[string][]Row{"user_version": {{"_bundleVersion": "2"}}}},
		map[string]string{"user_version": h["user_version"]}); err != nil {
		t.Fatalf("matching baseline should succeed: %v", err)
	}
	// Stale baseline is rejected.
	if _, err := s.ApplyDeltas(ctx, acc.UserID,
		deltacomm.Deltas{PutItems: map[string][]Row{"user_version": {{"_bundleVersion": "3"}}}},
		map[string]string{"user_version": "stalehashvalue"}); err == nil {
		t.Fatal("stale baseline must be rejected")
	}
}

func TestPGSeedNewPlayer(t *testing.T) {
	ctx := context.Background()
	seed := map[string][]Row{"user_card": {{"_masterCardId": 1001101}}}
	s := freshStore(t, seed)
	acc, _ := s.GetOrCreate(ctx, "xuid-seed")
	got, _ := s.GetTables(ctx, acc.UserID, []string{"user_card"})
	if len(got["user_card"]) != 1 {
		t.Fatalf("new player not seeded: %v", got)
	}
}

func TestPGInvalidateSessions(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, _ := s.GetOrCreate(ctx, "xuid-kick")

	if err := s.SetSessionBase(ctx, acc.UserID, 1000); err != nil {
		t.Fatal(err)
	}
	if err := s.InvalidateSessions(ctx, acc.UserID); err != nil {
		t.Fatal(err)
	}
	base, err := s.SessionBase(ctx, acc.UserID)
	if err != nil {
		t.Fatal(err)
	}
	// Import is a login-at-now: base is wall-clock unix time (same order as
	// a fresh client's x-msgid), not a magic future stamp.
	if base < 1_700_000_000 {
		t.Fatalf("session base %d is not a unix-now stamp", base)
	}

	// A still-higher base (concurrent newer login) must not be lowered.
	high := base + 10_000_000
	if err := s.SetSessionBase(ctx, acc.UserID, high); err != nil {
		t.Fatal(err)
	}
	if err := s.InvalidateSessions(ctx, acc.UserID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.SessionBase(ctx, acc.UserID)
	if got != high {
		t.Fatalf("invalidate lowered a higher base: got %d want %d", got, high)
	}
}

func pgRegistrationGift(key string, id int64) store.RegistrationGift {
	return store.RegistrationGift{Key: key, Row: Row{
		"_giftId": id, "_rewardCategory": int64(1), "_itemId": int64(700), "_itemNum": int64(10),
		"_masterReasonId": int64(900), "_masterRewardId": int64(600), "_isReceived": false,
		"_registeredAt": int64(0), "_startAt": int64(0), "_expiredAt": int64(0), "_receivedAt": int64(0),
	}}
}

func pgRegistrationGrantCount(t *testing.T, s *Store, userID int64) int {
	t.Helper()
	var count int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM registration_gift_grants WHERE user_id=$1`, userID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestPGRegistrationGiftsMintAndDeduplicate(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if n, err := s.MintRegistrationGifts(cancelled, -1, 30*86400, nil); err != nil || n != 0 {
		t.Fatalf("empty gifts: minted=%d err=%v", n, err)
	}
	acc, err := s.GetOrCreate(ctx, "registration-mint")
	if err != nil {
		t.Fatal(err)
	}
	createdAt := time.Now().Truncate(time.Second).Add(-time.Hour)
	if _, err := s.pool.Exec(ctx, `UPDATE accounts SET created_at=$2 WHERE user_id=$1`, acc.UserID, createdAt); err != nil {
		t.Fatal(err)
	}
	unrelated := pgRegistrationGift("unrelated", 100).Row
	if _, err := s.ApplyDeltas(ctx, acc.UserID, deltacomm.Deltas{
		PutItems: map[string][]Row{"user_server_gift": {unrelated}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	before, err := s.AllHashes(ctx, acc.UserID)
	if err != nil {
		t.Fatal(err)
	}
	gifts := []store.RegistrationGift{
		pgRegistrationGift("reward-a", 101), pgRegistrationGift("reward-a", 102), pgRegistrationGift("reward-b", 103),
	}
	const window = int64(30 * 86400)
	if n, err := s.MintRegistrationGifts(ctx, acc.UserID, window, gifts); err != nil || n != 2 {
		t.Fatalf("first mint: minted=%d err=%v", n, err)
	}
	want := []Row{unrelated}
	for _, i := range []int{0, 2} {
		row := maps.Clone(gifts[i].Row)
		row["_registeredAt"] = createdAt.Unix()
		row["_startAt"] = createdAt.Unix()
		row["_expiredAt"] = createdAt.Unix() + window
		want = append(want, row)
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	want, err = unmarshalRows(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTables(ctx, acc.UserID, []string{"user_server_gift"})
	if err != nil || !reflect.DeepEqual(got["user_server_gift"], want) {
		t.Fatalf("gift shape: got=%v want=%v err=%v", got, want, err)
	}
	for _, gift := range gifts {
		for _, field := range []string{"_registeredAt", "_startAt", "_expiredAt"} {
			if gift.Row[field] != int64(0) {
				t.Fatalf("input row mutated: %v", gift)
			}
		}
	}
	hashes, err := s.AllHashes(ctx, acc.UserID)
	if err != nil || len(hashes["user_server_gift"]) != 32 || hashes["user_server_gift"] == before["user_server_gift"] {
		t.Fatalf("mint must update inbox token: hashes=%v err=%v", hashes, err)
	}
	var savedHash string
	if err := s.pool.QueryRow(ctx, `SELECT hash FROM user_state WHERE user_id=$1 AND table_name='user_server_gift'`, acc.UserID).Scan(&savedHash); err != nil {
		t.Fatal(err)
	}
	if savedHash != hashes["user_server_gift"] {
		t.Fatalf("saved hash=%q token=%q", savedHash, hashes["user_server_gift"])
	}
	for i := 0; i < 2; i++ {
		if n, err := s.MintRegistrationGifts(ctx, acc.UserID, window, []store.RegistrationGift{
			pgRegistrationGift("reward-a", 201), pgRegistrationGift("reward-a", 202), pgRegistrationGift("reward-b", 203),
		}); err != nil || n != 0 {
			t.Fatalf("repeated keys: minted=%d err=%v", n, err)
		}
	}
	after, err := s.AllHashes(ctx, acc.UserID)
	if err != nil || !reflect.DeepEqual(after, hashes) {
		t.Fatalf("no-op changed hashes: got=%v want=%v err=%v", after, hashes, err)
	}
	if count := pgRegistrationGrantCount(t, s, acc.UserID); count != 2 {
		t.Fatalf("grant count=%d, want 2", count)
	}
	other, err := s.GetOrCreate(ctx, "registration-other-player")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.MintRegistrationGifts(ctx, other.UserID, window, gifts); err != nil || n != 2 {
		t.Fatalf("separate player: minted=%d err=%v", n, err)
	}
}

func TestPGRegistrationGiftsSurviveInboxRemoval(t *testing.T) {
	for _, removal := range []string{"delete", "import"} {
		t.Run(removal, func(t *testing.T) {
			ctx := context.Background()
			s := freshStore(t, nil)
			acc, err := s.GetOrCreate(ctx, "registration-removal")
			if err != nil {
				t.Fatal(err)
			}
			gifts := []store.RegistrationGift{pgRegistrationGift("reward-a", 101)}
			if n, err := s.MintRegistrationGifts(ctx, acc.UserID, 30*86400, gifts); err != nil || n != 1 {
				t.Fatalf("first mint: minted=%d err=%v", n, err)
			}
			if removal == "delete" {
				_, err = s.ApplyDeltas(ctx, acc.UserID, deltacomm.Deltas{
					DeleteItems: map[string][]Row{"user_server_gift": {{"_giftId": 101}}},
				}, nil)
			} else {
				err = s.ImportTables(ctx, acc.UserID, map[string][]Row{
					"user_profile": {{"_registeredAt": time.Now().Unix()}},
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := s.AllHashes(ctx, acc.UserID)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := s.MintRegistrationGifts(ctx, acc.UserID, 30*86400, []store.RegistrationGift{
				pgRegistrationGift("reward-a", 102),
			}); err != nil || n != 0 {
				t.Fatalf("remint after %s: minted=%d err=%v", removal, n, err)
			}
			got, err := s.GetTables(ctx, acc.UserID, []string{"user_server_gift"})
			if err != nil || len(got["user_server_gift"]) != 0 {
				t.Fatalf("inbox repopulated: %v err=%v", got, err)
			}
			after, err := s.AllHashes(ctx, acc.UserID)
			if err != nil || !reflect.DeepEqual(after, before) {
				t.Fatalf("remint changed hashes: got=%v want=%v err=%v", after, before, err)
			}
			if count := pgRegistrationGrantCount(t, s, acc.UserID); count != 1 {
				t.Fatalf("grant ledger lost after %s: count=%d", removal, count)
			}
		})
	}
}

func TestPGRegistrationGiftsUseAccountCreation(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration
	}{
		{"old", 31 * 24 * time.Hour},
		{"boundary", 30 * 24 * time.Hour},
		{"future", -24 * time.Hour},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s := freshStore(t, nil)
			acc, err := s.GetOrCreate(ctx, "registration-ineligible")
			if err != nil {
				t.Fatal(err)
			}
			createdAt := time.Now().Truncate(time.Second).Add(-tc.age)
			if _, err := s.pool.Exec(ctx, `UPDATE accounts SET created_at=$2 WHERE user_id=$1`, acc.UserID, createdAt); err != nil {
				t.Fatal(err)
			}
			gifts := []store.RegistrationGift{pgRegistrationGift("reward-a", 101)}
			if n, err := s.MintRegistrationGifts(ctx, acc.UserID, 30*86400, gifts); err != nil || n != 0 {
				t.Fatalf("ineligible account: minted=%d err=%v", n, err)
			}
			if _, err := s.ApplyDeltas(ctx, acc.UserID, deltacomm.Deltas{
				PutItems: map[string][]Row{"user_profile": {{"_registeredAt": time.Now().Unix()}}},
			}, nil); err != nil {
				t.Fatal(err)
			}
			if n, err := s.MintRegistrationGifts(ctx, acc.UserID, 30*86400, gifts); err != nil || n != 0 {
				t.Fatalf("profile changed eligibility: minted=%d err=%v", n, err)
			}
			if count := pgRegistrationGrantCount(t, s, acc.UserID); count != 0 {
				t.Fatalf("ineligible account has %d grants", count)
			}
			hashes, err := s.AllHashes(ctx, acc.UserID)
			if err != nil || hashes["user_server_gift"] != "" {
				t.Fatalf("ineligible account has inbox token: %v err=%v", hashes, err)
			}
		})
	}
}

func TestPGRegistrationGiftsRollback(t *testing.T) {
	for _, nested := range []bool{false, true} {
		name := "transaction"
		if nested {
			name = "savepoint"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := freshStore(t, nil)
			acc, err := s.GetOrCreate(ctx, "registration-rollback")
			if err != nil {
				t.Fatal(err)
			}
			bad := pgRegistrationGift("reward-b", 102)
			delete(bad.Row, "_giftId")
			fail := func(ctx context.Context) {
				t.Helper()
				if n, err := s.MintRegistrationGifts(ctx, acc.UserID, 30*86400, []store.RegistrationGift{
					pgRegistrationGift("reward-a", 101), bad,
				}); err == nil || n != 0 {
					t.Fatalf("malformed row: minted=%d err=%v", n, err)
				}
			}
			if nested {
				err = s.withTx(ctx, func(tx pgx.Tx) error {
					fail(context.WithValue(ctx, transactionKey{}, tx))
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
			} else {
				fail(ctx)
			}
			if count := pgRegistrationGrantCount(t, s, acc.UserID); count != 0 {
				t.Fatalf("failed mint committed %d grants", count)
			}
			got, err := s.GetTables(ctx, acc.UserID, []string{"user_server_gift"})
			if err != nil || len(got["user_server_gift"]) != 0 {
				t.Fatalf("failed mint persisted inbox: %v err=%v", got, err)
			}
			hashes, err := s.AllHashes(ctx, acc.UserID)
			if err != nil || hashes["user_server_gift"] != "" {
				t.Fatalf("failed mint persisted token: %v err=%v", hashes, err)
			}
			if n, err := s.MintRegistrationGifts(ctx, acc.UserID, 30*86400, []store.RegistrationGift{
				pgRegistrationGift("reward-a", 201), pgRegistrationGift("reward-b", 202),
			}); err != nil || n != 2 {
				t.Fatalf("retry after rollback: minted=%d err=%v", n, err)
			}
			if count := pgRegistrationGrantCount(t, s, acc.UserID); count != 2 {
				t.Fatalf("retry grant count=%d, want 2", count)
			}
		})
	}
}

func TestPGRegistrationGiftsConcurrent(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, err := s.GetOrCreate(ctx, "registration-concurrent")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var minted atomic.Int64
	start := make(chan struct{})
	for i := int64(0); i < 16; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			<-start
			n, err := s.MintRegistrationGifts(ctx, acc.UserID, 30*86400, []store.RegistrationGift{
				pgRegistrationGift("reward-a", 100+id),
			})
			if err != nil {
				t.Errorf("concurrent mint: %v", err)
			}
			minted.Add(int64(n))
		}(i)
	}
	close(start)
	wg.Wait()
	if n := minted.Load(); n != 1 {
		t.Fatalf("concurrent minted=%d, want 1", n)
	}
	got, err := s.GetTables(ctx, acc.UserID, []string{"user_server_gift"})
	if err != nil || len(got["user_server_gift"]) != 1 {
		t.Fatalf("concurrent inbox: %v err=%v", got, err)
	}
	if count := pgRegistrationGrantCount(t, s, acc.UserID); count != 1 {
		t.Fatalf("concurrent grant count=%d, want 1", count)
	}
}
