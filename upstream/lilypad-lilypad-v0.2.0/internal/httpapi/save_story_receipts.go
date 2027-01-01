package httpapi

import (
	"context"
	"errors"
	"fmt"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

type saveStoryReceiptRepair struct {
	Kind     string `json:"kind"`
	StoryID  int64  `json:"storyId"`
	RewardID int64  `json:"rewardId"`
	GiftID   int64  `json:"giftId"`
}

// This is a reviewed repair of the old gift receiver's flag-only settlement.
// Quartz is excluded. Ordinary successful receipt leaves a durable paid marker,
// so it cannot subsequently be selected as a missing-material repair.
func (s *Server) repairAdminStoryReceipts(ctx context.Context, uid int64, tables map[string][]store.Row, requests []saveStoryReceiptRepair) (int, error) {
	if len(requests) == 0 {
		return 0, nil
	}
	if len(requests) > 1000 {
		return 0, errors.New("too many story gift receipt repairs")
	}
	settlements, ok := s.store.(store.GiftSettlementStore)
	if !ok {
		return 0, errors.New("store does not support durable gift settlement")
	}
	completed := completedAdminStories(tables)
	seenStories := map[string]int64{}
	seenGifts := map[int64]string{}
	var claims []store.AdminGiftReceiptRepair
	for _, request := range requests {
		key := adminStoryKey{request.Kind, request.StoryID}
		if (key.kind != "memory" && key.kind != "quest") || key.id <= 0 || request.RewardID <= 0 || request.GiftID <= 0 || !completed[key] {
			return 0, errors.New("invalid or incomplete story receipt repair")
		}
		name, field := "MasterMemoryStory", "rewardGroupLabel"
		if key.kind == "quest" {
			name, field = "MasterQuest", "firstClearMasterRewardLabel"
		}
		if err := requireStoryMaster(s.master, name); err != nil {
			return 0, err
		}
		file, _ := s.master.File(name)
		story := file.ByID[key.id]
		group, _ := story[field].(string)
		belongs := false
		for _, reward := range s.master.RewardGroup(group) {
			if reward.ID == request.RewardID {
				if reward.Category == master.RewardCategoryHardCurrency {
					return 0, errors.New("quartz cannot be repaired as an unpaid gift")
				}
				belongs = true
			}
		}
		if !belongs {
			return 0, errors.New("gift reward does not belong to selected story")
		}
		origin := fmt.Sprintf("admin-story-reward/%s/%d/%d", key.kind, key.id, request.RewardID)
		if previous, duplicate := seenStories[origin]; duplicate {
			if previous != request.GiftID {
				return 0, errors.New("story reward selects multiple gifts")
			}
			continue
		}
		if previous := seenGifts[request.GiftID]; previous != "" && previous != origin {
			return 0, errors.New("gift selects multiple story rewards")
		}
		seenStories[origin], seenGifts[request.GiftID] = request.GiftID, origin
		claims = append(claims, store.AdminGiftReceiptRepair{GiftKey: origin, GiftID: request.GiftID})
	}
	gifts, err := settlements.ClaimAdminStoryReceiptRepairs(ctx, uid, claims)
	if err != nil {
		return 0, err
	}
	grants := newGiftGrants()
	for _, gift := range gifts {
		if err := grants.collectClient(s.master, gift, s.gameNow(ctx).Unix()); err != nil {
			return 0, err
		}
	}
	if grants.quartz != 0 {
		return 0, errors.New("story receipt repair cannot credit quartz")
	}
	puts, err := grants.tables(s.master, tables)
	if err != nil {
		return 0, err
	}
	for table, rows := range puts {
		merged, err := deltacomm.MergeTable(table, tables[table], rows, nil, nil, false)
		if err != nil {
			return 0, err
		}
		tables[table] = merged
	}
	return len(gifts), nil
}
