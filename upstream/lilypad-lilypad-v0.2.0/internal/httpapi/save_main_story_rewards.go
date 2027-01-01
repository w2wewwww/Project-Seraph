package httpapi

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"strings"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

// Only the mandatory card in MC05B2_11 has been reviewed here. Optional
// exploration rewards and tutorials cannot be inferred from main-story clear
// flags. This repair never converts an already-owned card into fragments.
const reviewedMainStoryLuaRewardID int64 = 121001041

const (
	reviewedMainStoryLabel       = "MC05B2_11"
	reviewedMainStoryLuaLabel    = "LuaReward.MC05B2_11_KAsakura_Card"
	reviewedMainStoryRewardGroup = "Reward.MC5B_11_KAsakura_Card"
	reviewedMainStoryCardLabel   = "KAsakura08"
)

func (s *Server) repairAdminMainStoryRewards(ctx context.Context, uid int64, tables map[string][]store.Row, ids []int64) (rewards, missions int, err error) {
	if len(ids) == 0 {
		return 0, 0, nil
	}
	if len(ids) > 32 {
		return 0, 0, errors.New("too many main-story reward repairs")
	}
	for _, id := range ids {
		if id != reviewedMainStoryLuaRewardID {
			return 0, 0, fmt.Errorf("main-story Lua reward %d has not been reviewed", id)
		}
	}
	receipts, ok := s.store.(store.MainStoryRewardRepairStore)
	if !ok {
		return 0, 0, errors.New("store does not support durable main-story repair receipts")
	}
	for _, name := range []string{"MasterLuaReward", "MasterStory", "MasterCard", "MasterReward", "MasterMission", "MasterRelease"} {
		if err := requireStoryMaster(s.master, name); err != nil {
			return 0, 0, err
		}
	}
	luaFile, _ := s.master.File("MasterLuaReward")
	lua := luaFile.ByID[reviewedMainStoryLuaRewardID]
	if lua["label"] != reviewedMainStoryLuaLabel || lua["rewardGroupLabel"] != reviewedMainStoryRewardGroup || lua["receivableCondition"] != "" {
		return 0, 0, errors.New("reviewed main-story Lua definition changed")
	}
	storyID, known := s.master.IDByLabel("MasterStory", reviewedMainStoryLabel)
	storyFile, _ := s.master.File("MasterStory")
	if !known || asInt(storyFile.ByID[storyID]["order"]) <= 0 {
		return 0, 0, errors.New("reviewed main-story day is missing")
	}
	cardID, known := s.master.IDByLabel("MasterCard", reviewedMainStoryCardLabel)
	cardFile, _ := s.master.File("MasterCard")
	card := cardFile.ByID[cardID]
	if !known || asInt(card["rarity"]) != 3 {
		return 0, 0, errors.New("reviewed main-story SS card is missing")
	}
	group := s.master.RewardGroup(reviewedMainStoryRewardGroup)
	if len(group) != 1 || group[0].Category != master.RewardCategoryCard || group[0].Num != 1 || group[0].MasterLabel != reviewedMainStoryCardLabel {
		return 0, 0, errors.New("reviewed main-story card reward changed")
	}
	rewardFile, _ := s.master.File("MasterReward")
	reward := rewardFile.ByID[group[0].ID]
	if !asBool(reward["receiveOnce"]) || reward["valueList"] != nil {
		return 0, 0, errors.New("unsupported main-story card grant parameters")
	}
	now := s.gameNow(ctx).Unix()
	for _, row := range []master.Row{lua, card, reward, storyFile.ByID[storyID]} {
		label, _ := row["releaseLabel"].(string)
		if !s.master.IsOpened(label, now) {
			return 0, 0, errors.New("reviewed main-story content is not released")
		}
	}
	claimed, err := receipts.ClaimAdminMainStoryRewardRepair(ctx, uid, reviewedMainStoryLuaRewardID)
	if err != nil || !claimed {
		return 0, 0, err
	}
	if len(tables["user_profile"]) != 1 {
		return 0, 0, errors.New("main-story repair requires one profile")
	}
	clearedID := asInt(tables["user_profile"][0]["_clearedMainStoryId"])
	cleared := storyFile.ByID[clearedID]
	clearedLabel, _ := cleared["label"].(string)
	if !strings.HasPrefix(clearedLabel, "MC") || asInt(cleared["order"]) < asInt(storyFile.ByID[storyID]["order"]) {
		return 0, 0, errors.New("reviewed main-story day is not completed")
	}
	if ownedCardIDs(tables["user_card"])[cardID] {
		return 0, 0, errors.New("reviewed missing card is already owned")
	}
	luaRow := store.Row{"_masterLuaRewardId": reviewedMainStoryLuaRewardID, "_acquired": true}
	for _, row := range tables["user_lua_reward"] {
		if asInt(row["_masterLuaRewardId"]) == reviewedMainStoryLuaRewardID {
			if asBool(row["_acquired"]) {
				return 0, 0, errors.New("reviewed Lua reward is already acquired")
			}
			luaRow = maps.Clone(row)
			luaRow["_acquired"] = true
		}
	}
	digest := md5.Sum([]byte(reviewedMainStoryRewardGroup))
	groupKey := strings.ToUpper(hex.EncodeToString(digest[:]))
	groupRow := store.Row{"_masterRewardGroupLabel": groupKey, "_originalKey": reviewedMainStoryRewardGroup, "_grantedCount": int64(1)}
	for _, row := range tables["user_reward_group"] {
		if row["_masterRewardGroupLabel"] == groupKey || row["_originalKey"] == reviewedMainStoryRewardGroup {
			if asInt(row["_grantedCount"]) != 0 || row["_masterRewardGroupLabel"] != groupKey {
				return 0, 0, errors.New("reviewed reward group is already granted or inconsistent")
			}
			groupRow = maps.Clone(row)
			groupRow["_originalKey"], groupRow["_grantedCount"] = reviewedMainStoryRewardGroup, int64(1)
		}
	}
	puts := map[string][]store.Row{
		"user_card":         {newCardRow(cardID, now)},
		"user_lua_reward":   {luaRow},
		"user_reward_group": {groupRow},
	}
	// AddLuaReward's effectLevel argument is separate from the card's
	// limit-break state. Use the ordinary new-card row; the fragment missions
	// retain their normal conditions instead of forging cultivation progress.
	missionRows, err := s.missingMainStoryCardMission(tables, now)
	if err != nil {
		return 0, 0, err
	}
	if len(missionRows) > 0 {
		puts["user_mission"] = missionRows
	}
	for table, rows := range puts {
		merged, err := deltacomm.MergeTable(table, tables[table], rows, nil, nil, false)
		if err != nil {
			return 0, 0, err
		}
		tables[table] = merged
	}
	return 1, len(missionRows), nil
}

func (s *Server) missingMainStoryCardMission(tables map[string][]store.Row, now int64) ([]store.Row, error) {
	const id int64 = 79046001
	file, _ := s.master.File("MasterMission")
	mission := file.ByID[id]
	if asInt(mission["missionUnlockingType"]) != 8 || mission["unlockingTriggerLabel"] != reviewedMainStoryCardLabel || asInt(mission["missionType"]) != 126 || mission["conditionLabel"] != reviewedMainStoryCardLabel || asInt(mission["conditionValue"]) != 84 || asBool(mission["isLoop"]) || asBool(mission["periodLimited"]) {
		return nil, errors.New("reviewed main-story ability mission changed")
	}
	label, _ := mission["releaseLabel"].(string)
	if !s.master.IsOpened(label, now) {
		return nil, errors.New("reviewed main-story ability mission is not released")
	}
	for _, row := range tables["user_mission"] {
		if asInt(row["_masterMissionId"]) == id {
			return nil, nil // Existing progress, received state and fields are preserved.
		}
	}
	return []store.Row{{"_masterMissionId": id, "_state": int64(1), "_progress": int64(0), "_expireAt": int64(0), "_isDisplayed": false}}, nil
}
