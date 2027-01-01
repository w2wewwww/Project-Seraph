package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/deltacomm"
	"lilypad/internal/gameclock"
	"lilypad/internal/store"
)

var _ store.PlayerTransactionStore = (*Store)(nil)
var _ store.AdminClientGiftStore = (*Store)(nil)

func (s *Store) MintAdminClientGifts(ctx context.Context, uid, lifetime int64, gifts []store.RegistrationGift) (int, error) {
	if len(gifts) == 0 {
		return 0, nil
	}
	if lifetime <= 0 || len(gifts) > 10000 {
		return 0, errors.New("invalid client gift lifetime or batch size")
	}
	minted := 0
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := lockPlayer(ctx, tx, uid); err != nil {
			return err
		}
		now := gameclock.ContextNow(ctx).Unix()
		if lifetime > math.MaxInt64-now {
			return errors.New("client gift expiry overflow")
		}
		current, stored, err := loadTables(ctx, tx, uid, []string{"user_client_gift"})
		if err != nil {
			return err
		}
		var puts []Row
		for _, gift := range gifts {
			if gift.Key == "" || len(gift.Key) > 256 || gift.Row == nil {
				return errors.New("invalid client gift grant")
			}
			result, err := tx.Exec(ctx, `INSERT INTO registration_gift_grants(user_id,gift_key) VALUES($1,$2) ON CONFLICT DO NOTHING`, uid, gift.Key)
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				continue
			}
			row := maps.Clone(gift.Row)
			row["_registeredAt"], row["_startAt"], row["_expiredAt"] = now, now, now+lifetime
			puts = append(puts, row)
		}
		if len(puts) == 0 {
			return nil
		}
		// Validate against existing identities as well: a collision must not
		// replace an unrelated gift or consume its durable issuance key.
		all := append(append([]Row(nil), current["user_client_gift"]...), puts...)
		if err := deltacomm.ValidateArchiveRows("user_client_gift", all); err != nil {
			return err
		}
		if _, err := applyTouched(ctx, tx, uid, current, stored, deltacomm.Deltas{
			PutItems: map[string][]Row{"user_client_gift": puts},
		}); err != nil {
			return err
		}
		minted = len(puts)
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("postgres: MintAdminClientGifts: %w", err)
	}
	return minted, nil
}
