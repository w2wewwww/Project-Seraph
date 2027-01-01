package store

import (
	"context"
	"errors"
	"lilypad/internal/gem"
)

var ErrSession = errors.New("stale or revoked session")
var ErrRequestConflict = errors.New("request identifier reused with different payload")

// RequestStore protects the complete request, including its durable retry result.
// A process identity is required; a transport counter cannot authorize a session.
type RequestStore interface {
	CheckSession(context.Context, int64, string, int64) (int64, error)
	BeginSession(context.Context, int64, string, int64) error
	RunRequest(context.Context, int64, int64, string, string, func(context.Context) (Response, error)) (Response, error)
}

type Response struct {
	Status int                 `json:"status"`
	Header map[string][]string `json:"header"`
	Body   []byte              `json:"body"`
}

type Snapshot struct {
	Tables  map[string][]Row
	Hashes  map[string]string
	Balance gem.Balance
}

// ArchiveStore owns the transaction boundary for full-state transfers.
type ArchiveStore interface {
	ExportSnapshot(context.Context, int64) (Snapshot, error)
	ImportSnapshot(context.Context, int64, map[string][]Row, *gem.Balance) error
}

// PlayerTransactionStore encloses an administrative read-modify-write operation.
// Every nested store call must use the supplied context; errors roll it all back.
type PlayerTransactionStore interface {
	RunPlayerTransaction(context.Context, int64, func(context.Context) error) error
}

// AdminClientGiftStore issues master-defined rewards into the game's inbox.
// Keys outlive received inbox rows, preventing repeated issuance.
type AdminClientGiftStore interface {
	MintAdminClientGifts(context.Context, int64, int64, []RegistrationGift) (int, error)
}

type AdminGiftReceiptRepair struct {
	GiftKey string
	GiftID  int64
}

// GiftSettlementStore retains payout evidence beyond inbox cleanup. Repairs
// require an issued story key and a received gift that has no settled receipt.
// Call these methods within the same player transaction as the reward writes.
type GiftSettlementStore interface {
	RecordClientGiftSettlements(context.Context, int64, []int64) error
	ClaimAdminStoryReceiptRepairs(context.Context, int64, []AdminGiftReceiptRepair) ([]Row, error)
}

// MainStoryRewardRepairStore keeps reviewed missing Lua rewards from being
// issued again after save restoration. Claims and the save import must use
// the same player transaction context.
type MainStoryRewardRepairStore interface {
	ClaimAdminMainStoryRewardRepair(context.Context, int64, int64) (bool, error)
}
