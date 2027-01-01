package master

import "fmt"

// LotteryFirstAcquiredLimitBreakCards resolves the active first-acquisition
// offer linked by the lottery shop. An incomplete configured group must not
// settle a draw without its advertised bonus.
func (d *Data) LotteryFirstAcquiredLimitBreakCards(lotteryID, now int64) (map[int64]bool, error) {
	if d == nil {
		return nil, nil
	}
	shopID, ok := d.LotteryShopID(lotteryID)
	if !ok {
		return nil, nil
	}
	shops, ok := d.File("MasterLotteryShop")
	if !ok {
		return nil, nil
	}
	value := shops.ByID[shopID]["masterLotteryFirstAcquiredLimitBreakGroupLabel"]
	group, ok := value.(string)
	if value != nil && !ok {
		return nil, fmt.Errorf("master: invalid first-acquired limit-break group for shop %d", shopID)
	}
	if group == "" {
		return nil, nil
	}
	rules, ok := d.File("MasterLotteryFirstAcquiredLimitBreak")
	if !ok {
		return nil, fmt.Errorf("master: missing first-acquired limit-break group %q", group)
	}
	cards := map[int64]bool{}
	matched := false
	for _, rule := range rules.Items {
		if label, _ := rule["groupLabel"].(string); label != group {
			continue
		}
		matched = true
		release, ok := rule["releaseLabel"].(string)
		if rule["releaseLabel"] != nil && !ok {
			return nil, fmt.Errorf("master: invalid first-acquired limit-break release for group %q", group)
		}
		if release != "" && release != "release.default" && len(d.releaseRows(release)) == 0 {
			return nil, fmt.Errorf("master: missing first-acquired limit-break release %q", release)
		}
		if !d.IsOpened(release, now) {
			continue
		}
		label, _ := rule["masterCardLabel"].(string)
		cardID, ok := d.CardID(label)
		if !ok || cardID <= 0 {
			return nil, fmt.Errorf("master: missing first-acquired limit-break card %q", label)
		}
		cards[cardID] = true
	}
	if !matched {
		return nil, fmt.Errorf("master: missing first-acquired limit-break group %q", group)
	}
	return cards, nil
}
