package postgres

import (
	"context"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/store"
)

func newPaidCorrectionFixture(t *testing.T, balance gem.Balance) (*Store, int64, store.LotteryPaymentReference) {
	t.Helper()
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, err := s.GetOrCreate(ctx, "synthetic-paid-payment-correction")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ctx, acc.UserID, balance); err != nil {
		t.Fatal(err)
	}
	var ref store.LotteryPaymentReference
	if err := s.RunPlayerTransaction(ctx, acc.UserID, func(inner context.Context) error {
		_, err := s.MutateWithGems(inner, acc.UserID, nil, func(map[string][]Row) (deltacomm.Deltas, store.GemChange, error) {
			return deltacomm.Deltas{PutItems: map[string][]Row{"user_lottery": {{"_masterLotteryId": 100, "_drawCount": 1, "_step": 1}}}}, store.GemChange{Consume: 100, ConsumeReason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 100}}, nil
		})
		if err != nil {
			return err
		}
		return s.database(inner).QueryRow(inner, `SELECT max(id),txid_current() FROM gem_transactions WHERE user_id=$1`, acc.UserID).Scan(&ref.JournalID, &ref.HistoryTransactionID)
	}); err != nil {
		t.Fatal(err)
	}
	return s, acc.UserID, ref
}

func paidCorrectionReceiptCount(t *testing.T, s *Store, uid int64) int {
	t.Helper()
	var count int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM registration_gift_grants WHERE user_id=$1 AND gift_key LIKE 'lottery-paid-correction/%'`, uid).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestPGLotteryPaidCorrectionPreservesTotalDrawAndReceipts(t *testing.T) {
	for _, initialFree := range []int64{17, 100} {
		s, uid, ref := newPaidCorrectionFixture(t, gem.Balance{Free: initialFree, Paid: 500})
		ctx := context.Background()
		if _, err := s.Add(ctx, uid, 9); err != nil {
			t.Fatal(err)
		}
		before, err := s.ExportSnapshot(ctx, uid)
		if err != nil {
			t.Fatal(err)
		}
		evidence := lotteryOriginalPaymentEvidence(t, s, uid, ref)
		result, err := s.CorrectLotteryPaidPayments(ctx, uid, 100, []store.LotteryPaymentReference{ref, ref})
		if err != nil || len(result.Corrected) != 1 || result.FreeRestored != initialFree || result.PaidCharged != initialFree || result.Balance != (gem.Balance{Free: 9 + initialFree, Paid: 400}) || result.Balance.Total() != before.Balance.Total() {
			t.Fatal("paid correction changed total price or lost later gameplay", result, err)
		}
		after, err := s.ExportSnapshot(ctx, uid)
		if err != nil || !reflect.DeepEqual(before.Tables, after.Tables) || !reflect.DeepEqual(before.Hashes, after.Hashes) || paidCorrectionReceiptCount(t, s, uid) != 3 || lotteryOriginalPaymentEvidence(t, s, uid, ref) != evidence {
			t.Fatal("paid correction changed draw state or original evidence", after, err)
		}
		journal, _, err := s.History(ctx, uid, 0, 20)
		if err != nil || len(journal) != 4 || journal[0].Type != gem.TransactionIssue || journal[0].Free != initialFree || journal[1].Type != gem.TransactionConsume || journal[1].Paid != -initialFree || journal[1].Free != 0 {
			t.Fatal("correction journal does not match the funding transfer", journal, err)
		}
		retry, err := s.CorrectLotteryPaidPayments(ctx, uid, 100, []store.LotteryPaymentReference{ref})
		if err != nil || len(retry.Corrected) != 0 || len(retry.AlreadyCorrected) != 1 || retry.FreeRestored != 0 || retry.PaidCharged != 0 || retry.Balance != result.Balance {
			t.Fatal("paid correction retry transferred funds again", retry, err)
		}
		if err := s.ImportSnapshot(ctx, uid, before.Tables, &before.Balance); err != nil {
			t.Fatal(err)
		}
		retry, err = s.CorrectLotteryPaidPayments(ctx, uid, 100, []store.LotteryPaymentReference{ref})
		if err != nil || len(retry.AlreadyCorrected) != 1 || retry.FreeRestored != 0 || retry.PaidCharged != 0 || retry.Balance != before.Balance {
			t.Fatal("save restoration erased the correction receipt", retry, err)
		}
	}
}

func TestPGLotteryPaidCorrectionRejectsBadEvidenceAndInsufficientPaid(t *testing.T) {
	for _, name := range []string{"wrong_lottery", "wrong_history", "foreign_player", "bad_batch", "insufficient_paid"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, uid, ref := newPaidCorrectionFixture(t, gem.Balance{Free: 100, Paid: 500})
			target, lotteryID := uid, int64(100)
			refs := []store.LotteryPaymentReference{ref}
			switch name {
			case "wrong_lottery":
				lotteryID = 101
			case "wrong_history":
				refs[0].HistoryTransactionID += 100000
			case "foreign_player":
				other, err := s.GetOrCreate(ctx, "synthetic-foreign-paid-correction")
				if err != nil {
					t.Fatal(err)
				}
				target = other.UserID
				if _, err := s.Set(ctx, target, gem.Balance{Free: 20, Paid: 500}); err != nil {
					t.Fatal(err)
				}
			case "bad_batch":
				refs = append(refs, store.LotteryPaymentReference{JournalID: ref.JournalID + 100000, HistoryTransactionID: ref.HistoryTransactionID + 100000})
			case "insufficient_paid":
				if _, err := s.Set(ctx, target, gem.Balance{Free: 10000, Paid: 99}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := s.ExportSnapshot(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.CorrectLotteryPaidPayments(ctx, target, lotteryID, refs); err == nil {
				t.Fatal("unproved or unaffordable correction settled")
			}
			after, err := s.ExportSnapshot(ctx, target)
			if err != nil || !reflect.DeepEqual(before, after) || paidCorrectionReceiptCount(t, s, target) != 0 {
				t.Fatal("rejected correction left credit, debit or receipts", after, err)
			}
		})
	}
}

func TestPGLotteryPaidCorrectionConcurrentRequestsTransferOnce(t *testing.T) {
	ctx := context.Background()
	s, uid, ref := newPaidCorrectionFixture(t, gem.Balance{Free: 100, Paid: 500})
	var wg sync.WaitGroup
	var corrected, already atomic.Int64
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := s.CorrectLotteryPaidPayments(ctx, uid, 100, []store.LotteryPaymentReference{ref})
			if err != nil {
				t.Error(err)
				return
			}
			corrected.Add(int64(len(result.Corrected)))
			already.Add(int64(len(result.AlreadyCorrected)))
		}()
	}
	wg.Wait()
	balance, err := s.Get(ctx, uid)
	if err != nil || corrected.Load() != 1 || already.Load() != 9 || balance != (gem.Balance{Free: 100, Paid: 400}) || paidCorrectionReceiptCount(t, s, uid) != 3 {
		t.Fatal("concurrent corrections changed funds more than once", balance, corrected.Load(), already.Load(), err)
	}
}

func TestPGLotteryPaidCorrectionJournalFailureRollsBackBothBalances(t *testing.T) {
	ctx := context.Background()
	s, uid, ref := newPaidCorrectionFixture(t, gem.Balance{Free: 100, Paid: 500})
	before, err := s.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `CREATE FUNCTION fail_paid_correction_journal() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'synthetic paid correction journal failure'; END $$;
		CREATE TRIGGER fail_paid_correction_journal BEFORE INSERT ON gem_transactions FOR EACH ROW EXECUTE FUNCTION fail_paid_correction_journal()`); err != nil {
		t.Fatal(err)
	}
	drop := func() {
		if _, err := s.pool.Exec(ctx, `DROP TRIGGER IF EXISTS fail_paid_correction_journal ON gem_transactions; DROP FUNCTION IF EXISTS fail_paid_correction_journal()`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(drop)
	if err := s.withTx(ctx, func(tx pgx.Tx) error {
		inner := context.WithValue(ctx, transactionKey{}, tx)
		if _, err := s.CorrectLotteryPaidPayments(inner, uid, 100, []store.LotteryPaymentReference{ref}); err == nil {
			t.Error("journal failure acknowledged a correction")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := s.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(before, after) || paidCorrectionReceiptCount(t, s, uid) != 0 {
		t.Fatal("journal failure left a partial funding transfer", after, err)
	}
	drop()
	result, err := s.CorrectLotteryPaidPayments(ctx, uid, 100, []store.LotteryPaymentReference{ref})
	if err != nil || len(result.Corrected) != 1 {
		t.Fatal("rolled-back correction could not retry", result, err)
	}
}
