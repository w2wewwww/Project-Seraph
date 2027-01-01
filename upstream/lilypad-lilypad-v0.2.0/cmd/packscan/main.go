// Command packscan reports the payment-catalog surface for configuration:
// every MasterGamelibProduct row with its Steam (platform 4) release state at
// scan time and the contents of its reward/amenity group, plus the
// MasterReason / MasterReward labels a registration gift could be built from.
// Usage: packscan <masterDir> <outFile> [nowUnix]
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"lilypad/internal/master"
)

func num(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		if x == "" {
			return 0, false
		}
		n, err := strconv.ParseInt(x, 10, 64)
		return n, err == nil
	}
	return 0, false
}

func str(row master.Row, key string) string {
	s, _ := row[key].(string)
	return s
}

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: packscan <masterDir> <outFile> [nowUnix]")
		os.Exit(2)
	}
	md, err := master.Load(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "load master:", err)
		os.Exit(1)
	}
	now := time.Now().Unix()
	if len(os.Args) > 3 {
		if n, err := strconv.ParseInt(os.Args[3], 10, 64); err == nil {
			now = n
		}
	}
	f, err := os.Create(os.Args[2])
	if err != nil {
		fmt.Fprintln(os.Stderr, "create out:", err)
		os.Exit(1)
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()
	fmt.Fprintf(w, "now=%d (%s JST)\n\n", now, time.Unix(now, 0).In(time.FixedZone("JST", 9*3600)).Format("2006-01-02 15:04:05"))

	names := itemNameIndex(md)
	groups := func(label string) string {
		rws := md.RewardGroup(label)
		parts := make([]string, 0, len(rws))
		for _, r := range rws {
			nm := names[r.MasterLabel]
			parts = append(parts, fmt.Sprintf("id=%d cat=%d num=%d label=%s name=%s", r.ID, r.Category, r.Num, r.MasterLabel, nm))
		}
		return strings.Join(parts, " | ")
	}

	// ---- MasterGamelibProduct
	prod, _ := md.File("MasterGamelibProduct")
	fmt.Fprintf(w, "===== MasterGamelibProduct rows=%d =====\n", len(prod.Items))
	for _, r := range prod.Items {
		id, _ := num(r["id"])
		typ, _ := num(r["type"])
		rel := str(r, "releaseLabel")
		open := md.IsOpenedFor(rel, now, master.PlatformSteam, 0)
		reward := str(r, "rewardGroupLabel")
		if typ == 0 && reward == "" {
			continue // plain quartz tier, already served by DefaultSteamGemSKUs
		}
		fmt.Fprintf(w, "product\tid=%d\ttype=%d\topened=%v\trel=%s\tlabel=%s\tname=%s\tdebugPrice=%d\tdebugHC=%d\tisSale=%v\tisPickUp=%v\ttab=%v\tannouncementId=%v\n",
			id, typ, open, rel, str(r, "label"), str(r, "name"), must(num(r["debugPrice"])), must(num(r["debugHC"])), r["isSale"], r["isPickUp"], r["tab"], r["announcementId"])
		fmt.Fprintf(w, "\tdesc=%s\n", strings.ReplaceAll(str(r, "description"), "\n", "\\n"))
		if reward != "" {
			fmt.Fprintf(w, "\trewardGroup=%s :: %s\n", reward, groups(reward))
		}
		if am := str(r, "amenityLabel"); am != "" {
			fmt.Fprintf(w, "\tamenity=%s\n", am)
		}
	}

	// ---- MasterReward groups usable for a registration gift
	fmt.Fprintf(w, "\n===== MasterReward groupLabels matching gift/campaign/regist/present/beginner/startdash =====\n")
	rwFile, _ := md.File("MasterReward")
	seen := map[string]bool{}
	var labels []string
	for _, r := range rwFile.Items {
		g := str(r, "groupLabel")
		if g == "" || seen[g] {
			continue
		}
		seen[g] = true
		if strings.Contains(strings.ToLower(g), "gift") || strings.Contains(strings.ToLower(g), "campaign") ||
			strings.Contains(strings.ToLower(g), "regist") || strings.Contains(strings.ToLower(g), "present") ||
			strings.Contains(strings.ToLower(g), "beginner") || strings.Contains(strings.ToLower(g), "startdash") ||
			strings.Contains(strings.ToLower(g), "hcshop") || strings.Contains(strings.ToLower(g), "pack") {
			labels = append(labels, g)
		}
	}
	sort.Strings(labels)
	for _, g := range labels {
		rel := ""
		for _, r := range rwFile.Items {
			if str(r, "groupLabel") == g {
				rel = str(r, "releaseLabel")
				break
			}
		}
		fmt.Fprintf(w, "group\tlabel=%s\topened=%v\trel=%s\n\t%s\n", g, md.IsOpenedFor(rel, now, master.PlatformSteam, 0), rel, groups(g))
	}

	// ---- MasterReason candidates
	fmt.Fprintf(w, "\n===== MasterReason rows matching gift/present/campaign/register/login/invite =====\n")
	reason, _ := md.File("MasterReason")
	for _, r := range reason.Items {
		l := strings.ToLower(str(r, "label"))
		if strings.Contains(l, "gift") || strings.Contains(l, "present") || strings.Contains(l, "campaign") ||
			strings.Contains(l, "regist") || strings.Contains(l, "login") || strings.Contains(l, "invite") ||
			strings.Contains(l, "startdash") || strings.Contains(l, "beginner") {
			id, _ := num(r["id"])
			fmt.Fprintf(w, "reason\tid=%d\tlabel=%s\ttitle=%s\tdesc=%s\trel=%s\n", id, str(r, "label"), str(r, "title"), str(r, "description"), str(r, "releaseLabel"))
		}
	}

	// ---- existing productlist surface for comparison
	fmt.Fprintf(w, "\n===== ProductList(now) served today =====\n")
	for _, p := range md.ProductList(now) {
		fmt.Fprintf(w, "served\tproduct_id=%v\tname=%v\tprice=%v\tcharge_gem=%v\tproduct_type=%v\n",
			p["product_id"], p["name"], p["price"], p["charge_gem"], p["product_type"])
	}
}

func must(v int64, _ bool) int64 { return v }

func itemNameIndex(md *master.Data) map[string]string {
	out := map[string]string{}
	f, ok := md.File("MasterItem")
	if !ok {
		return out
	}
	for _, r := range f.Items {
		lbl := str(r, "label")
		if lbl == "" {
			continue
		}
		out[lbl] = str(r, "name")
	}
	return out
}
