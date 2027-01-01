package httpapi

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"lilypad/internal/master"
	"lilypad/internal/store"
)

// Keep administrative story grants available long enough to claim after a
// delayed login. The gift receiver settles master-defined material rewards,
// rank experience, bond levels and quartz in one player transaction.
const storyGiftLifetime int64 = 3650 * 24 * 60 * 60

type saveStoryRepairs struct {
	MemoryStoryIDs []int64 `json:"memoryStoryIds"`
	QuestIDs       []int64 `json:"questIds"`
}

func (p saveStoryRepairs) empty() bool {
	return len(p.MemoryStoryIDs)+len(p.QuestIDs) == 0
}

type adminStoryKey struct {
	kind string
	id   int64
}

func completedAdminStories(tables map[string][]store.Row) map[adminStoryKey]bool {
	completed := map[adminStoryKey]bool{}
	for _, row := range tables["user_memory_story"] {
		if asBool(row["_acquired"]) {
			completed[adminStoryKey{"memory", asInt(row["_masterMemoryStoryId"])}] = true
		}
	}
	for _, row := range tables["user_quest"] {
		if asInt(row["_clearCount"]) > 0 {
			completed[adminStoryKey{"quest", asInt(row["_masterQuestId"])}] = true
		}
	}
	return completed
}

func requireStoryMaster(md *master.Data, name string) error {
	if md != nil {
		if file, ok := md.File(name); ok && len(file.Items) > 0 {
			return nil
		}
	}
	return fmt.Errorf("missing %s master data", name)
}

// Repairs are explicit, reviewed IDs of historical flag-only completions.
// Ordinary edits reward only transitions to completed. Issuance keys include
// the story ID: separate quests may legitimately share the same reward group.
func (s *Server) adminStoryGifts(before map[adminStoryKey]bool, tables map[string][]store.Row, repairs saveStoryRepairs) ([]store.RegistrationGift, error) {
	if len(repairs.MemoryStoryIDs)+len(repairs.QuestIDs) > 1000 {
		return nil, errors.New("too many story reward repairs")
	}
	after := completedAdminStories(tables)
	selected := map[adminStoryKey]bool{}
	for key := range after {
		if !before[key] {
			selected[key] = true
		}
	}
	for kind, ids := range map[string][]int64{"memory": repairs.MemoryStoryIDs, "quest": repairs.QuestIDs} {
		for _, id := range ids {
			key := adminStoryKey{kind, id}
			if id <= 0 || !after[key] {
				return nil, fmt.Errorf("%s story %d is not completed", kind, id)
			}
			selected[key] = true
		}
	}
	keys := make([]adminStoryKey, 0, len(selected))
	for key := range selected {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].id < keys[j].id
	})
	characters := indexByInt(tables["user_character"], "_masterCharacterId")
	usedGiftIDs := indexByInt(tables["user_client_gift"], "_giftId")
	var gifts []store.RegistrationGift
	for _, key := range keys {
		name, rewardField := "MasterMemoryStory", "rewardGroupLabel"
		if key.kind == "quest" {
			name, rewardField = "MasterQuest", "firstClearMasterRewardLabel"
		}
		if err := requireStoryMaster(s.master, name); err != nil {
			return nil, err
		}
		file, _ := s.master.File(name)
		story, known := file.ByID[key.id]
		if !known {
			return nil, fmt.Errorf("unknown %s story %d", key.kind, key.id)
		}
		group, _ := story[rewardField].(string)
		if group == "" && key.kind == "quest" {
			continue // Master-defined quests with no first-clear rewards.
		}
		rewards := s.master.RewardGroup(group)
		if group == "" || len(rewards) == 0 {
			return nil, fmt.Errorf("missing %s story %d reward group", key.kind, key.id)
		}
		rewardFile, _ := s.master.File("MasterReward")
		seenRewards := map[int64]bool{}
		for _, reward := range rewards {
			if reward.ID <= 0 || seenRewards[reward.ID] || reward.Num <= 0 || reward.Num > math.MaxInt32 {
				return nil, errors.New("invalid story reward identity or amount")
			}
			seenRewards[reward.ID] = true
			switch reward.Category {
			case rewardCategoryItem:
				if _, ok := s.master.ItemID(reward.MasterLabel); !ok {
					return nil, errors.New("missing story reward item")
				}
			case rewardCategoryAccessory:
				if _, err := giftSoulAccessory(s.master, reward.ID, reward.MasterLabel); err != nil {
					return nil, err
				}
			case 3:
				if len(tables["user_profile"]) != 1 {
					return nil, errors.New("missing story reward profile")
				}
				if err := requireStoryMaster(s.master, "MasterPlayerRank"); err != nil {
					return nil, err
				}
			case 6:
				id, ok := s.master.CharacterID(reward.MasterLabel)
				if !ok || characters[id] == nil {
					return nil, errors.New("missing story reward character")
				}
			case 10:
				if _, ok := s.master.CurrencyID(reward.MasterLabel); !ok {
					return nil, errors.New("missing story reward currency")
				}
			case master.RewardCategoryHardCurrency:
			default:
				return nil, fmt.Errorf("unsupported story reward category %d", reward.Category)
			}
			row, known := rewardFile.ByID[reward.ID]
			if !known {
				return nil, errors.New("missing story reward definition")
			}
			reason, _ := row["masterReasonLabel"].(string)
			if reason == "" {
				reason = "Reason.QuestReward"
			}
			reasonID, known := s.master.ReasonID(reason)
			if !known || reasonID <= 0 {
				return nil, errors.New("missing story reward reason")
			}
			id := newGiftID()
			for usedGiftIDs[id] != nil {
				id = newGiftID()
			}
			gift := store.Row{
				"_giftId": id, "_masterRewardId": reward.ID, "_masterReasonId": reasonID,
				"_campaignRate": int64(10000), "_isReceived": false, "_receivedAt": int64(0),
			}
			usedGiftIDs[id] = gift
			gifts = append(gifts, store.RegistrationGift{
				Key: fmt.Sprintf("admin-story-reward/%s/%d/%d", key.kind, key.id, reward.ID), Row: gift,
			})
			if len(gifts) > 10000 {
				return nil, errors.New("too many story reward gifts")
			}
		}
	}
	return gifts, nil
}
