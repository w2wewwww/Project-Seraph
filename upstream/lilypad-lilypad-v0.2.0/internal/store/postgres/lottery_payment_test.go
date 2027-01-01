package postgres

import (
	"context"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/store"
)

func makeLotteryDoublePayment(t *testing.T, s *Store, uid, ticketsLeft, cost int64) store.LotteryPaymentReference {
	t.Helper()
	ctx := context.Background()
	var ref store.LotteryPaymentReference
	if err := s.RunPlayerTransaction(ctx, uid, func(inner context.Context) error {
		_, err := s.MutateWithGems(inner, uid, []string{"user_item"}, func(map[string][]Row) (deltacomm.Deltas, store.GemChange, error) {
			return deltacomm.Deltas{PutItems: map[string][]Row{
				"user_item":    {{"_id": 701, "_num": ticketsLeft}},
				"user_lottery": {{"_masterLotteryId": 100, "_drawCount": 2 - ticketsLeft}},
			}}, store.GemChange{Consume: cost, ConsumeReason: gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 100}}, nil
		})
		if err != nil {
			return err
		}
		return s.database(inner).QueryRow(inner, `SELECT max(id),txid_current() FROM gem_transactions WHERE user_id=$1`, uid).Scan(&ref.JournalID, &ref.HistoryTransactionID)
	}); err != nil {
		t.Fatal(err)
	}
	return ref
}

func newLotteryRefundFixture(t *testing.T) (*Store, int64, store.LotteryPaymentReference) {
	t.Helper()
	ctx := context.Background()
	s := freshStore(t, nil)
	acc, err := s.GetOrCreate(ctx, "synthetic-lottery-ticket-refund")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ctx, acc.UserID, gem.Balance{Free: 17, Paid: 500}); err != nil {
		t.Fatal(err)
	}
	if err := s.ImportTables(ctx, acc.UserID, map[string][]Row{
		"user_item":    {{"_id": 701, "_num": 2, "_future": 91}},
		"user_lottery": {{"_masterLotteryId": 100, "_drawCount": 0}},
	}); err != nil {
		t.Fatal(err)
	}
	return s, acc.UserID, makeLotteryDoublePayment(t, s, acc.UserID, 1, 100)
}

func lotteryRefundReceiptCount(t *testing.T, s *Store, uid int64) int {
	t.Helper()
	var count int
	if err := s.pool.QueryRow(context.Background(), `SELECT count(*) FROM registration_gift_grants WHERE user_id=$1 AND gift_key LIKE 'lottery-ticket-refund/%'`, uid).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func lotteryOriginalPaymentEvidence(t *testing.T, s *Store, uid int64, ref store.LotteryPaymentReference) string {
	t.Helper()
	var evidence string
	if err := s.pool.QueryRow(context.Background(), `SELECT jsonb_build_object(
		'journal',(SELECT to_jsonb(j) FROM gem_transactions j WHERE user_id=$1 AND id=$2),
		'history',(SELECT jsonb_agg(to_jsonb(h) ORDER BY id) FROM player_data_history h WHERE user_id=$1 AND transaction_id=$3))::text`, uid, ref.JournalID, ref.HistoryTransactionID).Scan(&evidence); err != nil {
		t.Fatal(err)
	}
	return evidence
}

func TestPGLotteryRefundPreservesFundingAndDurableReceipts(t *testing.T) {
	ctx := context.Background()
	s, uid, ref := newLotteryRefundFixture(t)
	// Later gameplay must remain in the current wallet when the old debit is refunded.
	if _, err := s.Add(ctx, uid, 9); err != nil {
		t.Fatal(err)
	}
	before, err := s.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	evidence := lotteryOriginalPaymentEvidence(t, s, uid, ref)
	result, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{ref, ref})
	if err != nil || len(result.Refunded) != 1 || len(result.AlreadyRefunded) != 0 || result.FreeCredited != 17 || result.PaidCredited != 83 || result.Balance != (gem.Balance{Free: 26, Paid: 500}) {
		t.Fatal("refund lost the original funding or credited duplicate evidence", result, err)
	}
	after, err := s.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(before.Tables, after.Tables) || !reflect.DeepEqual(before.Hashes, after.Hashes) || after.Balance != result.Balance {
		t.Fatal("refund changed inventory, draw results or table versions", after, err)
	}
	if lotteryOriginalPaymentEvidence(t, s, uid, ref) != evidence || lotteryRefundReceiptCount(t, s, uid) != 3 {
		t.Fatal("refund changed original evidence or omitted durable receipts")
	}
	journal, more, err := s.History(ctx, uid, 0, 20)
	if err != nil || more || len(journal) != 4 || journal[0].Type != gem.TransactionIssue || journal[0].Paid != 83 || journal[0].Free != 0 || journal[1].Type != gem.TransactionIssue || journal[1].Free != 17 || journal[1].Paid != 0 || journal[0].Reason.MasterLotteryID != 100 {
		t.Fatal("refund journal does not preserve split funding", journal, err)
	}
	retry, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{ref})
	if err != nil || len(retry.Refunded) != 0 || len(retry.AlreadyRefunded) != 1 || retry.FreeCredited != 0 || retry.PaidCredited != 0 || retry.Balance != result.Balance {
		t.Fatal("refund retry paid again", retry, err)
	}
	// The same journal cannot be rebound to a different recovery transaction.
	wrongPair := store.LotteryPaymentReference{JournalID: ref.JournalID, HistoryTransactionID: ref.HistoryTransactionID + 1}
	if _, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{wrongPair}); err == nil {
		t.Fatal("already-refunded journal was rebound")
	}
	// Save restoration does not erase administrative refund receipts.
	if err := s.ImportSnapshot(ctx, uid, before.Tables, &before.Balance); err != nil {
		t.Fatal(err)
	}
	retry, err = s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{ref})
	if err != nil || len(retry.AlreadyRefunded) != 1 || retry.FreeCredited != 0 || retry.PaidCredited != 0 || retry.Balance != before.Balance || lotteryRefundReceiptCount(t, s, uid) != 3 {
		t.Fatal("save restoration erased the refund receipt", retry, err)
	}
}

func TestPGLotteryRefundRejectsInvalidEvidence(t *testing.T) {
	for _, name := range []string{"foreign_player", "wrong_lottery", "wrong_ticket", "wrong_ticket_cost", "missing_journal", "missing_history", "zero_reference", "non_lottery_debit", "gem_only_payment"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s, uid, ref := newLotteryRefundFixture(t)
			target, lotteryID, ticketID, cost := uid, int64(100), int64(701), int64(1)
			switch name {
			case "foreign_player":
				other, err := s.GetOrCreate(ctx, "synthetic-foreign-lottery-refund")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.Set(ctx, other.UserID, gem.Balance{Free: 200}); err != nil {
					t.Fatal(err)
				}
				target = other.UserID
			case "wrong_lottery":
				lotteryID = 101
			case "wrong_ticket":
				ticketID = 702
			case "wrong_ticket_cost":
				cost = 2
			case "missing_journal":
				ref.JournalID += 100000
			case "missing_history":
				ref.HistoryTransactionID += 100000
			case "zero_reference":
				ref.JournalID = 0
			case "non_lottery_debit", "gem_only_payment":
				if err := s.RunPlayerTransaction(ctx, uid, func(inner context.Context) error {
					reason := gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: 100}
					if name == "non_lottery_debit" {
						reason = gem.Reason{}
					}
					_, err := s.MutateWithGems(inner, uid, nil, func(map[string][]Row) (deltacomm.Deltas, store.GemChange, error) {
						return deltacomm.Deltas{}, store.GemChange{Consume: 10, ConsumeReason: reason}, nil
					})
					if err != nil {
						return err
					}
					return s.database(inner).QueryRow(inner, `SELECT max(id),txid_current() FROM gem_transactions WHERE user_id=$1`, uid).Scan(&ref.JournalID, &ref.HistoryTransactionID)
				}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := s.ExportSnapshot(ctx, target)
			if err != nil {
				t.Fatal(err)
			}
			journalBefore, _, err := s.History(ctx, target, 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.RefundLotteryTicketPayments(ctx, target, lotteryID, ticketID, cost, []store.LotteryPaymentReference{ref}); err == nil {
				t.Fatal("unproved or foreign payment was refunded")
			}
			after, err := s.ExportSnapshot(ctx, target)
			if err != nil || !reflect.DeepEqual(before, after) || lotteryRefundReceiptCount(t, s, target) != 0 {
				t.Fatal("invalid refund changed state", after, err)
			}
			journalAfter, _, err := s.History(ctx, target, 0, 20)
			if err != nil || !reflect.DeepEqual(journalBefore, journalAfter) {
				t.Fatal("invalid refund changed the journal", journalAfter, err)
			}
		})
	}
}

func TestPGLotteryRefundBatchRollbackAndRetry(t *testing.T) {
	ctx := context.Background()
	s, uid, first := newLotteryRefundFixture(t)
	second := makeLotteryDoublePayment(t, s, uid, 0, 100)
	before, err := s.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	invalid := second
	invalid.HistoryTransactionID += 100000
	if _, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{first, invalid}); err == nil {
		t.Fatal("batch accepted invalid second evidence")
	}
	after, err := s.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(before, after) || lotteryRefundReceiptCount(t, s, uid) != 0 {
		t.Fatal("failed batch left a partial refund or receipt", after, err)
	}
	result, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{first, second})
	if err != nil || len(result.Refunded) != 2 || result.FreeCredited != 17 || result.PaidCredited != 183 || result.Balance != (gem.Balance{Free: 17, Paid: 500}) || lotteryRefundReceiptCount(t, s, uid) != 6 {
		t.Fatal("valid batch failed after rollback", result, err)
	}
	// Prevent reusing a recovery transaction for a different journal.
	if _, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{{JournalID: second.JournalID, HistoryTransactionID: first.HistoryTransactionID}}); err == nil {
		t.Fatal("already-refunded history was rebound")
	}
}

func TestPGLotteryRefundConcurrentRequestsCreditOnce(t *testing.T) {
	ctx := context.Background()
	s, uid, ref := newLotteryRefundFixture(t)
	var wg sync.WaitGroup
	var refunded, already atomic.Int64
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{ref})
			if err != nil {
				t.Error(err)
				return
			}
			refunded.Add(int64(len(result.Refunded)))
			already.Add(int64(len(result.AlreadyRefunded)))
		}()
	}
	wg.Wait()
	balance, err := s.Get(ctx, uid)
	if err != nil || refunded.Load() != 1 || already.Load() != 11 || balance != (gem.Balance{Free: 17, Paid: 500}) || lotteryRefundReceiptCount(t, s, uid) != 3 {
		t.Fatal("concurrent refund did not credit exactly once", refunded.Load(), already.Load(), balance, err)
	}
}

func TestPGLotteryRefundJournalFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	s, uid, ref := newLotteryRefundFixture(t)
	before, err := s.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `CREATE FUNCTION fail_lottery_refund_journal() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'synthetic refund journal failure'; END $$;
		CREATE TRIGGER fail_lottery_refund_journal BEFORE INSERT ON gem_transactions FOR EACH ROW EXECUTE FUNCTION fail_lottery_refund_journal()`); err != nil {
		t.Fatal(err)
	}
	drop := func() {
		if _, err := s.pool.Exec(ctx, `DROP TRIGGER IF EXISTS fail_lottery_refund_journal ON gem_transactions; DROP FUNCTION IF EXISTS fail_lottery_refund_journal()`); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(drop)
	// An outer request may commit its failure response; the repair's savepoint still rolls back.
	if err := s.withTx(ctx, func(tx pgx.Tx) error {
		inner := context.WithValue(ctx, transactionKey{}, tx)
		if _, err := s.RefundLotteryTicketPayments(inner, uid, 100, 701, 1, []store.LotteryPaymentReference{ref}); err == nil {
			t.Error("journal failure acknowledged a refund")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	after, err := s.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(before, after) || lotteryRefundReceiptCount(t, s, uid) != 0 {
		t.Fatal("journal failure left wallet credit or receipts", after, err)
	}
	drop()
	result, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{ref})
	if err != nil || len(result.Refunded) != 1 {
		t.Fatal("rolled-back refund could not retry", result, err)
	}
}

func TestPGLotteryRefundOverflowRollsBack(t *testing.T) {
	ctx := context.Background()
	s, uid, ref := newLotteryRefundFixture(t)
	if _, err := s.Set(ctx, uid, gem.Balance{Free: math.MaxInt64}); err != nil {
		t.Fatal(err)
	}
	before, err := s.ExportSnapshot(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.RefundLotteryTicketPayments(ctx, uid, 100, 701, 1, []store.LotteryPaymentReference{ref}); err == nil {
		t.Fatal("overflowing refund accepted")
	}
	after, err := s.ExportSnapshot(ctx, uid)
	if err != nil || !reflect.DeepEqual(before, after) || lotteryRefundReceiptCount(t, s, uid) != 0 {
		t.Fatal("overflow left partial credit or receipts", after, err)
	}
}
