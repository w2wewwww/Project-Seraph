package httpapi

import (
	"errors"
	"fmt"
	"maps"
	"math"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/master"
)

// Gift-box receipt adopts the server's putItems; it does not call the native
// reward Grant implementations. Every supported reward therefore settles here.
type giftGrants struct {
	items       map[int64]int64
	currencies  map[int64]int64
	ties        map[int64]int64
	accessories []int64
	termRows    []deltacomm.Row
	rankExp     int64
	quartz      int64
	credits     []gem.Credit
}

func newGiftGrants() *giftGrants {
	return &giftGrants{items: map[int64]int64{}, currencies: map[int64]int64{}, ties: map[int64]int64{}}
}

func (g *giftGrants) addQuartz(amount int64, reason gem.Reason) error {
	if amount <= 0 {
		return errors.New("invalid gift quartz amount")
	}
	var err error
	g.quartz, err = addReward(g.quartz, amount)
	if err == nil {
		g.credits = append(g.credits, gem.Credit{Amount: amount, Reason: reason})
	}
	return err
}

// These Soul rewards have zero unlocked slots and no randomized main effects
// or equipment conditions. Other accessory generation rules stay fail-closed.
func giftSoulAccessory(md *master.Data, rewardID int64, label string) (int64, error) {
	id, known := md.AccessoryID(label)
	accessories, ok := md.File("MasterAccessory")
	if !known || !ok {
		return 0, errors.New("missing gift accessory")
	}
	row := accessories.ByID[id]
	rewards, ok := md.File("MasterReward")
	if row == nil || !ok {
		return 0, errors.New("missing gift accessory reward")
	}
	reward := rewards.ByID[rewardID]
	values, ok := reward["valueList"].([]any)
	if asInt(row["accessoryCategory"]) != 5 || asInt(reward["lotteryPattern"]) != 1 || !ok || len(values) != 4 || asInt(values[0]) <= 0 {
		return 0, errors.New("unsupported gift accessory generation")
	}
	for _, value := range values[1:] {
		if asInt(value) != 0 {
			return 0, errors.New("unsupported gift accessory slot lottery")
		}
	}
	for _, field := range []string{"mainEffectGroupLabel", "conditionTeamLotteryGroup", "conditionElementLotteryGroup"} {
		if value, _ := row[field].(string); value != "" {
			return 0, errors.New("unsupported gift accessory effects")
		}
	}
	if effects, _ := row["masterAbilityEffectLabelList"].([]any); len(effects) != 0 {
		return 0, errors.New("unsupported gift accessory main effects")
	}
	return id, nil
}

func (g *giftGrants) collectClient(md *master.Data, row deltacomm.Row, now int64) error {
	category, amount, label, known := md.RewardByID(asInt(row["_masterRewardId"]))
	if !known {
		return errors.New("gift reward missing from master data")
	}
	if amount <= 0 || amount > math.MaxInt32 {
		return errors.New("invalid client gift amount")
	}
	// Campaign rates use a 10000 base, as in DomainClientGift.get_num.
	if rate := asInt(row["_campaignRate"]); rate > 10000 {
		if rate > math.MaxInt64/amount {
			return errors.New("gift campaign amount overflows")
		}
		amount = amount * rate / 10000
		if amount > math.MaxInt32 {
			return errors.New("gift campaign amount exceeds client range")
		}
	}
	switch category {
	case rewardCategoryItem:
		id, ok := md.ItemID(label)
		if !ok {
			return errors.New("gift item missing from master data")
		}
		return accumulateReward(g.items, id, amount)
	case rewardCategoryAccessory:
		id, err := giftSoulAccessory(md, asInt(row["_masterRewardId"]), label)
		if err != nil {
			return err
		}
		if amount > missionInventoryLimit-int64(len(g.accessories)+len(g.termRows)) {
			return errors.New("gift inventory exceeds mint limit")
		}
		for range amount {
			g.accessories = append(g.accessories, id)
		}
	case 3:
		var err error
		g.rankExp, err = addReward(g.rankExp, amount)
		return err
	case 6:
		id, ok := md.CharacterID(label)
		if !ok {
			return errors.New("gift character missing from master data")
		}
		return accumulateReward(g.ties, id, amount)
	case 10:
		id, ok := md.CurrencyID(label)
		if !ok {
			return errors.New("gift currency missing from master data")
		}
		return accumulateReward(g.currencies, id, amount)
	case rewardCategoryTermStock:
		id, days, ok := md.TermStockItemByLabel(label)
		if !ok {
			return errors.New("gift term-stock item missing from master data")
		}
		if amount > missionInventoryLimit-int64(len(g.accessories)+len(g.termRows)) {
			return errors.New("gift inventory exceeds mint limit")
		}
		base := asInt(row["_registeredAt"])
		if base <= 0 {
			base = now
		}
		for range amount {
			g.termRows = append(g.termRows, newTermStockRow(id, 1, base, days))
		}
	case master.RewardCategoryHardCurrency:
		return g.addQuartz(amount, gem.Reason{Type: gem.ReasonClientGift, MasterReasonID: asInt(row["_masterReasonId"])})
	default:
		return fmt.Errorf("unsupported client gift reward category %d", category)
	}
	return nil
}

// MasterPlayerRank.exp is the cost of reaching that rank. At the maximum,
// native AddExp(force=true) retains unused experience in the overage field.
func applyGiftRankExp(md *master.Data, profiles []deltacomm.Row, amount int64) ([]deltacomm.Row, error) {
	if amount == 0 {
		return nil, nil
	}
	file, ok := md.File("MasterPlayerRank")
	if !ok || len(profiles) != 1 || amount < 0 || amount > math.MaxInt32 {
		return nil, errors.New("missing gift rank destination or master data")
	}
	costs := map[int64]int64{}
	maxRank := int64(0)
	for _, row := range file.Items {
		rank, cost := asInt(row["rank"]), asInt(row["exp"])
		if _, duplicate := costs[rank]; duplicate || rank <= 0 || rank > math.MaxInt32 || cost < 0 || cost > math.MaxInt32 {
			return nil, errors.New("invalid player rank master data")
		}
		costs[rank] = cost
		maxRank = max(maxRank, rank)
	}
	if maxRank != int64(len(costs)) {
		return nil, errors.New("incomplete player rank master data")
	}
	profile := maps.Clone(profiles[0])
	rank, exp, overage := asInt(profile["_rank"]), asInt(profile["_playerRankExp"]), asInt(profile["_overagePlayerRankExp"])
	if rank <= 0 || rank > maxRank || exp < 0 || overage < 0 || exp > math.MaxInt32-amount || overage > math.MaxInt32 {
		return nil, errors.New("invalid gift rank experience")
	}
	exp += amount
	for rank < maxRank {
		cost := costs[rank+1]
		if cost <= 0 {
			return nil, errors.New("invalid next-rank experience")
		}
		if exp < cost {
			break
		}
		exp -= cost
		rank++
	}
	if rank == maxRank {
		if exp > math.MaxInt32-overage {
			return nil, errors.New("gift rank overage overflows")
		}
		overage += exp
		exp = 0
	}
	profile["_rank"], profile["_playerRankExp"], profile["_overagePlayerRankExp"] = rank, exp, overage
	return []deltacomm.Row{profile}, nil
}

func applyGiftTies(md *master.Data, characters []deltacomm.Row, amounts map[int64]int64) ([]deltacomm.Row, error) {
	if len(amounts) == 0 {
		return nil, nil
	}
	quests, ok := md.File("MasterQuest")
	if !ok || len(quests.Items) == 0 {
		return nil, errors.New("missing gift bond-limit master data")
	}
	caps := map[int64]int64{}
	for _, quest := range quests.Items {
		label, _ := quest["masterCharacterLabel"].(string)
		if id, known := md.CharacterID(label); known {
			caps[id]++
		}
	}
	current := indexByInt(characters, "_masterCharacterId")
	var out []deltacomm.Row
	for id, amount := range amounts {
		row := current[id]
		level := asInt(row["_tieLevel"])
		if row == nil || amount < 0 || level < 1 || level > math.MaxInt32 || amount > math.MaxInt32-level {
			return nil, errors.New("invalid gift bond destination or amount")
		}
		// Match native maxTieLevel: character quest count plus the base level.
		target := max(level, min(level+amount, caps[id]+1))
		if target != level {
			row = maps.Clone(row)
			row["_tieLevel"] = target
			out = append(out, row)
		}
	}
	return out, nil
}

func (g *giftGrants) tables(md *master.Data, cur map[string][]deltacomm.Row) (map[string][]deltacomm.Row, error) {
	out := map[string][]deltacomm.Row{}
	items, err := applyItemGrants(deltacomm.CloneRows(cur["user_item"]), g.items)
	if err != nil {
		return nil, err
	}
	if len(items) > 0 {
		out["user_item"] = items
	}
	currencies, err := applyCurrencyGrants(cur["user_currency"], g.currencies)
	if err != nil {
		return nil, err
	}
	if len(currencies) > 0 {
		out["user_currency"] = currencies
	}
	profiles, err := applyGiftRankExp(md, cur["user_profile"], g.rankExp)
	if err != nil {
		return nil, err
	}
	if len(profiles) > 0 {
		out["user_profile"] = profiles
	}
	characters, err := applyGiftTies(md, cur["user_character"], g.ties)
	if err != nil {
		return nil, err
	}
	if len(characters) > 0 {
		out["user_character"] = characters
	}
	if len(g.accessories) > 0 {
		stock := cur["user_stock_system"]
		if len(stock) != 1 {
			return nil, errors.New("missing gift accessory allocator")
		}
		last := asInt(stock[0]["_lastUserAccessoryId"])
		for _, row := range cur["user_accessory"] {
			last = max(last, asInt(row["_id"]))
		}
		if last < 0 || last > math.MaxInt32-int64(len(g.accessories)) {
			return nil, errors.New("gift accessory identity overflows")
		}
		rows, cursor, err := mintAccessories(cur["user_accessory"], last, g.accessories)
		if err != nil {
			return nil, err
		}
		out["user_accessory"] = rows
		stockRow := maps.Clone(stock[0])
		stockRow["_lastUserAccessoryId"] = cursor
		out["user_stock_system"] = []deltacomm.Row{stockRow}
	}
	if len(g.termRows) > 0 {
		out["user_term_stock_item"] = g.termRows
	}
	return out, nil
}
