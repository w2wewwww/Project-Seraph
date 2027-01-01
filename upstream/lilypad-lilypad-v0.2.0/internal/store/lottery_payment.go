package store

import (
	"context"

	"lilypad/internal/gem"
)

type LotteryPaymentReference struct {
	JournalID            int64 `json:"journalId"`
	HistoryTransactionID int64 `json:"historyTransactionId"`
}

type LotteryPaymentRefund struct {
	Refunded        []LotteryPaymentReference `json:"refunded"`
	AlreadyRefunded []LotteryPaymentReference `json:"alreadyRefunded"`
	FreeCredited    int64                     `json:"freeCredited"`
	PaidCredited    int64                     `json:"paidCredited"`
	Balance         gem.Balance               `json:"balance"`
}

// LotteryPaymentRepairStore refunds explicit lottery debits only when the
// supplied recovery transaction proves that the matching ticket was also spent.
// Original free/paid funding and durable pair receipts share the player lock.
type LotteryPaymentRepairStore interface {
	RefundLotteryTicketPayments(context.Context, int64, int64, int64, int64, []LotteryPaymentReference) (LotteryPaymentRefund, error)
}
