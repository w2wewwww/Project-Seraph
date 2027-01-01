// Command explcheck reproduces draws for the permanent exploration lotteries
// using the live roll code, to see whether single pulls follow the master
// rates (A79/S18/SS3) or collapse onto one tier.
package main

import (
	"fmt"
	"math/rand"
	"os"

	"lilypad/internal/master"
)

func main() {
	dir := os.Args[1]
	d, err := master.Load(dir)
	if err != nil {
		panic(err)
	}
	cardFile, ok := d.File("MasterCard")
	if !ok {
		panic("no MasterCard")
	}
	rar := func(id int64) int64 {
		row, ok := cardFile.ByID[id]
		if !ok {
			return -1
		}
		r, _ := row["rarity"].(float64)
		return int64(r)
	}
	zero := func(int) int { return 0 }
	_ = zero
	alwaysA := func(n int) int { return 0 }
	rng := rand.New(rand.NewSource(7))
	rnd := rng.Intn

	// deterministic worst cases
	for name, fn := range map[string]master.IntnFunc{"always-first-row": alwaysA, "always-last": func(n int) int { return n - 1 }} {
		r1, err := d.RollAtStep(62004091, 1, 0, fn)
		if err != nil {
			panic(err)
		}
		r10, err := d.RollAtStep(62004092, 10, 0, fn)
		if err != nil {
			panic(err)
		}
		fmt.Printf("%s: single rar=%d (card %d); 10-pull rar=", name, rar(r1[0].RewardID), r1[0].RewardID)
		for _, r := range r10 {
			fmt.Printf("%d ", rar(r.RewardID))
		}
		fmt.Println()
	}

	// statistical: 20000 singles + 2000x ten pulls
	hist := map[int64]int{}
	for i := 0; i < 20000; i++ {
		r, err := d.RollAtStep(62004091, 1, int64(i), rnd)
		if err != nil {
			panic(err)
		}
		hist[rar(r[0].RewardID)]++
	}
	fmt.Printf("62004091 singles x20000: r1=%d (%.1f%%) r2=%d (%.1f%%) r3=%d (%.1f%%) unknown=%d\n",
		hist[1], 100*float64(hist[1])/200, hist[2], 100*float64(hist[2])/200, hist[3], 100*float64(hist[3])/200, hist[-1])
	ten := map[int64]int{}
	withS := 0
	for i := 0; i < 2000; i++ {
		rs, err := d.RollAtStep(62004092, 10, int64(i), rnd)
		if err != nil {
			panic(err)
		}
		hs := false
		for _, r := range rs {
			rr := rar(r.RewardID)
			ten[rr]++
			if rr >= 2 {
				hs = true
			}
		}
		if hs {
			withS++
		}
	}
	tot := ten[1] + ten[2] + ten[3]
	fmt.Printf("62004092 10-pulls x2000: r1=%.1f%% r2=%.1f%% r3=%.1f%%; packs with >=1 S+: %d/2000\n",
		100*float64(ten[1])/float64(tot), 100*float64(ten[2])/float64(tot), 100*float64(ten[3])/float64(tot), withS)
}
