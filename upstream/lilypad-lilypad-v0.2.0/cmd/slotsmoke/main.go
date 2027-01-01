// Command slotsmoke exercises the corrected slot-based guarantee against the
// real master data: per-position rarities for worst-case (always-first-tier)
// rolls at low and high lifetime steps, plus an aggregate distribution check.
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
	rng := rand.New(rand.NewSource(42))
	rnd := rng.Intn

	for _, pool := range []int64{62008282, 62008302} {
		for _, step := range []int64{0, 50} {
			rewards, err := d.RollAtStep(pool, 10, step, zero)
			if err != nil {
				panic(err)
			}
			fmt.Printf("pool=%d step=%d worst-case rarities: ", pool, step)
			for _, r := range rewards {
				fmt.Printf("%d ", rar(r.RewardID))
			}
			fmt.Println()
		}
		// aggregate: 2000 x 10-pulls, random
		perPos := make([]map[int64]int, 10)
		packsWithS := 0
		for i := 0; i < 2000; i++ {
			rewards, err := d.RollAtStep(pool, 10, int64(i), rnd)
			if err != nil {
				panic(err)
			}
			hasS := false
			for p, r := range rewards {
				rr := rar(r.RewardID)
				if perPos[p] == nil {
					perPos[p] = map[int64]int{}
				}
				perPos[p][rr]++
				if rr >= 2 {
					hasS = true
				}
			}
			if hasS {
				packsWithS++
			}
		}
		fmt.Printf("pool=%d random 2000x10-pull: packs with >=1 S-or-above: %d/2000\n", pool, packsWithS)
		for p := 0; p < 10; p++ {
			fmt.Printf("  pos %2d:", p+1)
			for _, rr := range []int64{1, 2, 3, 4} {
				fmt.Printf(" r%d=%.1f%%", rr, 100*float64(perPos[p][rr])/2000)
			}
			fmt.Println()
		}
	}
}
