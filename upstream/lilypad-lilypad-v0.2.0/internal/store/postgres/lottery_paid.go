package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/gem"
	"lilypad/internal/store"
)

var _ store.LotteryPaidCorrectionStore = (*Store)(nil)

func (s *Store) CorrectLotteryPaidPayments(ctx context.Context, uid, lotteryID int64, refs []store.LotteryPaymentReference) (store.LotteryPaidCorrection, error) {
	out := store.LotteryPaidCorrection{Corrected: []store.LotteryPaymentReference{}, AlreadyCorrected: []store.LotteryPaymentReference{}}
	if uid <= 0 || lotteryID <= 0 || len(refs) == 0 || len(refs) > 100 {
		return out, errors.New("explicit paid lottery payment evidence required")
	}
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := lockPlayer(ctx, tx, uid); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT free,paid FROM gems WHERE user_id=$1 FOR UPDATE`, uid).Scan(&out.Balance.Free, &out.Balance.Paid); err != nil {
			return err
		}
		if err := out.Balance.Validate(); err != nil {
			return err
		}
		seen := map[store.LotteryPaymentReference]bool{}
		entries := []gem.Transaction{}
		for _, ref := range refs {
			if ref.JournalID <= 0 || ref.HistoryTransactionID <= 0 {
				return errors.New("invalid paid lottery payment reference")
			}
			if seen[ref] {
				continue
			}
			seen[ref] = true
			var kind int
			var freeDelta, paidDelta int64
			var changedAt time.Time
			var raw []byte
			if err := tx.QueryRow(ctx, `SELECT transaction_type,free_delta,paid_delta,reason,changed_at FROM gem_transactions WHERE user_id=$1 AND id=$2`, uid, ref.JournalID).Scan(&kind, &freeDelta, &paidDelta, &raw, &changedAt); err != nil {
				return fmt.Errorf("paid lottery payment journal: %w", err)
			}
			var reason gem.Reason
			if err := json.Unmarshal(raw, &reason); err != nil {
				return err
			}
			if kind != gem.TransactionConsume || reason.Type != gem.ReasonLottery || reason.MasterLotteryID != lotteryID || freeDelta >= 0 || paidDelta > 0 || freeDelta == math.MinInt64 || paidDelta == math.MinInt64 {
				return errors.New("journal does not prove a free debit for this lottery")
			}
			journalKey := "lottery-paid-correction/journal/" + strconv.FormatInt(ref.JournalID, 10)
			historyKey := "lottery-paid-correction/history/" + strconv.FormatInt(ref.HistoryTransactionID, 10)
			pairKey := "lottery-paid-correction/pair/" + strconv.FormatInt(ref.JournalID, 10) + "/" + strconv.FormatInt(ref.HistoryTransactionID, 10)
			var journalDone, historyDone, pairDone bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$2),EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$3),EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$4)`, uid, journalKey, historyKey, pairKey).Scan(&journalDone, &historyDone, &pairDone); err != nil {
				return err
			}
			if journalDone && historyDone && pairDone {
				out.AlreadyCorrected = append(out.AlreadyCorrected, ref)
				continue
			}
			if journalDone || historyDone || pairDone {
				return errors.New("paid lottery evidence is already bound to another correction")
			}
			var proof int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM player_data_history WHERE user_id=$1 AND transaction_id=$2 AND table_name='@gems' AND operation='UPDATE' AND (old_data->>'free')::bigint-(new_data->>'free')::bigint=$3 AND (old_data->>'paid')::bigint-(new_data->>'paid')::bigint=$4 AND changed_at<=$5 AND $5-changed_at<=INTERVAL '2 seconds'`, uid, ref.HistoryTransactionID, -freeDelta, -paidDelta, changedAt).Scan(&proof); err != nil {
				return err
			}
			if proof != 1 {
				return errors.New("recovery transaction does not prove the original debit")
			}
			amount := -freeDelta
			if amount > math.MaxInt64-out.FreeRestored {
				return errors.New("paid lottery correction overflow")
			}
			out.FreeRestored += amount
			for _, key := range []string{journalKey, historyKey, pairKey} {
				if _, err := tx.Exec(ctx, `INSERT INTO registration_gift_grants(user_id,gift_key) VALUES($1,$2)`, uid, key); err != nil {
					return err
				}
			}
			entries = append(entries, gem.Transaction{Type: gem.TransactionConsume, Paid: -amount, Reason: reason}, gem.Transaction{Type: gem.TransactionIssue, Free: amount, Reason: reason})
			out.Corrected = append(out.Corrected, ref)
		}
		if out.FreeRestored == 0 {
			return nil
		}
		if out.Balance.Paid < out.FreeRestored {
			return gem.ErrInsufficient
		}
		out.PaidCharged = out.FreeRestored
		out.Balance.Free += out.FreeRestored
		out.Balance.Paid -= out.PaidCharged
		if err := out.Balance.Validate(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE gems SET free=$2,paid=$3 WHERE user_id=$1`, uid, out.Balance.Free, out.Balance.Paid); err != nil {
			return err
		}
		return recordGemTransactionsTx(ctx, tx, uid, entries)
	})
	if err != nil {
		return store.LotteryPaidCorrection{}, fmt.Errorf("paid lottery correction: %w", err)
	}
	return out, nil
}
