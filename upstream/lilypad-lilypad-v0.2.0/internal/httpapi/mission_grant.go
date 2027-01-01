package httpapi

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
)

const (
	rewardCategoryAccessory  = 2
	rewardCategoryTitleBadge = 16
	// missionInventoryLimit caps the save rows one claim batch may mint, matching
	// the term-stock caps on the other grant paths.
	missionInventoryLimit = 10000
)

// termStockGrant is one ticket instance: the master row plus its validity window.
type termStockGrant struct {
	itemID int64
	days   int64
}

// missionInventory collects the save rows a claim mints outside items,
// currencies and gems.
type missionInventory struct {
	Accessories []int64
	TermStock   []termStockGrant
	Badges      []int64
	// BadgeExp is the title badge exp a claim credits per character (MasterReward
	// category 16: masterLabel names the character, num is the exp). The client
	// derives the badge rank from user_character._titleBadgeExp through
	// MasterTitleBadgeRank, so the server owns only the counter.
	BadgeExp map[int64]int64
	// Skipped names rewards master data cannot express. A badge whose label is
	// absent from MasterTitleBadge is cosmetic, so the rest of the group still
	// settles instead of aborting the batch and withholding its material rewards.
	Skipped []string
	// Cards collects MasterCard ids a claim grants (category 9). A card the
	// save already holds is dropped at mint, matching the gacha path.
	Cards []int64
	// ArcadeArts collects MasterArcadeArts ids to release (category 18).
	ArcadeArts []int64
	// ArcadeSeasonPoints accumulates user_arcade_season _totalScore per
	// MasterArcadeSeason id (category 19 payouts).
	ArcadeSeasonPoints map[int64]int64
	// HomeBackgrounds collects MasterHomeBackground ids to possess (category 23).
	HomeBackgrounds []int64

	badgeSeen map[int64]bool
}

func (inv *missionInventory) addBadge(id int64) {
	if inv.badgeSeen == nil {
		inv.badgeSeen = map[int64]bool{}
	}
	if inv.badgeSeen[id] {
		return
	}
	inv.badgeSeen[id] = true
	inv.Badges = append(inv.Badges, id)
}

func (inv *missionInventory) addCard(id int64) {
	inv.Cards = append(inv.Cards, id)
}

func (inv *missionInventory) addArcadeArts(id int64) {
	inv.ArcadeArts = append(inv.ArcadeArts, id)
}

func (inv *missionInventory) addHomeBackground(id int64) {
	inv.HomeBackgrounds = append(inv.HomeBackgrounds, id)
}

func (inv *missionInventory) addArcadeSeasonPoints(seasonID, points int64) {
	if inv.ArcadeSeasonPoints == nil {
		inv.ArcadeSeasonPoints = map[int64]int64{}
	}
	inv.ArcadeSeasonPoints[seasonID] += points
}

func (inv *missionInventory) addBadgeExp(characterID, amount int64) error {
	if inv.BadgeExp == nil {
		inv.BadgeExp = map[int64]int64{}
	}
	return accumulateReward(inv.BadgeExp, characterID, amount)
}

func (inv *missionInventory) skip(group string, category int64, why string) {
	inv.Skipped = append(inv.Skipped, fmt.Sprintf("reward group %s category %d: %s", group, category, why))
}

func (inv *missionInventory) checkCapacity(n int64) error {
	if n <= 0 {
		return nil
	}
	total := int64(len(inv.Accessories)) + int64(len(inv.TermStock))
	if total > missionInventoryLimit || n > missionInventoryLimit-total {
		return errors.New("mission reward batch exceeds mint limit")
	}
	return nil
}

// resolveTitleBadge maps a category-16 reward to its badge. The mission link is
// authoritative; the reward group label is the fallback for groups that are not
// tied to a single mission.
func resolveTitleBadge(md *master.Data, group, missionLabel string) (int64, bool) {
	if id, ok := md.TitleBadgeByMissionLabel(missionLabel); ok {
		return id, true
	}
	return md.TitleBadgeID(strings.TrimPrefix(group, "Reward."))
}

// Mission settlement must account for every master reward before marking it
// received. Missing definitions or unsupported grants keep the claim pending.
func validateMissionRewards(md *master.Data, group, missionLabel string, times int64, hasProfile, weeklyPoints bool) error {
	rewards := md.RewardGroup(group)
	if len(rewards) == 0 {
		return errors.New("missing mission reward group")
	}
	for _, reward := range rewards {
		if reward.Num < 0 || times <= 0 || reward.Num > math.MaxInt64/times {
			return errors.New("invalid mission reward amount")
		}
		switch reward.Category {
		case rewardCategoryItem:
			if _, ok := md.ItemID(reward.MasterLabel); !ok {
				return errors.New("missing mission item")
			}
		case rewardCategoryAccessory:
			if _, ok := md.AccessoryID(reward.MasterLabel); !ok {
				return errors.New("missing mission accessory")
			}
		case 10:
			if _, ok := md.CurrencyID(reward.MasterLabel); !ok {
				return errors.New("missing mission currency")
			}
		case rewardCategoryTermStock:
			if _, _, ok := md.TermStockItemByLabel(reward.MasterLabel); !ok {
				return errors.New("missing mission term-stock item")
			}
		case master.RewardCategoryHardCurrency:
		case 13:
			if !hasProfile {
				return errors.New("missing mission reward profile")
			}
		case 22:
			// Weekly gauge points are derived by the client from received regular
			// missions and their master rewards, rather than an inventory field.
			if !weeklyPoints {
				return errors.New("unsupported weekly points for loop mission")
			}
		case rewardCategoryTitleBadge:
			// An unresolvable badge is reported by accumulate, not fatal here.
		case master.RewardCategoryCard:
			if _, ok := md.IDByLabel("MasterCard", reward.MasterLabel); !ok {
				return errors.New("missing mission card")
			}
		case 18:
			if _, ok := md.IDByLabel("MasterArcadeArts", reward.MasterLabel); !ok {
				return errors.New("missing mission arcade arts")
			}
		case 19:
			if _, ok := md.IDByLabel("MasterArcadeSeason", reward.MasterLabel); !ok {
				return errors.New("missing mission arcade season")
			}
		case 23:
			if _, ok := md.IDByLabel("MasterHomeBackground", reward.MasterLabel); !ok {
				return errors.New("missing mission home background")
			}
		default:
			return errors.New("unsupported mission reward category")
		}
	}
	return nil
}

func accumulateMissionRewards(md *master.Data, group, missionLabel string, times int64, hasProfile, weeklyPoints bool, inv *missionInventory, currencies, items map[int64]int64, profile map[string]int64, gems *int64) error {
	if err := validateMissionRewards(md, group, missionLabel, times, hasProfile, weeklyPoints); err != nil {
		return err
	}
	for _, reward := range md.RewardGroup(group) {
		amount := reward.Num * times
		var err error
		switch reward.Category {
		case rewardCategoryItem:
			id, _ := md.ItemID(reward.MasterLabel)
			err = accumulateReward(items, id, amount)
		case rewardCategoryAccessory:
			if err = inv.checkCapacity(amount); err != nil {
				return err
			}
			id, _ := md.AccessoryID(reward.MasterLabel)
			for i := int64(0); i < amount; i++ {
				inv.Accessories = append(inv.Accessories, id)
			}
		case 10:
			id, _ := md.CurrencyID(reward.MasterLabel)
			err = accumulateReward(currencies, id, amount)
		case rewardCategoryTermStock:
			if err = inv.checkCapacity(amount); err != nil {
				return err
			}
			id, days, _ := md.TermStockItemByLabel(reward.MasterLabel)
			for i := int64(0); i < amount; i++ {
				inv.TermStock = append(inv.TermStock, termStockGrant{id, days})
			}
		case rewardCategoryTitleBadge:
			id, ok := resolveTitleBadge(md, group, missionLabel)
			if !ok {
				inv.skip(group, reward.Category, "has no MasterTitleBadge row")
			} else {
				inv.addBadge(id)
			}
			// The same row credits its num as title badge exp to the character
			// named by masterLabel; the official client maps this reward through
			// DomainRewardImplTitleBadgeExp. Skipping the exp (not the claim)
			// when the save holds no row for the character is handled at mint.
			cid, ok := md.CharacterID(reward.MasterLabel)
			if !ok {
				inv.skip(group, reward.Category, "names character "+reward.MasterLabel+" which master does not know")
				continue
			}
			err = inv.addBadgeExp(cid, amount)
		case master.RewardCategoryCard:
			if id, ok := md.IDByLabel("MasterCard", reward.MasterLabel); ok {
				inv.addCard(id)
			} else {
				inv.skip(group, reward.Category, "names card "+reward.MasterLabel+" which master does not know")
			}
		case 18:
			if id, ok := md.IDByLabel("MasterArcadeArts", reward.MasterLabel); ok {
				inv.addArcadeArts(id)
			} else {
				inv.skip(group, reward.Category, "names arcade arts "+reward.MasterLabel+" which master does not know")
			}
		case 19:
			if id, ok := md.IDByLabel("MasterArcadeSeason", reward.MasterLabel); ok {
				inv.addArcadeSeasonPoints(id, amount)
			} else {
				inv.skip(group, reward.Category, "names arcade season "+reward.MasterLabel+" which master does not know")
			}
		case 23:
			if id, ok := md.IDByLabel("MasterHomeBackground", reward.MasterLabel); ok {
				inv.addHomeBackground(id)
			} else {
				inv.skip(group, reward.Category, "names home background "+reward.MasterLabel+" which master does not know")
			}
		case 13:
			err = accumulateReward(profile, "_limitBreakPower", amount)
		case master.RewardCategoryHardCurrency:
			*gems, err = addReward(*gems, amount)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// mintAccessories builds user_accessory rows. Ids continue from the highest of
// the rows already held and the cursor the client keeps in user_stock_system, so
// neither side can hand out an id twice.
func mintAccessories(current []deltacomm.Row, cursor int64, ids []int64) ([]deltacomm.Row, int64, error) {
	if len(ids) == 0 {
		return nil, cursor, nil
	}
	last := cursor
	for _, row := range current {
		if id := asInt(row["_id"]); id > last {
			last = id
		}
	}
	var out []deltacomm.Row
	for _, accID := range ids {
		if accID <= 0 {
			return nil, 0, errors.New("invalid accessory id")
		}
		last++
		out = append(out, deltacomm.Row{
			"_id":                         last,
			"_masterAccessoryId":          accID,
			"_level":                      0,
			"_exp":                        0,
			"_plusCount":                  0,
			"_isLocked":                   false,
			"_isAlreadyPossessed":         false,
			"_equipmentConditionTeam":     0,
			"_equipmentConditionElement":  0,
			"_mainAbilityEffectList":      []any{},
			"_expansionAbilityEffectList": []any{},
		})
	}
	return out, last, nil
}

// advanceAccessoryCursor returns the stock-system row carrying the new id high
// water mark, or nil when there is nothing to raise. The cursor only moves
// forward, so a save whose allocator already covers the minted ids is untouched.
func advanceAccessoryCursor(stock []deltacomm.Row, last int64) deltacomm.Row {
	if len(stock) == 0 {
		return nil
	}
	row := stock[0]
	if asInt(row["_lastUserAccessoryId"]) >= last {
		return nil
	}
	row["_lastUserAccessoryId"] = last
	return row
}

func mintTermStock(grants []termStockGrant, now int64) []deltacomm.Row {
	var out []deltacomm.Row
	for _, g := range grants {
		out = append(out, newTermStockRow(g.itemID, 1, now, g.days))
	}
	return out
}

// mintBadges returns the badge rows the save does not already hold. Ownership is
// a set keyed by _masterTitleBadgeId, so a repeated grant is a no-op.
func mintBadges(current []deltacomm.Row, ids []int64) []deltacomm.Row {
	held := map[int64]bool{}
	for _, row := range current {
		held[asInt(row["_masterTitleBadgeId"])] = true
	}
	var out []deltacomm.Row
	for _, id := range ids {
		if id <= 0 || held[id] {
			continue
		}
		held[id] = true
		out = append(out, deltacomm.Row{"_masterTitleBadgeId": id})
	}
	return out
}

// applyBadgeExp credits title badge exp onto the held user_character rows and
// returns the changed rows. Badge missions only clear for characters the player
// owns, so a character without a row has nothing to credit and is left alone.
func applyBadgeExp(current []deltacomm.Row, exp map[int64]int64) ([]deltacomm.Row, error) {
	if len(exp) == 0 {
		return nil, nil
	}
	var out []deltacomm.Row
	for _, row := range current {
		amt, ok := exp[asInt(row["_masterCharacterId"])]
		if !ok || amt == 0 {
			continue
		}
		if err := addRowReward(row, "_titleBadgeExp", amt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// mintMissionCards returns user_card rows for cards the save does not already
// hold, reusing the gacha path's row shape. A repeated card grant is a no-op.
func mintMissionCards(current []deltacomm.Row, ids []int64, now int64) []deltacomm.Row {
	held := map[int64]bool{}
	for _, row := range current {
		held[asInt(row["_masterCardId"])] = true
	}
	var out []deltacomm.Row
	for _, id := range ids {
		if id <= 0 || held[id] {
			continue
		}
		held[id] = true
		out = append(out, newCardRow(id, now))
	}
	return out
}

// mintArcadeArts returns the release rows the save does not already hold
// (user_arcade_arts is an unlock set keyed by _masterArtsId).
func mintArcadeArts(current []deltacomm.Row, ids []int64) []deltacomm.Row {
	held := map[int64]bool{}
	for _, row := range current {
		held[asInt(row["_masterArtsId"])] = true
	}
	var out []deltacomm.Row
	for _, id := range ids {
		if id <= 0 || held[id] {
			continue
		}
		held[id] = true
		out = append(out, deltacomm.Row{"_masterArtsId": id, "_isReleased": true})
	}
	return out
}

// mintArcadeSeasonPoints credits season _totalScore onto held rows and mints
// the season row when the save holds none (fbschema UserArcadeSeason fields).
func mintArcadeSeasonPoints(current []deltacomm.Row, points map[int64]int64) []deltacomm.Row {
	if len(points) == 0 {
		return nil
	}
	bySeason := map[int64]deltacomm.Row{}
	for _, row := range current {
		bySeason[asInt(row["_masterArcadeSeasonId"])] = row
	}
	var out []deltacomm.Row
	for id, pts := range points {
		if id <= 0 || pts == 0 {
			continue
		}
		if row, ok := bySeason[id]; ok {
			if err := addRowReward(row, "_totalScore", pts); err != nil {
				continue
			}
			out = append(out, row)
			continue
		}
		out = append(out, deltacomm.Row{"_masterArcadeSeasonId": id, "_totalScore": pts, "_isResultDisplayed": false, "_rewardReceivedAt": int64(0)})
	}
	return out
}

// mintHomeBackgrounds returns the possession rows the save does not already
// hold (user_home_background is a set keyed by _masterHomeBackgroundId).
func mintHomeBackgrounds(current []deltacomm.Row, ids []int64) []deltacomm.Row {
	held := map[int64]bool{}
	for _, row := range current {
		held[asInt(row["_masterHomeBackgroundId"])] = true
	}
	var out []deltacomm.Row
	for _, id := range ids {
		if id <= 0 || held[id] {
			continue
		}
		held[id] = true
		out = append(out, deltacomm.Row{"_masterHomeBackgroundId": id, "_isPossessed": true})
	}
	return out
}

// mintMissionInventory turns the collected grants into rows keyed by save table.
// Tables with nothing to write are omitted so the caller can merge the result
// straight into the delta and the response.
func mintMissionInventory(cur map[string][]deltacomm.Row, inv *missionInventory, now int64) (map[string][]deltacomm.Row, error) {
	out := map[string][]deltacomm.Row{}
	stock := cur["user_stock_system"]
	cursor := int64(0)
	if len(stock) > 0 {
		cursor = asInt(stock[0]["_lastUserAccessoryId"])
	}
	accessories, lastID, err := mintAccessories(cur["user_accessory"], cursor, inv.Accessories)
	if err != nil {
		return nil, err
	}
	if len(accessories) > 0 {
		out["user_accessory"] = accessories
		if stockRow := advanceAccessoryCursor(stock, lastID); stockRow != nil {
			out["user_stock_system"] = []deltacomm.Row{stockRow}
		}
	}
	if rows := mintTermStock(inv.TermStock, now); len(rows) > 0 {
		out["user_term_stock_item"] = rows
	}
	if rows := mintBadges(cur["user_title_badge"], inv.Badges); len(rows) > 0 {
		out["user_title_badge"] = rows
	}
	// Callers must load user_character for the exp credit to land; both claim
	// routes do. Missing rows are characters the save does not hold.
	charRows, err := applyBadgeExp(cur["user_character"], inv.BadgeExp)
	if err != nil {
		return nil, err
	}
	if len(charRows) > 0 {
		out["user_character"] = charRows
	}
	if rows := mintMissionCards(cur["user_card"], inv.Cards, now); len(rows) > 0 {
		out["user_card"] = rows
	}
	if rows := mintArcadeArts(cur["user_arcade_arts"], inv.ArcadeArts); len(rows) > 0 {
		out["user_arcade_arts"] = rows
	}
	if rows := mintArcadeSeasonPoints(cur["user_arcade_season"], inv.ArcadeSeasonPoints); len(rows) > 0 {
		out["user_arcade_season"] = rows
	}
	if rows := mintHomeBackgrounds(cur["user_home_background"], inv.HomeBackgrounds); len(rows) > 0 {
		out["user_home_background"] = rows
	}
	return out, nil
}
