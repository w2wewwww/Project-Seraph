package httpapi

import (
	"context"
	"errors"
	"fmt"

	"lilypad/internal/config"
	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

const defaultRegGiftReason = "reason.RewardGift"

type regGiftRow struct {
	category, itemID, num, reasonID, rewardID int64
}

func (g regGiftRow) key() [5]int64 {
	return [5]int64{g.category, g.itemID, g.num, g.reasonID, g.rewardID}
}

func (g regGiftRow) row(registeredAt, expireAt int64) deltacomm.Row {
	return deltacomm.Row{
		"_giftId":         newGiftID(),
		"_rewardCategory": g.category,
		"_itemId":         g.itemID,
		"_itemNum":        g.num,
		"_masterReasonId": g.reasonID,
		"_masterRewardId": g.rewardID,
		"_isReceived":     false,
		"_registeredAt":   registeredAt,
		"_startAt":        registeredAt,
		"_expiredAt":      expireAt,
		"_receivedAt":     0,
	}
}

func buildRegGifts(md *master.Data, entries []config.NewPlayerGift) ([]regGiftRow, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if md == nil {
		return nil, errors.New("newPlayerGifts needs master data")
	}
	out := make([]regGiftRow, 0, len(entries))
	for i, e := range entries {
		if e.RewardGroup != "" {
			rewards := md.LoginBonusRewards(e.RewardGroup)
			if len(rewards) == 0 {
				return nil, fmt.Errorf("newPlayerGifts[%d]: unknown reward group %q", i, e.RewardGroup)
			}
			for _, rw := range rewards {
				g := regGiftRow{category: rw.Category, itemID: rw.ItemID, num: rw.Num, reasonID: rw.ReasonID, rewardID: rw.ID}
				if g.num <= 0 {
					return nil, fmt.Errorf("newPlayerGifts[%d]: reward %d has no positive amount", i, rw.ID)
				}
				if g.reasonID == 0 {
					g.reasonID, _ = md.ReasonID(defaultRegGiftReason)
				}
				switch g.category {
				case rewardCategoryItem:
					if g.itemID == 0 {
						return nil, fmt.Errorf("newPlayerGifts[%d]: reward %d has no item", i, rw.ID)
					}
				case rewardCategoryTermStock:
					id, _, ok := md.TermStockItemByLabel(rw.MasterLabel)
					if !ok {
						return nil, fmt.Errorf("newPlayerGifts[%d]: unknown term-stock item %q", i, rw.MasterLabel)
					}
					g.itemID = id
				case master.RewardCategoryHardCurrency:
				default:
					return nil, fmt.Errorf("newPlayerGifts[%d]: unsupported reward category %d", i, g.category)
				}
				out = append(out, g)
			}
			continue
		}
		g := regGiftRow{category: e.Category, num: e.Num, reasonID: e.ReasonID, itemID: e.ItemID}
		if g.category == 0 {
			g.category = rewardCategoryItem
		}
		switch g.category {
		case rewardCategoryItem:
			if g.itemID == 0 {
				id, ok := md.ItemID(e.ItemLabel)
				if !ok {
					return nil, fmt.Errorf("newPlayerGifts[%d]: unknown item label %q", i, e.ItemLabel)
				}
				g.itemID = id
			}
		case master.RewardCategoryHardCurrency:
		default:
			return nil, fmt.Errorf("newPlayerGifts[%d]: category %d can only come from a rewardGroup", i, g.category)
		}
		if g.reasonID == 0 {
			if e.ReasonLabel != "" {
				id, ok := md.ReasonID(e.ReasonLabel)
				if !ok {
					return nil, fmt.Errorf("newPlayerGifts[%d]: unknown reason label %q", i, e.ReasonLabel)
				}
				g.reasonID = id
			} else if id, ok := md.ReasonID(defaultRegGiftReason); ok {
				g.reasonID = id
			}
		}
		out = append(out, g)
	}
	return out, nil
}

func (s *Server) mintNewPlayerGifts(ctx context.Context, userID int64) (int, error) {
	if len(s.regGifts) == 0 {
		return 0, nil
	}
	gifts := make([]store.RegistrationGift, 0, len(s.regGifts))
	for _, g := range s.regGifts {
		gifts = append(gifts, store.RegistrationGift{Key: fmt.Sprint(g.key()), Row: g.row(0, 0)})
	}
	return s.store.MintRegistrationGifts(ctx, userID, s.cfg.Constants.NewPlayerGiftDays*86400, gifts)
}
