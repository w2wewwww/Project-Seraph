package postgres

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/store"
)

func TestPGConcurrentPaidOnlyDebitsDoNotSpendFreeQuartz(t *testing.T) {
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, err := s.GetOrCreate(ctx, "synthetic-paid-debits")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ctx, acc.UserID, gem.Balance{Free: 1000, Paid: 7}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var settled atomic.Int64
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.MutateWithGems(ctx, acc.UserID, nil, func(map[string][]Row) (deltacomm.Deltas, store.GemChange, error) {
				return deltacomm.Deltas{}, store.GemChange{Consume: 1, ConsumePaidOnly: true, ConsumeReason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 100}}, nil
			})
			if err == nil {
				settled.Add(1)
			} else if !errors.Is(err, gem.ErrInsufficient) {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	balance, err := s.Get(ctx, acc.UserID)
	if err != nil || settled.Load() != 7 || balance != (gem.Balance{Free: 1000}) {
		t.Fatal("paid debit concurrency exceeded eligible balance", settled.Load(), balance, err)
	}
	entries, more, err := s.History(ctx, acc.UserID, 0, 20)
	if err != nil || more || len(entries) != 7 {
		t.Fatal("paid debit journal did not match committed transactions", entries, err)
	}
	for _, entry := range entries {
		if entry.Free != 0 || entry.Paid != -1 || entry.Reason.MasterLotteryID != 100 {
			t.Fatal("paid debit journal split wrong", entry)
		}
	}
}
