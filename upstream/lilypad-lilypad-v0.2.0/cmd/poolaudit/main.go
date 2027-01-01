// Command poolaudit scans every MasterLottery row for guarantee configuration:
// which pools define a replace rate group, at which batch position it applies,
// the real card-rarity floors of the base vs replace groups (MasterLotteryRate
// rarity labels are unreliable, so rarities are derived from the reward cards),
// and whether the promise is reachable for the batch size.
package main

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"lilypad/internal/master"
)

func num(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case string:
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	}
	return 0, false
}

// cardRarities returns the multiset of MasterCard.rarity values reachable
// through a rate group (card-category rewards only; non-card rewards ignored).
func cardRarities(d *master.Data, rates []master.Row) (min, max int64, cards int) {
	min, max = -1, -1
	cardFile, _ := d.File("MasterCard")
	rewardFile, _ := d.File("MasterLotteryReward")
	byGroup := map[int64][]master.Row{}
	for _, r := range rewardFile.Items {
		g, _ := num(r["groupId"])
		byGroup[g] = append(byGroup[g], r)
	}
	for _, r := range rates {
		g, _ := num(r["masterLotteryRewardGroupId"])
		for _, rw := range byGroup[g] {
			cat, _ := num(rw["rewardCategory"])
			if cat != master.RewardCategoryCard {
				continue
			}
			id, _ := num(rw["rewardId"])
			row, ok := cardFile.ByID[id]
			if !ok {
				continue
			}
			rr, _ := num(row["rarity"])
			if cards == 0 || rr < min {
				min = rr
			}
			if cards == 0 || rr > max {
				max = rr
			}
			cards++
		}
	}
	return
}

func main() {
	d, err := master.Load(os.Args[1])
	if err != nil {
		panic(err)
	}
	lot, _ := d.File("MasterLottery")
	rateFile, _ := d.File("MasterLotteryRate")
	ratesByGroup := map[int64][]master.Row{}
	for _, r := range rateFile.Items {
		g, _ := num(r["groupId"])
		ratesByGroup[g] = append(ratesByGroup[g], r)
	}

	out, _ := os.Create(os.Args[2])
	w := bufio.NewWriter(out)
	defer w.Flush()
	fmt.Fprintln(w, "lotteryId\tlabel\tcount\tbaseRG\treplaceStep\treplaceRG\tbaseMin\tbaseMax\trepMin\trepMax\tverdict")

	var ids []int64
	rows := map[int64]master.Row{}
	for _, r := range lot.Items {
		id, _ := num(r["id"])
		ids = append(ids, id)
		rows[id] = r
	}
	sort.Slice(ids, func(i, j int) bool {
		a, _ := num(rows[ids[i]]["id"])
		b, _ := num(rows[ids[j]]["id"])
		return a < b
	})

	nReplace, nNoReplace, nWeird := 0, 0, 0
	for _, id := range ids {
		r := rows[id]
		count, _ := num(r["rewardCount"])
		base, _ := num(r["masterLotteryRateGroupId"])
		step, _ := num(r["replaceRateGroupStep"])
		rep, _ := num(r["replaceMasterLotteryRateGroupId"])
		lbl, _ := r["label"].(string)
		caption, _ := r["caption"].(string)
		baseMin, baseMax, baseN := cardRarities(d, ratesByGroup[base])
		var repMin, repMax int64 = -1, -1
		if rep > 0 {
			repMin, repMax, _ = cardRarities(d, ratesByGroup[rep])
		}
		verdict := ""
		switch {
		case baseN == 0:
			verdict = "NO-CARD-TIER base group has no card rewards (item/currency pool)"
		case rep == 0 || step == 0:
			nNoReplace++
			verdict = "no replace config"
			if strings.Contains(caption, "確定") {
				verdict += " !! caption contains 確定 but no replace group"
				nWeird++
			}
		default:
			nReplace++
			if step > count {
				verdict = fmt.Sprintf("!! replaceStep(%d) > rewardCount(%d): guarantee slot never reached", step, count)
				nWeird++
			} else if repMin < baseMin {
				verdict = fmt.Sprintf("!! replace group floor r%d is BELOW base floor r%d", repMin, baseMin)
				nWeird++
			} else if repMin == baseMin {
				verdict = fmt.Sprintf("replace floor == base floor r%d (soft reshuffle, not a rarity guarantee)", repMin)
			} else {
				verdict = fmt.Sprintf("OK: last %d slot(s) floor r%d (base floor r%d)", count-step+1, repMin, baseMin)
			}
		}
		fmt.Fprintf(w, "%d\t%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\t[caption=%s]\n",
			id, lbl, count, base, step, rep, baseMin, baseMax, repMin, repMax, verdict, caption)
	}
	fmt.Fprintf(w, "\nsummary: pools=%d withReplace=%d noReplace=%d flagged=%d\n",
		len(ids), nReplace, nNoReplace, nWeird)
	fmt.Printf("pools=%d withReplace=%d noReplace=%d flagged=%d (detail: %s)\n",
		len(ids), nReplace, nNoReplace, nWeird, os.Args[2])
}
