package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/store"
)

var _ store.MainStoryRewardRepairStore = (*Store)(nil)

func (s *Store) ClaimAdminMainStoryRewardRepair(ctx context.Context, uid, luaRewardID int64) (bool, error) {
	if luaRewardID <= 0 {
		return false, errors.New("invalid main-story repair identity")
	}
	claimed := false
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := lockPlayer(ctx, tx, uid); err != nil {
			return err
		}
		key := fmt.Sprintf("main-story-repair/lua/%d", luaRewardID)
		result, err := tx.Exec(ctx, `INSERT INTO registration_gift_grants(user_id,gift_key) VALUES($1,$2) ON CONFLICT DO NOTHING`, uid, key)
		if err != nil {
			return err
		}
		claimed = result.RowsAffected() != 0
		return nil
	})
	return claimed, err
}
