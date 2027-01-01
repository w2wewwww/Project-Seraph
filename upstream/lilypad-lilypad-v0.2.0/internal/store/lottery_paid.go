package store

import (
	"context"

	"lilypad/internal/gem"
)

type LotteryPaidCorrection struct {
	Corrected        []LotteryPaymentReference `json:"corrected"`
	AlreadyCorrected []LotteryPaymentReference `json:"alreadyCorrected"`
	FreeRestored     int64                     `json:"freeRestored"`
	PaidCharged      int64                     `json:"paidCharged"`
	Balance          gem.Balance               `json:"balance"`
}

// LotteryPaidCorrectionStore reassigns the proven free portion of an original
// paid-only draw to paid quartz without changing its total price or rewards.
type LotteryPaidCorrectionStore interface {
	CorrectLotteryPaidPayments(context.Context, int64, int64, []LotteryPaymentReference) (LotteryPaidCorrection, error)
}
