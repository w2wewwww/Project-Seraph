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

var _ store.LotteryPaymentRepairStore = (*Store)(nil)

func (s *Store) RefundLotteryTicketPayments(ctx context.Context, uid, lotteryID, ticketID, ticketCost int64, refs []store.LotteryPaymentReference) (store.LotteryPaymentRefund, error) {
	out := store.LotteryPaymentRefund{Refunded: []store.LotteryPaymentReference{}, AlreadyRefunded: []store.LotteryPaymentReference{}}
	if uid <= 0 || lotteryID <= 0 || ticketID <= 0 || ticketCost <= 0 || len(refs) == 0 || len(refs) > 100 {
		return out, errors.New("explicit lottery payment evidence required")
	}
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := lockPlayer(ctx, tx, uid); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT free,paid FROM gems WHERE user_id=$1 FOR UPDATE`, uid).Scan(&out.Balance.Free, &out.Balance.Paid); err != nil {
			return err
		}
		entries := []gem.Transaction{}
		seen := map[store.LotteryPaymentReference]bool{}
		for _, ref := range refs {
			if ref.JournalID <= 0 || ref.HistoryTransactionID <= 0 {
				return errors.New("invalid lottery payment reference")
			}
			if seen[ref] {
				continue
			}
			seen[ref] = true
			var kind int
			var freeDelta, paidDelta int64
			var raw []byte
			var changedAt time.Time
			if err := tx.QueryRow(ctx, `SELECT transaction_type,free_delta,paid_delta,reason,changed_at FROM gem_transactions WHERE user_id=$1 AND id=$2`, uid, ref.JournalID).Scan(&kind, &freeDelta, &paidDelta, &raw, &changedAt); err != nil {
				return fmt.Errorf("lottery payment journal: %w", err)
			}
			var reason gem.Reason
			if err := json.Unmarshal(raw, &reason); err != nil {
				return err
			}
			if kind != gem.TransactionConsume || reason.Type != gem.ReasonLottery || reason.MasterLotteryID != lotteryID || freeDelta > 0 || paidDelta > 0 || freeDelta == math.MinInt64 || paidDelta == math.MinInt64 || (freeDelta == 0 && paidDelta == 0) {
				return errors.New("journal is not a debit for the specified lottery")
			}
			journalKey := "lottery-ticket-refund/journal/" + strconv.FormatInt(ref.JournalID, 10)
			historyKey := "lottery-ticket-refund/history/" + strconv.FormatInt(ref.HistoryTransactionID, 10)
			pairKey := "lottery-ticket-refund/pair/" + strconv.FormatInt(ref.JournalID, 10) + "/" + strconv.FormatInt(ref.HistoryTransactionID, 10)
			var journalDone, historyDone, pairDone bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$2),EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$3),EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$4)`, uid, journalKey, historyKey, pairKey).Scan(&journalDone, &historyDone, &pairDone); err != nil {
				return err
			}
			if pairDone && journalDone && historyDone {
				out.AlreadyRefunded = append(out.AlreadyRefunded, ref)
				continue
			}
			if journalDone || historyDone || pairDone {
				return errors.New("lottery payment evidence is already bound to another refund")
			}
			var walletProof int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM player_data_history WHERE user_id=$1 AND transaction_id=$2 AND table_name='@gems' AND operation='UPDATE' AND (old_data->>'free')::bigint-(new_data->>'free')::bigint=$3 AND (old_data->>'paid')::bigint-(new_data->>'paid')::bigint=$4 AND changed_at<=$5 AND $5-changed_at<=INTERVAL '2 seconds'`, uid, ref.HistoryTransactionID, -freeDelta, -paidDelta, changedAt).Scan(&walletProof); err != nil {
				return err
			}
			var ticketProof int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM player_data_history WHERE user_id=$1 AND transaction_id=$2 AND table_name='user_item' AND COALESCE((SELECT (item->>'_num')::bigint FROM jsonb_array_elements(old_data) item WHERE item->>'_id'=$3),0)-COALESCE((SELECT (item->>'_num')::bigint FROM jsonb_array_elements(new_data) item WHERE item->>'_id'=$3),0)=$4`, uid, ref.HistoryTransactionID, strconv.FormatInt(ticketID, 10), ticketCost).Scan(&ticketProof); err != nil {
				return err
			}
			if walletProof != 1 || ticketProof != 1 {
				return errors.New("recovery transaction does not prove both payments")
			}
			free, paid := -freeDelta, -paidDelta
			if free > math.MaxInt64-out.FreeCredited || paid > math.MaxInt64-out.PaidCredited {
				return errors.New("lottery refund overflow")
			}
			out.FreeCredited += free
			out.PaidCredited += paid
			for _, key := range []string{journalKey, historyKey, pairKey} {
				if _, err := tx.Exec(ctx, `INSERT INTO registration_gift_grants(user_id,gift_key) VALUES($1,$2)`, uid, key); err != nil {
					return err
				}
			}
			if free > 0 {
				entries = append(entries, gem.Transaction{Type: gem.TransactionIssue, Free: free, Reason: reason})
			}
			if paid > 0 {
				entries = append(entries, gem.Transaction{Type: gem.TransactionIssue, Paid: paid, Reason: reason})
			}
			out.Refunded = append(out.Refunded, ref)
		}
		if out.FreeCredited == 0 && out.PaidCredited == 0 {
			return nil
		}
		if out.Balance.Free > math.MaxInt64-out.FreeCredited || out.Balance.Paid > math.MaxInt64-out.PaidCredited {
			return errors.New("lottery refund balance overflow")
		}
		out.Balance.Free += out.FreeCredited
		out.Balance.Paid += out.PaidCredited
		if err := out.Balance.Validate(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE gems SET free=$2,paid=$3 WHERE user_id=$1`, uid, out.Balance.Free, out.Balance.Paid); err != nil {
			return err
		}
		return recordGemTransactionsTx(ctx, tx, uid, entries)
	})
	if err != nil {
		return store.LotteryPaymentRefund{}, fmt.Errorf("lottery ticket refund: %w", err)
	}
	return out, nil
}
