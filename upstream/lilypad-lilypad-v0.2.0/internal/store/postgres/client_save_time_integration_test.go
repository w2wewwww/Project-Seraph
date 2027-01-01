package postgres

import (
	"context"
	"errors"
	"fmt"
	"lilypad/internal/store"
	"math"
	"reflect"
	"testing"
	"time"
)

func clientSaveHistoryCount(t *testing.T, s *Store, uid int64) int {
	t.Helper()
	var count int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM player_data_history WHERE user_id=$1`, uid).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func clientSaveBarrier(t *testing.T, s *Store, uid int64) int64 {
	t.Helper()
	var barrier int64
	if err := s.pool.QueryRow(context.Background(), `SELECT write_barrier FROM accounts WHERE user_id=$1`, uid).Scan(&barrier); err != nil {
		t.Fatal(err)
	}
	return barrier
}

func TestQuantizedClientSaveStillRequiresCurrentBaseline(t *testing.T) {
	s, uid := safetyAccount(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, uid, 100); err != nil {
		t.Fatal(err)
	}
	old, err := s.ApplyDeltas(ctx, uid, storyDelta(false), nil)
	if err != nil {
		t.Fatal(err)
	}
	barrier := clientSaveBarrier(t, s, uid)
	current, err := s.ApplyClientDeltas(ctx, uid, storyDelta(true), old, time.Now().Unix()+1)
	if err != nil || current["user_story"] == old["user_story"] {
		t.Fatal("quantized current-baseline save was not committed", err)
	}
	want, err := s.ExportSnapshot(ctx, uid)
	if err != nil || want.Tables["user_story"][0]["_isClear"] != true || want.Balance.Free != 100 || want.Hashes["user_story"] != current["user_story"] {
		t.Fatal("quantized save changed unrelated state", err)
	}
	for _, tc := range []struct {
		name      string
		baselines map[string]string
		savedTime int64
	}{
		{"older baseline with quantized time", old, time.Now().Unix() + 1},
		{"missing baseline with quantized time", nil, time.Now().Unix() + 1},
		{"future time with current baseline", current, time.Now().Unix() + 3600},
		{"maximum time with current baseline", current, math.MaxInt64},
		{"zero time with current baseline", current, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := clientSaveHistoryCount(t, s, uid)
			if _, err := s.ApplyClientDeltas(ctx, uid, storyDelta(false), tc.baselines, tc.savedTime); !errors.Is(err, store.ErrConcurrency) {
				t.Fatal("invalid save was not rejected", err)
			}
			got, err := s.ExportSnapshot(ctx, uid)
			if err != nil || !reflect.DeepEqual(got, want) || clientSaveHistoryCount(t, s, uid) != history || clientSaveBarrier(t, s, uid) != barrier {
				t.Fatal("rejected save changed rows, tokens, wallet, history or barrier", err)
			}
		})
	}
	if err := s.ImportSnapshot(ctx, uid, want.Tables, nil); err != nil {
		t.Fatal(err)
	}
	barrier = clientSaveBarrier(t, s, uid)
	if barrier <= 0 {
		t.Fatal("save switch did not establish a positive barrier")
	}
	want, err = s.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	current = want.Hashes
	history := clientSaveHistoryCount(t, s, uid)
	if _, err := s.ApplyClientDeltas(ctx, uid, storyDelta(false), current, barrier); !errors.Is(err, store.ErrConcurrency) {
		t.Fatal("current baseline bypassed strict barrier", err)
	}
	got, err := s.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(got, want) || clientSaveHistoryCount(t, s, uid) != history || clientSaveBarrier(t, s, uid) != barrier {
		t.Fatal("barrier rejection changed save state", err)
	}
}

func TestQuantizedClientSaveRollsBackWithOuterTransaction(t *testing.T) {
	s, uid := safetyAccount(t)
	ctx := context.Background()
	if _, err := s.Add(ctx, uid, 100); err != nil {
		t.Fatal(err)
	}
	baseline, err := s.ApplyDeltas(ctx, uid, storyDelta(false), nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := s.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	barrier := clientSaveBarrier(t, s, uid)
	history := clientSaveHistoryCount(t, s, uid)
	abort := errors.New("synthetic transaction failure")
	err = s.RunPlayerTransaction(ctx, uid, func(inner context.Context) error {
		if _, err := s.ApplyClientDeltas(inner, uid, storyDelta(true), baseline, time.Now().Unix()+1); err != nil {
			return err
		}
		if _, err := s.Add(inner, uid, 1); err != nil {
			return err
		}
		rows, err := s.GetTables(inner, uid, []string{"user_story"})
		if err != nil || rows["user_story"][0]["_isClear"] != true {
			return fmt.Errorf("quantized write did not execute inside transaction")
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal("outer failure was not returned", err)
	}
	got, err := s.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(got, want) || clientSaveHistoryCount(t, s, uid) != history || clientSaveBarrier(t, s, uid) != barrier {
		t.Fatal("failed outer transaction committed quantized save, wallet, history or barrier", err)
	}
	// The rolled-back write must not make its old baseline stale.
	if _, err := s.ApplyClientDeltas(ctx, uid, storyDelta(true), baseline, time.Now().Unix()+1); err != nil {
		t.Fatal("rollback consumed the baseline", err)
	}
}
