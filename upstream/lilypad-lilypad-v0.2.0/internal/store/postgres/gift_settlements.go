package postgres

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/store"
)

var _ store.GiftSettlementStore = (*Store)(nil)

func clientGiftSettlementKey(id int64) string {
	return fmt.Sprintf("gift-settlement/client/%d", id)
}

func receiptGiftInt(value any) int64 {
	n, _ := strconv.ParseInt(fmt.Sprint(value), 10, 64)
	return n
}

func (s *Store) RecordClientGiftSettlements(ctx context.Context, uid int64, ids []int64) error {
	if len(ids) > 1000 {
		return errors.New("too many gift settlement receipts")
	}
	return s.withTx(ctx, func(tx pgx.Tx) error {
		if err := lockPlayer(ctx, tx, uid); err != nil {
			return err
		}
		for _, id := range ids {
			if id <= 0 {
				return errors.New("invalid gift settlement identity")
			}
			if _, err := tx.Exec(ctx, `INSERT INTO registration_gift_grants(user_id,gift_key) VALUES($1,$2) ON CONFLICT DO NOTHING`, uid, clientGiftSettlementKey(id)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ClaimAdminStoryReceiptRepairs(ctx context.Context, uid int64, claims []store.AdminGiftReceiptRepair) ([]store.Row, error) {
	if len(claims) > 1000 {
		return nil, errors.New("too many story receipt repairs")
	}
	var claimed []store.Row
	err := s.withTx(ctx, func(tx pgx.Tx) error {
		if err := lockPlayer(ctx, tx, uid); err != nil {
			return err
		}
		current, _, err := loadTables(ctx, tx, uid, []string{"user_client_gift"})
		if err != nil {
			return err
		}
		gifts := map[int64]Row{}
		for _, row := range current["user_client_gift"] {
			gifts[receiptGiftInt(row["_giftId"])] = row
		}
		for _, claim := range claims {
			parts := strings.Split(claim.GiftKey, "/")
			if len(parts) != 4 || parts[0] != "admin-story-reward" || (parts[1] != "memory" && parts[1] != "quest") || claim.GiftID <= 0 {
				return errors.New("invalid story receipt provenance")
			}
			storyID, err := strconv.ParseInt(parts[2], 10, 64)
			if err != nil || storyID <= 0 {
				return errors.New("invalid story receipt identity")
			}
			rewardID, err := strconv.ParseInt(parts[3], 10, 64)
			if err != nil || rewardID <= 0 {
				return errors.New("invalid story receipt reward")
			}
			repairKey := "story-receipt-repair/" + claim.GiftKey
			var issued, repaired, settled bool
			if err := tx.QueryRow(ctx, `SELECT
				EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$2),
				EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$3),
				EXISTS(SELECT 1 FROM registration_gift_grants WHERE user_id=$1 AND gift_key=$4)`,
				uid, claim.GiftKey, repairKey, clientGiftSettlementKey(claim.GiftID)).Scan(&issued, &repaired, &settled); err != nil {
				return err
			}
			if repaired {
				continue
			}
			row := gifts[claim.GiftID]
			received, _ := row["_isReceived"].(bool)
			if !issued || settled || !received || receiptGiftInt(row["_masterRewardId"]) != rewardID {
				return errors.New("story gift is unissued, unreceived or already settled")
			}
			for _, key := range []string{repairKey, clientGiftSettlementKey(claim.GiftID)} {
				if _, err := tx.Exec(ctx, `INSERT INTO registration_gift_grants(user_id,gift_key) VALUES($1,$2)`, uid, key); err != nil {
					return err
				}
			}
			claimed = append(claimed, row)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: ClaimAdminStoryReceiptRepairs: %w", err)
	}
	return claimed, nil
}
