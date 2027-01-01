// Command badgebackfill repairs the title badge exp deficit left by mission
// claims before the badgeexp build: those claims minted the badge rows but
// discarded the category-16 exp, so every character's _titleBadgeExp stayed
// behind what the official settlement would have paid.
//
// The debt is reconstructed from the save itself, not from the badges: every
// claimed mission (user_mission state=3, user_loop_mission received grants)
// whose reward group carries a category-16 row owed that row's num per grant.
// The tool credits (expected - held) per character, so it is monotonic and
// idempotent - claims settled correctly after badgeexp already paid their
// share and are never counted twice.
//
// Dry-run by default; -apply writes through the same MutateUnderLock path the
// server uses, so hashes and save revisions stay consistent. Close the game
// before -apply: a live client copy could otherwise push its stale rows back.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"lilypad/internal/config"
	"lilypad/internal/deltacomm"
	"lilypad/internal/master"
	"lilypad/internal/store/postgres"
)

const rewardCategoryTitleBadgeExp = 16

type owedEntry struct {
	missionID  int64
	missionLbl string
	group      string
	charID     int64
	charLbl    string
	num        int64
	times      int64
}

type problem struct {
	missionID int64
	why       string
}

func toI(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case string:
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	}
	return 0, false
}

// computeOwed walks the claimed missions and sums the category-16 exp each one
// owed per character. times is 1 for one-time claims and the paid grant count
// for loop claims, mirroring the settlement loop's num*times.
func computeOwed(md *master.Data, missions, loops []deltacomm.Row) (map[int64]int64, []owedEntry, []problem) {
	owed := map[int64]int64{}
	var entries []owedEntry
	var problems []problem
	claim := func(missionID int64, times int64, src string) {
		if times <= 0 {
			return
		}
		group, ok := md.MissionRewardGroup(missionID)
		if !ok {
			problems = append(problems, problem{missionID, src + ": no reward group in master"})
			return
		}
		for _, reward := range md.RewardGroup(group) {
			if reward.Category != rewardCategoryTitleBadgeExp {
				continue
			}
			if reward.Num == 0 {
				continue
			}
			cid, ok := md.CharacterID(reward.MasterLabel)
			if !ok {
				problems = append(problems, problem{missionID,
					src + ": exp row names unknown character " + reward.MasterLabel})
				continue
			}
			owed[cid] += reward.Num * times
			lbl, _ := md.MissionLabel(missionID)
			entries = append(entries, owedEntry{
				missionID: missionID, missionLbl: lbl, group: group,
				charID: cid, charLbl: reward.MasterLabel, num: reward.Num, times: times,
			})
		}
	}
	for _, row := range missions {
		id, _ := toI(row["_masterMissionId"])
		state, _ := toI(row["_state"])
		if state == 3 {
			claim(id, 1, "mission")
		}
	}
	for _, row := range loops {
		id, _ := toI(row["_masterMissionId"])
		received, _ := toI(row["_receivedCount"])
		claim(id, received, "loop mission")
	}
	return owed, entries, problems
}

// planCredits compares the owed totals with what each character already holds.
// Only characters with a saved row can receive exp, matching the live mint path.
func planCredits(owed map[int64]int64, chars []deltacomm.Row) (map[int64]int64, []int64) {
	deltas := map[int64]int64{}
	var missing []int64
	ids := make([]int64, 0, len(owed))
	for id := range owed {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	held := map[int64]int64{}
	for _, row := range chars {
		id, _ := toI(row["_masterCharacterId"])
		cur, _ := toI(row["_titleBadgeExp"])
		held[id] = cur
	}
	for _, id := range ids {
		cur, ok := held[id]
		if !ok {
			missing = append(missing, id)
			continue
		}
		if d := owed[id] - cur; d > 0 {
			deltas[id] = d
		}
	}
	return deltas, missing
}

func applyBackup(path string, chars []deltacomm.Row) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(chars, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func main() {
	cfgPath := flag.String("config", "config.local.yaml", "server config (DSN and master data dir)")
	dsn := flag.String("dsn", "", "override the config DSN")
	data := flag.String("data", "", "override the master data directory")
	backupDir := flag.String("backup-dir", "backups", "directory for pre-apply backups")
	user := flag.String("user", "", "x_uid or numeric user id (default: the only account)")
	apply := flag.Bool("apply", false, "write the credits through MutateUnderLock (default: dry run)")
	flag.Parse()
	ctx := context.Background()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(1)
	}
	if *dsn != "" {
		cfg.DB.DSN = *dsn
	}
	if *data != "" {
		cfg.DataDir = *data
	}
	md, err := master.Load(cfg.DataDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "master:", err)
		os.Exit(1)
	}

	// Resolve the target account. Read-only listing straight from the accounts
	// table; GetOrCreate must not be used here because it seeds new accounts.
	pool, err := pgxpool.New(ctx, cfg.DB.DSN)
	if err != nil {
		fmt.Fprintln(os.Stderr, "db:", err)
		os.Exit(1)
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `SELECT user_id, x_uid FROM accounts ORDER BY user_id`)
	if err != nil {
		fmt.Fprintln(os.Stderr, "accounts:", err)
		os.Exit(1)
	}
	type account struct {
		id   int64
		xuid string
	}
	var accounts []account
	for rows.Next() {
		var a account
		if err := rows.Scan(&a.id, &a.xuid); err != nil {
			rows.Close()
			fmt.Fprintln(os.Stderr, "accounts:", err)
			os.Exit(1)
		}
		accounts = append(accounts, a)
	}
	rows.Close()
	if len(accounts) == 0 {
		fmt.Fprintln(os.Stderr, "no accounts in the database")
		os.Exit(1)
	}
	uid := accounts[0].id
	if *user != "" {
		found := false
		for _, a := range accounts {
			if a.xuid == *user || strconv.FormatInt(a.id, 10) == *user {
				uid, found = a.id, true
				break
			}
		}
		if !found {
			fmt.Fprintf(os.Stderr, "account %q not found (%d accounts in db)\n", *user, len(accounts))
			os.Exit(1)
		}
	} else if len(accounts) > 1 {
		fmt.Fprintf(os.Stderr, "%d accounts present, pick one with -user\n", len(accounts))
		os.Exit(1)
	}
	fmt.Printf("user_id=%d x_uid=%s (accounts=%d)\n", uid, func() string {
		for _, a := range accounts {
			if a.id == uid {
				return a.xuid
			}
		}
		return "?"
	}(), len(accounts))

	pg, err := postgres.New(ctx, cfg.DB.DSN, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "store:", err)
		os.Exit(1)
	}
	defer pg.Close()

	cur, err := pg.GetTables(ctx, uid, []string{"user_mission", "user_loop_mission", "user_character", "user_title_badge"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "read:", err)
		os.Exit(1)
	}
	owed, entries, problems := computeOwed(md, cur["user_mission"], cur["user_loop_mission"])
	deltas, missing := planCredits(owed, cur["user_character"])
	charLabels := map[int64]string{}
	if f, ok := md.File("MasterCharacter"); ok {
		for _, r := range f.Items {
			if id, ok := toI(r["id"]); ok {
				if lbl, _ := r["label"].(string); lbl != "" {
					charLabels[id] = lbl
				}
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].charID != entries[j].charID {
			return entries[i].charID < entries[j].charID
		}
		return entries[i].missionID < entries[j].missionID
	})
	fmt.Printf("claimed badge-exp missions=%d characters=%d badges_in_save=%d\n",
		len(entries), len(owed), len(cur["user_title_badge"]))
	for _, e := range entries {
		fmt.Printf("  mission %d %-40s char %-12s (id %d) num %-5d x %d\n",
			e.missionID, e.missionLbl, e.charLbl, e.charID, e.num, e.times)
	}
	for _, p := range problems {
		fmt.Printf("  PROBLEM mission %d: %s\n", p.missionID, p.why)
	}
	for _, id := range missing {
		fmt.Printf("  SKIP owed character %d (%s) has no user_character row in the save\n", id, charLabels[id])
	}
	held := map[int64]int64{}
	for _, row := range cur["user_character"] {
		id, _ := toI(row["_masterCharacterId"])
		cur, _ := toI(row["_titleBadgeExp"])
		held[id] = cur
	}
	for _, row := range cur["user_character"] {
		id, _ := toI(row["_masterCharacterId"])
		d := deltas[id]
		if _, owedChar := owed[id]; !owedChar && d == 0 {
			continue
		}
		fmt.Printf("  character %d (%s): held %d -> %d (+%d)\n", id, charLabels[id], held[id], held[id]+d, d)
	}

	if len(deltas) == 0 {
		fmt.Println("nothing to credit; the save already matches the master-derived totals")
		return
	}
	if !*apply {
		fmt.Printf("dry run: %d credits totalling %d exp; rerun with -apply\n",
			len(deltas), func() int64 {
				var s int64
				for _, d := range deltas {
					s += d
				}
				return s
			}())
		return
	}

	backup := filepath.Join(*backupDir,
		fmt.Sprintf("badgebackfill-user_character-%d.json", time.Now().Unix()))
	if err := applyBackup(backup, cur["user_character"]); err != nil {
		fmt.Fprintln(os.Stderr, "backup:", err)
		os.Exit(1)
	}
	fmt.Println("backed up user_character to", backup)

	hashes, err := pg.MutateUnderLock(ctx, uid, []string{"user_character"}, func(latest map[string][]deltacomm.Row) (deltacomm.Deltas, error) {
		var put []deltacomm.Row
		for _, row := range latest["user_character"] {
			id, _ := toI(row["_masterCharacterId"])
			d, ok := deltas[id]
			if !ok {
				continue
			}
			total, err := addExp(row, d)
			if err != nil {
				return deltacomm.Deltas{}, fmt.Errorf("character %d: %w", id, err)
			}
			put = append(put, row)
			fmt.Printf("  credited %d -> %d (+%d)\n", id, total, d)
		}
		if len(put) == 0 {
			return deltacomm.Deltas{}, fmt.Errorf("no matching character rows in the latest save")
		}
		return deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{"user_character": put}}, nil
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "apply:", err)
		os.Exit(1)
	}
	fmt.Printf("applied %d credits; user_character hash=%s\n", len(deltas), hashes["user_character"])
	fmt.Println("close and reopen the game so the client reloads the save")
}

func addExp(row deltacomm.Row, amount int64) (int64, error) {
	var cur int64
	if v, ok := toI(row["_titleBadgeExp"]); ok {
		cur = v
	}
	if amount < 0 || cur > int64(^uint64(0)>>1)-amount {
		return 0, fmt.Errorf("exp overflows int64")
	}
	row["_titleBadgeExp"] = cur + amount
	return cur + amount, nil
}
