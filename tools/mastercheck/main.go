// Command mastercheck reports master-data rows that lilypad's economy RPCs
// reference but cannot resolve, which is what leaves mission rewards unclaimable.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type row = map[string]any

type file struct {
	Items []row `json:"items"`
}

func load(dir, name string) ([]row, error) {
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return f.Items, nil
}

func num(r row, k string) (int64, bool) {
	switch v := r[k].(type) {
	case float64:
		return int64(v), true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	}
	return 0, false
}

func str(r row, k string) string {
	s, _ := r[k].(string)
	return s
}

func mustNum(r row, k string) int64 {
	n, _ := num(r, k)
	return n
}

func labelIDs(rows []row) map[string]int64 {
	out := map[string]int64{}
	for _, r := range rows {
		if l := str(r, "label"); l != "" {
			if id, ok := num(r, "id"); ok {
				out[l] = id
			}
		}
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// Keep the label-based categories aligned with validateMissionRewards in the
// current server. A known category is still blocked when its target is absent.
func rewardReferenceFailure(category int64, reference string, labels map[int64]map[string]int64) string {
	kinds := map[int64]string{
		1: "item", 2: "accessory", 9: "card", 10: "currency", 12: "term-stock item",
		18: "arcade arts", 19: "arcade season", 23: "home background",
	}
	if kind, ok := kinds[category]; ok {
		if _, exists := labels[category][reference]; !exists {
			return "missing " + kind
		}
		return ""
	}
	switch category {
	case 13, 16, 22, 99:
		return ""
	default:
		return fmt.Sprintf("unsupported category %d", category)
	}
}

// rewardKeys are the mission fields that name a MasterReward group.
func rewardKeys(r row) []string {
	var out []string
	for k, v := range r {
		if !strings.Contains(strings.ToLower(k), "rewardgrouplabel") {
			continue
		}
		if s, ok := v.(string); ok && s != "" {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func main() {
	dir := flag.String("data", "", "master data directory (lilypad data_dir)")
	only := flag.String("missions", "", "comma-separated master mission ids to check only")
	ref := flag.String("ref", "", "substring of a reward masterLabel: show every reward row and mission that uses it")
	listMissing := flag.Bool("list", false, "list every unresolved reward reference")
	cat := flag.Int("cat", 0, "dump example reward groups for one MasterReward category")
	catExamples := flag.Int("examples", 8, "with -cat, maximum groups to dump")
	flag.Parse()
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "-data is required")
		os.Exit(2)
	}

	items, err := load(*dir, "MasterItem")
	if err != nil {
		fmt.Fprintln(os.Stderr, "items:", err)
		os.Exit(1)
	}
	currencies, err := load(*dir, "MasterCurrency")
	if err != nil {
		fmt.Fprintln(os.Stderr, "currencies:", err)
		os.Exit(1)
	}
	accessories, err := load(*dir, "MasterAccessory")
	if err != nil {
		fmt.Fprintln(os.Stderr, "accessories:", err)
		os.Exit(1)
	}
	badges, err := load(*dir, "MasterTitleBadge")
	if err != nil {
		fmt.Fprintln(os.Stderr, "badges:", err)
		os.Exit(1)
	}
	stock, err := load(*dir, "MasterTermStockItem")
	if err != nil {
		fmt.Fprintln(os.Stderr, "stock:", err)
		os.Exit(1)
	}
	rewards, err := load(*dir, "MasterReward")
	if err != nil {
		fmt.Fprintln(os.Stderr, "rewards:", err)
		os.Exit(1)
	}
	missions, err := load(*dir, "MasterMission")
	if err != nil {
		fmt.Fprintln(os.Stderr, "missions:", err)
		os.Exit(1)
	}

	itemLbl := map[string]int64{}
	for _, r := range items {
		if l := str(r, "label"); l != "" {
			if id, ok := num(r, "id"); ok {
				itemLbl[l] = id
			}
		}
	}
	curLbl := map[string]int64{}
	for _, r := range currencies {
		if l := str(r, "label"); l != "" {
			if id, ok := num(r, "id"); ok {
				curLbl[l] = id
			}
		}
	}
	accLbl := labelIDs(accessories)
	badgeLbl := labelIDs(badges)
	stockLbl := labelIDs(stock)
	referenceLabels := map[int64]map[string]int64{1: itemLbl, 2: accLbl, 10: curLbl, 12: stockLbl}
	for category, name := range map[int64]string{
		9: "MasterCard", 18: "MasterArcadeArts", 19: "MasterArcadeSeason", 23: "MasterHomeBackground",
	} {
		rows, err := load(*dir, name)
		if err != nil {
			fmt.Fprintln(os.Stderr, name+":", err)
			os.Exit(1)
		}
		referenceLabels[category] = labelIDs(rows)
	}
	// Badges link back to the mission that grants them; the reward group label is
	// only a fallback, because some badge labels disagree with their group.
	badgeByMission := map[string]int64{}
	for _, r := range badges {
		ml, _ := r["missionLabel"].(string)
		if ml == "" {
			continue
		}
		if id, ok := num(r, "id"); ok {
			badgeByMission[ml] = id
		}
	}
	resolveBadge := func(missionLabel, groupLabel string) (int64, bool) {
		if id, ok := badgeByMission[missionLabel]; ok {
			return id, true
		}
		id, ok := badgeLbl[strings.TrimPrefix(groupLabel, "Reward.")]
		return id, ok
	}
	group := map[string][]row{}
	for _, r := range rewards {
		if l := str(r, "groupLabel"); l != "" {
			group[l] = append(group[l], r)
		}
	}

	want := map[int64]bool{}
	if *only != "" {
		for _, s := range strings.Split(*only, ",") {
			var n int64
			if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); err == nil {
				want[n] = true
			}
		}
	}

	if *cat > 0 {
		seen := map[string]bool{}
		missionOf := map[string]int64{}
		for _, m := range missions {
			for _, k := range rewardKeys(m) {
				if _, ok := missionOf[str(m, k)]; !ok {
					if id, ok := num(m, "id"); ok {
						missionOf[str(m, k)] = id
					}
				}
			}
		}
		var labels []string
		for _, r := range rewards {
			if mustNum(r, "category") != int64(*cat) {
				continue
			}
			l := str(r, "groupLabel")
			if !seen[l] {
				seen[l] = true
				labels = append(labels, l)
			}
		}
		sort.Strings(labels)
		shown := len(labels)
		if shown > *catExamples {
			shown = *catExamples
		}
		fmt.Printf("category %d appears in %d reward group(s)\n", *cat, len(labels))
		for _, l := range labels[:shown] {
			fmt.Printf("group=%s mission=%d\n", l, missionOf[l])
			for _, r := range group[l] {
				if mustNum(r, "category") != int64(*cat) {
					continue
				}
				fmt.Printf("    reward id=%d num=%d masterLabel=%q\n",
					mustNum(r, "id"), mustNum(r, "num"), str(r, "masterLabel"))
			}
		}
		return
	}

	if *ref != "" {
		var labels []string
		byGroup := map[string][]row{}
		for l := range group {
			if strings.Contains(l, *ref) {
				labels = append(labels, l)
			}
		}
		// Rows are reported for a group whose label matches too: category-16
		// rewards name the badge in the group label, not masterLabel.
		for _, r := range rewards {
			l := str(r, "groupLabel")
			match := strings.Contains(str(r, "masterLabel"), *ref) || strings.Contains(l, *ref)
			if !match {
				continue
			}
			byGroup[l] = append(byGroup[l], r)
			if !contains(labels, l) {
				labels = append(labels, l)
			}
		}
		sort.Strings(labels)
		usedBy := map[string][]int64{}
		for _, m := range missions {
			for _, k := range rewardKeys(m) {
				l := str(m, k)
				if contains(labels, l) {
					if id, ok := num(m, "id"); ok {
						usedBy[l] = append(usedBy[l], id)
					}
				}
			}
		}
		for _, l := range labels {
			fmt.Printf("group=%s\n", l)
			for _, r := range byGroup[l] {
				cat, _ := num(r, "category")
				n, _ := num(r, "num")
				fmt.Printf("    reward id=%d category=%d num=%d masterLabel=%q\n",
					mustNum(r, "id"), cat, n, str(r, "masterLabel"))
			}
			ids := usedBy[l]
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
			if len(ids) == 0 {
				fmt.Printf("    (no MasterMission references this group)\n")
				continue
			}
			shown := len(ids)
			if shown > 12 {
				shown = 12
			}
			fmt.Printf("    missions(%d):", len(ids))
			for _, id := range ids[:shown] {
				fmt.Printf(" %d", id)
			}
			if len(ids) > shown {
				fmt.Printf(" ...")
			}
			fmt.Printf("\n")
		}
		return
	}

	// check mirrors httpapi.validateMissionRewards: an unresolved reference keeps
	// the whole claim pending, so every one of these is a blocked reward.
	// A badge the master data cannot name is the exception — lilypad grants the
	// rest of the group and logs the gap, so it is reported as a warning instead.
	type bad struct {
		mission int64
		field   string
		glabel  string
		cat     int64
		ref     string
		why     string
	}
	var bads, warns []bad
	checked := 0
	for _, m := range missions {
		id, ok := num(m, "id")
		if !ok || (len(want) > 0 && !want[id]) {
			continue
		}
		checked++
		for _, k := range rewardKeys(m) {
			gl := str(m, k)
			rs := group[gl]
			if len(rs) == 0 {
				bads = append(bads, bad{id, k, gl, -1, "", "missing reward group"})
				continue
			}
			for _, r := range rs {
				cat, _ := num(r, "category")
				ref := str(r, "masterLabel")
				var why string
				if cat == 16 {
					if _, ok := resolveBadge(str(m, "label"), gl); !ok {
						warns = append(warns, bad{id, k, gl, cat, ref, "badge label has no MasterTitleBadge row (granted without the badge)"})
					}
				} else {
					why = rewardReferenceFailure(cat, ref, referenceLabels)
				}
				if why != "" {
					bads = append(bads, bad{id, k, gl, cat, ref, why})
				}
			}
		}
	}

	blockedMissions := map[int64]bool{}
	for _, b := range bads {
		blockedMissions[b.mission] = true
	}
	fmt.Printf("master data: %s\nitems=%d currencies=%d rewards=%d missions=%d checked=%d\n",
		*dir, len(items), len(currencies), len(rewards), len(missions), checked)
	fmt.Printf("blocked mission rewards=%d (across %d missions) granted-with-gap=%d\n",
		len(bads), len(blockedMissions), len(warns))

	report := func(title string, xs []bad) {
		if len(xs) == 0 {
			return
		}
		byWhy := map[string]map[string]int{}
		for _, b := range xs {
			key := b.why
			if b.cat >= 0 {
				key = fmt.Sprintf("%s (category %d)", b.why, b.cat)
			}
			if byWhy[key] == nil {
				byWhy[key] = map[string]int{}
			}
			byWhy[key][b.ref]++
		}
		fmt.Printf("\n== %s ==\n", title)
		keys := make([]string, 0, len(byWhy))
		for k := range byWhy {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, key := range keys {
			refs := byWhy[key]
			fmt.Printf("%s: %d distinct\n", key, len(refs))
			names := make([]string, 0, len(refs))
			for r := range refs {
				names = append(names, r)
			}
			sort.Strings(names)
			limit := len(names)
			if !*listMissing && limit > 25 {
				limit = 25
			}
			for _, n := range names[:limit] {
				fmt.Printf("  %-42s used by %d mission reward(s)\n", n, refs[n])
			}
			if limit < len(names) {
				fmt.Printf("  ... %d more (use -list)\n", len(names)-limit)
			}
		}
	}
	report("blocked (claim stays pending)", bads)
	report("granted, but master data cannot name the badge", warns)

	sort.Slice(bads, func(i, j int) bool { return bads[i].mission < bads[j].mission })
	if len(want) > 0 {
		for _, b := range bads {
			fmt.Printf("  mission %d field=%s group=%s category=%d ref=%q -> %s\n",
				b.mission, b.field, b.glabel, b.cat, b.ref, b.why)
		}
	}

	if len(bads) > 0 {
		// Non-zero exit lets update-masterdata.ps1 treat a new blocker as a
		// reportable drift instead of a silent pass. Exit last so -missions still
		// prints its per-row detail.
		os.Exit(3)
	}
}
