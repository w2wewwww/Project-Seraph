package master

import (
	"fmt"
)

// Reward category constants observed in MasterLotteryReward.
const RewardCategoryCard = 9

// MaxDrawCount bounds allocation even for malformed/custom master definitions.
const MaxDrawCount = 10000

// Reward is a single granted reward from a gacha roll.
type Reward struct {
	Category int64
	RewardID int64
}

// IntnFunc returns a pseudo-random int in [0, n); injected so rolls are testable.
type IntnFunc func(n int) int

// LotteryInfo summarizes a lottery definition.
type LotteryInfo struct {
	ID          int64
	RateGroupID int64
	RewardCount int
}

// Lottery returns the lottery definition by id.
func (d *Data) Lottery(id int64) (LotteryInfo, bool) {
	row, ok := d.lotteryByID[id]
	if !ok {
		return LotteryInfo{}, false
	}
	rg, _ := num(row["masterLotteryRateGroupId"])
	rc, _ := num(row["rewardCount"])
	return LotteryInfo{ID: id, RateGroupID: rg, RewardCount: int(rc)}, true
}

// rollOne performs a single weighted draw: pick a rarity tier within the rate
// group by its rate weight, then a uniform reward from that tier's reward group.
func (d *Data) rollOne(rateGroupID int64, intn IntnFunc) (Reward, error) {
	rates := d.rateByGroup[rateGroupID]
	if len(rates) == 0 {
		return Reward{}, fmt.Errorf("master: no rates for group %d", rateGroupID)
	}
	total := int64(0)
	for _, r := range rates {
		w, _ := num(r["rate"])
		total += w
	}
	if total <= 0 {
		return Reward{}, fmt.Errorf("master: zero total rate for group %d", rateGroupID)
	}
	pick := int64(intn(int(total)))
	var chosen Row
	for _, r := range rates {
		w, _ := num(r["rate"])
		if pick < w {
			chosen = r
			break
		}
		pick -= w
	}
	if chosen == nil {
		chosen = rates[len(rates)-1]
	}
	rewardGroupID, _ := num(chosen["masterLotteryRewardGroupId"])
	rewards := d.rewardByGroup[rewardGroupID]
	if len(rewards) == 0 {
		return Reward{}, fmt.Errorf("master: no rewards for group %d", rewardGroupID)
	}
	rw := rewards[intn(len(rewards))]
	cat, _ := num(rw["rewardCategory"])
	rid, _ := num(rw["rewardId"])
	return Reward{Category: cat, RewardID: rid}, nil
}

// Roll draws count rewards for a lottery at step 0.
func (d *Data) Roll(lotteryID int64, count int, intn IntnFunc) ([]Reward, error) {
	return d.RollAtStep(lotteryID, count, 0, intn)
}

// LotteryShopID is MasterLottery.masterLotteryShopId.
func (d *Data) LotteryShopID(lotteryID int64) (int64, bool) {
	row, ok := d.lotteryByID[lotteryID]
	if !ok {
		return 0, false
	}
	id, ok := num(row["masterLotteryShopId"])
	return id, ok && id > 0
}

// rateGroupForPosition returns the rate group used by the 1-based roll
// position within one multi-pull batch. MasterLottery.replaceRateGroupStep /
// replaceMasterLotteryRateGroupId implement the banner's "S以上1体確定"
// guarantee: from that position every batch switches to the replace group,
// which omits the bottom rarity tier entirely (see the official pools: the
// replace groups of "S以上確定" banners have no ★1/A cards). The client
// validates the last revealed slot and silently stalls in LotteryConnectState
// when it falls below the promised grade, so the switch is per-position inside
// the batch, NOT a whole-batch swap keyed on the banner's lifetime step.
func (d *Data) rateGroupForPosition(lotteryID int64, pos int64) int64 {
	row, ok := d.lotteryByID[lotteryID]
	if !ok {
		return 0
	}
	rg, _ := num(row["masterLotteryRateGroupId"])
	replaceStep, _ := num(row["replaceRateGroupStep"])
	replaceRG, _ := num(row["replaceMasterLotteryRateGroupId"])
	if replaceStep > 0 && replaceRG > 0 && pos >= replaceStep {
		return replaceRG
	}
	return rg
}

// RollAtStep draws count rewards for a lottery. Step-table pools select their
// row from the stored completed step. Guarantee replacement remains per position
// within the batch rather than applying to the entire batch.
func (d *Data) RollAtStep(lotteryID int64, count int, step int64, intn IntnFunc) ([]Reward, error) {
	info, ok := d.Lottery(lotteryID)
	if !ok {
		return nil, fmt.Errorf("master: unknown lottery %d", lotteryID)
	}
	if count <= 0 {
		count = info.RewardCount
	}
	if count > MaxDrawCount {
		return nil, fmt.Errorf("master: draw count exceeds limit")
	}
	if count <= 0 {
		count = 1
	}
	// Step-table pools: the step rows carry the per-step rate groups and
	// guarantee replaces (the lottery-level replace fields are empty for
	// them). Resolve the current step's groups once and drive the
	// per-position rolls from them; plain pools keep the lottery-level
	// per-position resolution.
	baseRG, repStep, repRG := d.stepGroupsFor(lotteryID, step)
	stepAware := baseRG != 0
	out := make([]Reward, 0, count)
	for i := 0; i < count; i++ {
		rg := int64(0)
		if stepAware {
			rg = baseRG
			if repStep > 0 && repRG > 0 && int64(i+1) >= repStep {
				rg = repRG
			}
		} else {
			rg = d.rateGroupForPosition(lotteryID, int64(i+1))
			if rg == 0 {
				rg = info.RateGroupID
			}
		}
		r, err := d.rollOne(rg, intn)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// stepGroupsFor resolves the current step row's rate groups for step-table
// pools. step is the stored _step (the completed request count); the client's
// step banner shows step+1 while the cycle is running. Returns 0s when the
// lottery has no step rows, so plain pools fall back to the lottery-level
// replace fields.
func (d *Data) stepGroupsFor(lotteryID int64, step int64) (int64, int64, int64) {
	row := d.stepRowFor(lotteryID, step)
	base, _ := num(row["masterLotteryRateGroupId"])
	rs, _ := num(row["replaceRateGroupStep"])
	rr, _ := num(row["replaceMasterLotteryRateGroupId"])
	return base, rs, rr
}

func (d *Data) stepRowFor(lotteryID int64, step int64) Row {
	if d == nil {
		return nil
	}
	f, ok := d.File("MasterLotteryStep")
	if !ok {
		return nil
	}
	byStep := map[int64]map[string]any{}
	maxStep := int64(0)
	for _, r := range f.Items {
		if id, _ := num(r["masterLotteryId"]); id == lotteryID {
			s, _ := num(r["step"])
			byStep[s] = r
			if s > maxStep {
				maxStep = s
			}
		}
	}
	if len(byStep) == 0 {
		return nil
	}
	cur := int64(1)
	if step >= maxStep {
		cur = maxStep // cycle complete: last step's groups
	} else if step >= 0 {
		cur = step + 1
	}
	return byStep[cur]
}

// LotteryStepAmounts resolves the same step used for reward rates. Older step
// fixtures without a price retain lottery-level payment behavior. Explicit step
// amounts must be complete and valid before any part of the draw can settle.
func (d *Data) LotteryStepAmounts(lotteryID, step int64) (gemCost int64, rewardCount int, ok bool, err error) {
	row := d.stepRowFor(lotteryID, step)
	raw, priced := row["gemCost"]
	if !priced {
		return 0, 0, false, nil
	}
	cost, validCost := num(raw)
	count, validCount := num(row["rewardCount"])
	if !validCost || cost < 0 || !validCount || count < 1 || count > MaxDrawCount {
		return 0, 0, true, fmt.Errorf("master: invalid lottery step amounts")
	}
	return cost, int(count), true, nil
}

// CardID resolves a MasterCard.label (e.g. "RKayamori01") to its id.
func (d *Data) CardID(label string) (int64, bool) {
	if d == nil || label == "" || d.cardByLbl == nil {
		return 0, false
	}
	id, ok := d.cardByLbl[label]
	return id, ok
}

// LotteryConsumeChargeGem requires paid quartz. Gem (0) spends free first;
// other observed types include ticket (2), gem-or-ticket (3), term-stock (4).
const LotteryConsumeChargeGem = 1

// LotteryConsume reports how a lottery draw is paid for: the consume type and
// the gem cost, read from the MasterLottery row. For a variable-draw-count
// lottery the gem cost scales proportionally to the requested rewardCount over
// the master row's rewardCount. ok is false when the lottery id is unknown.
//
// NOTE: the proportional scaling for isVariableDrawCount is an assumption to be
// confirmed against a real gem lottery in MasterLottery; the local tutorial
// lotteries are all gemCost:0 free/ticket draws.
func (d *Data) LotteryConsume(lotteryID int64, rewardCount int) (consumeType, gemCost int64, ok bool) {
	row, found := d.lotteryByID[lotteryID]
	if !found {
		return 0, 0, false
	}
	consumeType, _ = num(row["consumeType"])
	gemCost, _ = num(row["gemCost"])
	if variable, _ := row["isVariableDrawCount"].(bool); variable && rewardCount > 0 {
		if base, ok2 := num(row["rewardCount"]); ok2 && base > 0 {
			gemCost = gemCost * int64(rewardCount) / base
		}
	}
	return consumeType, gemCost, true
}

// CardConvert reports the style-piece a duplicate card converts into
// (MasterCard.masterItemLabel → MasterItem). Official draws always grant
// CardDuplicatePieceNum of that item and set convertedItemLabel to the label.
func (d *Data) CardConvert(cardID int64) (label string, itemID int64, ok bool) {
	if d == nil || d.cardConvert == nil {
		return "", 0, false
	}
	c, ok := d.cardConvert[cardID]
	return c.Label, c.ItemID, ok
}

// CardDuplicatePieceNum is how many style pieces a duplicated card becomes.
// Official 1-pull and 10-pull conversions all grant this amount.
const CardDuplicatePieceNum = 10

// LotteryTicket reports the ticket item a lottery consumes (MasterLottery.consumeItemId
// + ticketCost). ok is false when the lottery is unknown or not ticket-paid.
func (d *Data) LotteryTicket(lotteryID int64) (itemID, cost int64, ok bool) {
	row, found := d.lotteryByID[lotteryID]
	if !found {
		return 0, 0, false
	}
	itemID, _ = num(row["consumeItemId"])
	cost, _ = num(row["ticketCost"])
	return itemID, cost, itemID > 0 && cost > 0
}

// TermStockEffectiveDays is MasterTermStockItem.effectiveDayNum (fallback 30).
func (d *Data) TermStockEffectiveDays(id int64) int64 {
	const fallback = 30
	if d == nil {
		return fallback
	}
	f, ok := d.File("MasterTermStockItem")
	if !ok {
		return fallback
	}
	row, ok := f.ByID[id]
	if !ok {
		return fallback
	}
	n, ok := num(row["effectiveDayNum"])
	if !ok || n <= 0 {
		return fallback
	}
	return n
}

// TermStockItemByLabel resolves a MasterTermStockItem by label (a term-stock
// reward's masterLabel, e.g. "StockItem.ticket.2") to its id and validity
// period in days.
func (d *Data) TermStockItemByLabel(label string) (id, effectiveDays int64, ok bool) {
	if d == nil || label == "" {
		return 0, 0, false
	}
	f, found := d.File("MasterTermStockItem")
	if !found {
		return 0, 0, false
	}
	for _, r := range f.Items {
		if lbl, _ := r["label"].(string); lbl != label {
			continue
		}
		id, _ = num(r["id"])
		effectiveDays, _ = num(r["effectiveDayNum"])
		if effectiveDays <= 0 {
			effectiveDays = 30
		}
		return id, effectiveDays, id > 0
	}
	return 0, 0, false
}
