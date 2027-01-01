package main

// ptaudit audits LotteryPointItemID for every MasterLottery row and clusters
// the misses by their MasterLotteryShop.releaseLabel pattern, so shared-pt
// families whose item mapping still fails are visible in one shot.

import (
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

func main() {
	d, err := master.Load(os.Args[1])
	if err != nil {
		panic(err)
	}
	lot, _ := d.File("MasterLottery")
	shopFile, _ := d.File("MasterLotteryShop")

	type miss struct {
		lotteryID int64
		shopID    int64
		rel       string
	}
	misses := []miss{}
	okCount := 0
	relClusters := map[string]int{}

	for _, r := range lot.Items {
		id, _ := num(r["id"])
		shopID, _ := num(r["masterLotteryShopId"])
		if shopID == 0 {
			continue
		}
		shop, ok := shopFile.ByID[shopID]
		if !ok {
			misses = append(misses, miss{id, shopID, "<shop missing>"})
			relClusters["<shop missing>"]++
			continue
		}
		rel, _ := shop["releaseLabel"].(string)
		pid, ok := d.LotteryPointItemID(id)
		if ok && pid > 0 {
			okCount++
			continue
		}
		// 聚类键：去掉末段池后缀的家族前缀（rp58_A → rp58_*）
		key := rel
		if i := strings.LastIndex(rel, "_"); i > len("release.lotteryShop_") {
			key = rel[:i+1] + "*"
		}
		misses = append(misses, miss{id, shopID, rel})
		relClusters[key]++
	}

	fmt.Printf("lotteries with shop: ok=%d miss=%d\n", okCount, len(misses))
	fmt.Println("--- miss clusters by family prefix ---")
	keys := make([]string, 0, len(relClusters))
	for k := range relClusters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Printf("%-45s x%d\n", k, relClusters[k])
	}
	fmt.Println("--- miss detail (lotteryId shopId rel) ---")
	sort.Slice(misses, func(i, j int) bool { return misses[i].lotteryID < misses[j].lotteryID })
	for _, m := range misses {
		fmt.Printf("%d\t%d\t%s\n", m.lotteryID, m.shopID, m.rel)
	}
}
