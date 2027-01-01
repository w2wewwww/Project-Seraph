package httpapi

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/master"
	"lilypad/internal/store"
)

// envelope returns the common server-authoritative response envelope with the
// given extra fields merged in.
func (s *Server) envelope(extra map[string]any) map[string]any {
	out := map[string]any{
		"code":          0,
		"serverCommand": []any{},
		"systemLock":    s.systemLocks,
		"lotteryShop":   s.lotteryShopIDs(),
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// handleMigrationPrepare returns just the envelope (no tables), matching the
// captured /api/user/migration/prepare response.
func (s *Server) handleMigrationPrepare(w http.ResponseWriter, r *http.Request) {
	s.respond(w, r, s.envelope(nil))
}

// handleRandomSetup seeds the player's user_random table with server-generated
// RNG state (one row per lottery type, matching the captured shape).
func (s *Server) handleRandomSetup(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.playerIDChecked(w, r)
	if !ok {
		return
	}
	rows := make([]deltacomm.Row, 0, 18)
	// UserRandomLotteryType runs 1..18 (dump.cs): 14=EndlessExpeditionField,
	// 15..17 the other maze rolls, 18=DrawLatentAbilityByBattle. Seeding only
	// 1..13 made the maze's field lottery read a missing row and the client
	// aborted world generation with "数値を初期化していません".
	for lotteryType := 1; lotteryType <= 18; lotteryType++ {
		rows = append(rows, deltacomm.Row{
			"_lotteryType": lotteryType,
			"_seed":        rand.Uint32(),
			"_index":       10,
			"_x":           rand.Uint32(),
			"_y":           rand.Uint32(),
			"_z":           rand.Uint32(),
			"_w":           rand.Uint32(),
		})
	}
	d := deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{"user_random": rows}}
	hashes, err := s.store.ApplyDeltas(r.Context(), userID, d, nil)
	if err != nil {
		s.log.Error("random/setup", "err", err)
		s.fail(w, r, 1, "random setup failed")
		return
	}
	s.respond(w, r, s.envelope(map[string]any{
		"tables": map[string]any{"putItems": map[string]any{"user_random": rows}},
		"hashes": hashes,
	}))
}

// lotteryDrawRequest is the subset of /api/lottery/draw we consume.
type lotteryDrawRequest struct {
	Hdr             string `json:"hdr"`
	MasterLotteryID int64  `json:"masterLotteryId"`
	RewardCount     int    `json:"rewardCount"`
	// ConsumeType is the player's chosen payment method (Gem/ChargeGem/Ticket/
	// TermStockItem*). An explicit Ticket choice overrides the quoted gem price.
	// Legacy clients can send consumeType:0 on paid-only pools; their master
	// definition still requires paid quartz.
	ConsumeType       int64    `json:"consumeType"`
	GemCost           int64    `json:"gemCost"`
	TicketCost        int64    `json:"ticketCost"`
	TermStockItemUids []string `json:"termStockItemUids"`
	TermStockItemCost int64    `json:"termStockItemCost"`
	// SelectCardIDs carries the player's selection for えらべる (choose-your-
	// guaranteed-card) pools: the ids are injected into the draw results
	// server-side for plain choose pools (wish and step pools skip it).
	SelectCardIDs []int64 `json:"selectCardIds"`
}

// gemChargeCost evaluates a gem payment after the chosen payment method has
// been resolved. Ticket and term-stock requests can echo a quoted gem price;
// callers must exclude those methods before using this helper. Legacy gem
// pulls can send consumeType:0, so their positive declared cost still applies.
//
// When the player IS spending gems (gemCost > 0) and validate is on, an
// authoritative gem cost from the local MasterLottery snapshot overrides the
// client's number (anti-cheat clamp). When the lottery is unknown to the
// snapshot (a live banner) or is not gem-paid there, the client's declared
// gemCost is used so paid draws on new banners still consume. With validate off,
// the client's gemCost is always used as-is.
func gemChargeCost(reqGemCost, masterGemCost int64, masterIsGemPaid, validate bool) int64 {
	if reqGemCost <= 0 {
		return 0
	}
	if validate && masterIsGemPaid && masterGemCost > 0 {
		return masterGemCost
	}
	return reqGemCost
}

// handleLotteryDraw performs a server-authoritative weighted gacha roll over the
// lottery's master rate/reward groups, grants new cards or converts duplicates
// to style pieces, increments lottery counters, and persists.
// injectSelectedCards converts the えらべる picks the client declares in
// selectCardIds into draw results: each picked card replaces one rolled
// reward from the tail of the batch, skipping cards already rolled. Only
// plain choose pools reach this — wish and step pools skip the injection
// (see the contract comment in handleLotteryDraw).
func injectSelectedCards(rewards []master.Reward, selected []int64) []master.Reward {
	if len(selected) == 0 || len(rewards) == 0 {
		return rewards
	}
	inRoll := map[int64]bool{}
	for _, r := range rewards {
		if r.Category == master.RewardCategoryCard {
			inRoll[r.RewardID] = true
		}
	}
	pos := len(rewards) - 1
	for _, id := range selected {
		if id <= 0 || inRoll[id] {
			continue
		}
		if pos < 0 {
			break
		}
		rewards[pos] = master.Reward{Category: master.RewardCategoryCard, RewardID: id}
		inRoll[id] = true
		pos--
	}
	return rewards
}

// --- lottery/draw: settle a gacha pull ---

func (s *Server) handleLotteryDraw(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.playerIDChecked(w, r)
	if !ok {
		return
	}
	var req lotteryDrawRequest
	if err := s.decode(r, &req); err != nil {
		s.fail(w, r, 1, "bad lottery request")
		return
	}
	if req.RewardCount < 0 || req.RewardCount > master.MaxDrawCount || req.GemCost < 0 || req.TicketCost < 0 || req.TermStockItemCost < 0 {
		s.fail(w, r, 1, "invalid lottery amounts")
		return
	}
	if req.ConsumeType == 2 && (req.TicketCost <= 0 || req.TermStockItemCost > 0) {
		s.fail(w, r, 1, "invalid ticket payment")
		return
	}
	now := s.gameNow(r.Context()).Unix()
	put := map[string]any{}
	var results []deltacomm.Row
	masterCT, masterCost, masterOK := s.master.LotteryConsume(req.MasterLotteryID, req.RewardCount)
	paidOnly := masterOK && masterCT == master.LotteryConsumeChargeGem || !masterOK && req.ConsumeType == master.LotteryConsumeChargeGem
	masterGemPaid := masterOK && (masterCT == 0 || masterCT == master.LotteryConsumeChargeGem || masterCT == 3 || masterCT == 6)
	gemPayment := req.ConsumeType != 2 && req.TermStockItemCost == 0

	hashes, err := s.store.MutateWithGems(r.Context(), userID,
		[]string{"user_card", "user_lottery", "user_item", "user_term_stock_item", "user_currency", "user_lottery_encore", "user_lottery_gauge", "user_lottery_reward_select"},
		func(cur map[string][]deltacomm.Row) (deltacomm.Deltas, store.GemChange, error) {
			if req.ConsumeType == 2 && req.TicketCost > 0 && s.master != nil {
				if tid, _, ok := s.master.LotteryTicket(req.MasterLotteryID); ok {
					if itemCount(cur["user_item"], tid) < req.TicketCost {
						return deltacomm.Deltas{}, store.GemChange{}, errInsufficientTickets
					}
				} else {
					return deltacomm.Deltas{}, store.GemChange{}, errors.New("unknown lottery ticket")
				}
			}
			if err := ensureTermStock(cur["user_term_stock_item"], req.TermStockItemUids, req.TermStockItemCost); err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			firstAcquiredLimitBreakCards, err := s.master.LotteryFirstAcquiredLimitBreakCards(req.MasterLotteryID, now)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			step := lotteryStep(cur["user_lottery"], req.MasterLotteryID)
			// Price, reward count and rates resolve from the same stored step while
			// holding the player lock, including concurrent requests and retries.
			drawCount, drawMasterCost := req.RewardCount, masterCost
			stepCost, stepCount, priced, err := s.master.LotteryStepAmounts(req.MasterLotteryID, step)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			if priced {
				drawMasterCost = stepCost
				if drawCount == 0 {
					drawCount = stepCount
				} else if drawCount != stepCount {
					return deltacomm.Deltas{}, store.GemChange{}, errors.New("lottery step reward count mismatch")
				}
			}
			var cost int64
			if gemPayment {
				if paidOnly && drawMasterCost > 0 && req.GemCost == 0 {
					return deltacomm.Deltas{}, store.GemChange{}, errors.New("paid lottery requires quartz")
				}
				cost = gemChargeCost(req.GemCost, drawMasterCost, masterGemPaid, s.cfg.GemValidateCost())
				if priced && req.GemCost > 0 && s.cfg.GemValidateCost() {
					cost = drawMasterCost
				}
			}
			rewards, err := s.master.RollAtStep(req.MasterLotteryID, drawCount, step, func(n int) int { return rand.IntN(n) })
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			var shopID int64
			var haveShop bool
			if s.master != nil {
				shopID, haveShop = s.master.LotteryShopID(req.MasterLotteryID)
			}
			// selectCardIds 契约（实测修正）：客户端在 wishlist 池与
			// えらべる step 池的每次 draw 都发送完整注册选择列表，
			// 不是逐步保底 —— 注入它把 10 连全换成选择卡（保底1S 变
			// 全S），且注入结果不合 step 换组构成被客户端拒绝（卡住）.
			// 两类池一律跳过注入：概率由 step 表逐位驱动（保底位走换
			// 组），选择槽经 convertWishSlots 转换为注册卡。仅普通池
			// （无 wish 槽、无 step 表）保留注入（えらべる 选择直购池）.
			hasSlots := s.master != nil && s.master.HasWishSlots(req.MasterLotteryID)
			if !(hasSlots || s.master.LotteryUsesStepTable(req.MasterLotteryID)) {
				rewards = injectSelectedCards(rewards, req.SelectCardIDs)
			}
			if hasSlots && shopID > 0 {
				rewards = convertWishSlots(s.master, shopID, rewards, cur["user_lottery_reward_select"])
			}
			if err := validateLotteryRewards(s.master, ownedCardIDs(cur["user_card"]), rewards); err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			cards, res, pieceDelta, currencyDelta := grantLotteryRewards(s.master, ownedCardIDs(cur["user_card"]), firstAcquiredLimitBreakCards, req.MasterLotteryID, rewards, now)
			results = res
			if s.master != nil {
				if pid, ok := s.master.LotteryPointItemID(req.MasterLotteryID); ok && len(rewards) > 0 {
					pieceDelta[pid] += int64(len(rewards))
				}
			}
			// Gauge: advance progress per drawn card and settle every threshold
			// the new progress crosses. There is no gauge-reward receive RPC in
			// official traffic, so the server pays them through this draw.
			var gaugeRow deltacomm.Row
			var gaugeSettle gaugeSettlement
			var gaugeRewardGroup string
			if haveShop && s.master.LotteryCanIncreaseGauge(req.MasterLotteryID) {
				if g, ok := s.master.GaugeForShop(shopID); ok {
					gaugeRewardGroup = g.RewardGroup
					gaugeRow = bumpGauge(cur["user_lottery_gauge"], g, len(rewards))
				}
			}
			if gaugeRow != nil {
				gaugeSettle = settleGaugeThresholds(s.master, gaugeRewardGroup, gaugeReceived(gaugeRow), asInt(gaugeRow["_progress"]))
				for id, n := range gaugeSettle.items {
					pieceDelta[id] += n
				}
				for id, n := range gaugeSettle.currencies {
					currencyDelta[id] += n
				}
				appendGaugeReceived(gaugeRow, gaugeSettle.granted)
			}
			var consumed []deltacomm.Row
			if req.ConsumeType == 2 && req.TicketCost > 0 && s.master != nil {
				if tid, _, ok := s.master.LotteryTicket(req.MasterLotteryID); ok {
					consumed = applyItemConsume(cur["user_item"], tid, req.TicketCost)
					cur["user_item"] = overlayItems(cur["user_item"], consumed)
				}
			}
			granted, err := applyItemGrants(cur["user_item"], pieceDelta)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			itemRows := overlayItems(consumed, granted)
			termRows := consumeTermStock(cur["user_term_stock_item"], req.TermStockItemUids, req.TermStockItemCost)
			termRows = append(termRows, mintTermStock(gaugeSettle.termStock, now)...)
			lotteryRow, err := nextLotteryRow(cur["user_lottery"], req.MasterLotteryID, len(rewards), now)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			currencyRows, err := applyCurrencyGrants(cur["user_currency"], currencyDelta)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}

			d := deltacomm.Deltas{
				PutItems: map[string][]deltacomm.Row{
					"user_lottery": {lotteryRow},
				},
				ReplaceItems: map[string][]deltacomm.Row{
					"user_lottery_result": results,
				},
			}
			put["user_lottery"] = d.PutItems["user_lottery"]
			if len(cards) > 0 {
				d.PutItems["user_card"] = cards
				put["user_card"] = cards
			}
			if len(itemRows) > 0 {
				d.PutItems["user_item"] = itemRows
				put["user_item"] = itemRows
			}
			if len(termRows) > 0 {
				d.PutItems["user_term_stock_item"] = termRows
				put["user_term_stock_item"] = termRows
			}
			if len(currencyRows) > 0 {
				d.PutItems["user_currency"] = currencyRows
				put["user_currency"] = currencyRows
			}
			if gaugeRow != nil {
				d.PutItems["user_lottery_gauge"] = []deltacomm.Row{gaugeRow}
				put["user_lottery_gauge"] = d.PutItems["user_lottery_gauge"]
			}
			if s.master != nil {
				if shopID, ok := s.master.LotteryShopID(req.MasterLotteryID); ok {
					if _, isEnc := s.master.EncoreForShop(shopID); isEnc {
						if row, err := bumpEncore(cur["user_lottery_encore"], shopID, len(rewards), now); err != nil {
							return deltacomm.Deltas{}, store.GemChange{}, err
						} else if row != nil {
							d.PutItems["user_lottery_encore"] = []deltacomm.Row{row}
							put["user_lottery_encore"] = d.PutItems["user_lottery_encore"]
						}
					}
				}
			}
			gch := store.GemChange{}
			if cost > 0 {
				gch.Consume = cost
				gch.ConsumePaidOnly = paidOnly
				gch.ConsumeReason = gem.Reason{Type: gem.ReasonLottery, MasterLotteryID: req.MasterLotteryID}
			}
			return d, gch, nil
		})
	if err != nil {
		if errors.Is(err, gem.ErrInsufficient) {
			s.fail(w, r, 1, "insufficient gems")
			return
		}
		if errors.Is(err, errInsufficientTickets) {
			s.fail(w, r, 1, "insufficient tickets")
			return
		}
		if errors.Is(err, errInsufficientTermStock) {
			s.fail(w, r, 1, "insufficient term-stock")
			return
		}
		s.log.Error("lottery persist", "err", err)
		s.fail(w, r, 1, "lottery draw failed")
		return
	}
	s.respond(w, r, s.syncEnvelope(put, map[string]any{"user_lottery_result": results}, hashes, nil))
}

// --- mission/receive: mark the requested missions as received ---

type missionReceiveRequest struct {
	Hdr              string  `json:"hdr"`
	MasterMissionIDs []int64 `json:"masterMissionIds"`
}

func subscriptionMissionBonus(rows []deltacomm.Row, subscriptionType, now int64) bool {
	if subscriptionType != 1 && subscriptionType != 2 {
		return false
	}
	productID := map[int64]string{1: "115094001", 2: "115094002"}[subscriptionType]
	for _, row := range rows {
		if label, _ := row["_subscriptionLabel"].(string); label != productID {
			continue
		}
		enabled, _ := row["_isEnabled"].(bool)
		if !enabled || asInt(row["_endTimestamp"]) <= now {
			return false
		}
		return asInt(row["_missionBonusStartTimestamp"]) <= now && now < asInt(row["_missionBonusEndTimestamp"])
	}
	return false
}

func (s *Server) handleMissionReceive(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.playerIDChecked(w, r)
	if !ok {
		return
	}
	var req missionReceiveRequest
	if err := s.decode(r, &req); err != nil {
		s.fail(w, r, 1, "bad mission request")
		return
	}
	if len(req.MasterMissionIDs) > 1000 {
		s.fail(w, r, 1, "too many missions")
		return
	}
	var missionRows, currencyRows, itemRows []deltacomm.Row
	var profileRow deltacomm.Row
	var gemDelta int64
	invPut := map[string]any{}
	hashes, err := s.store.MutateWithGems(r.Context(), userID,
		[]string{"user_mission", "user_subscription_second", "user_currency", "user_item", "user_profile",
			"user_character", "user_accessory", "user_term_stock_item", "user_title_badge", "user_stock_system",
			"user_card", "user_arcade_arts", "user_arcade_season", "user_home_background"},
		func(cur map[string][]deltacomm.Row) (deltacomm.Deltas, store.GemChange, error) {
			existing := indexByInt(cur["user_mission"], "_masterMissionId")
			now := s.gameNow(r.Context()).Unix()
			currencyDelta := map[int64]int64{}
			itemDelta := map[int64]int64{}
			profileDelta := map[string]int64{}
			var credits []gem.Credit
			inv := &missionInventory{}
			seen := map[int64]bool{}
			for _, id := range req.MasterMissionIDs {
				if seen[id] {
					continue
				}
				seen[id] = true
				if _, ok := s.master.MissionRewardGroup(id); !ok {
					return deltacomm.Deltas{}, store.GemChange{}, errors.New("unknown mission reward")
				}
				progress := int64(0)
				if prev, ok := existing[id]; ok {
					if asInt(prev["_state"]) == 3 {
						missionRows = append(missionRows, prev)
						continue
					}
					progress = asInt(prev["_progress"])
				}
				row := deltacomm.Row{
					"_masterMissionId": id,
					"_state":           3, // received
					"_progress":        progress,
					"_expireAt":        0,
					"_isDisplayed":     true,
				}
				if prev, ok := existing[id]; ok {
					// A claim changes its state, not its period, visibility or newer fields.
					row = prev
					row["_state"] = 3
				}
				missionRows = append(missionRows, row)
				if s.master != nil {
					if grp, ok := s.master.MissionRewardGroup(id); ok {
						before := gemDelta
						missionLabel, _ := s.master.MissionLabel(id)
						grantTimes := int64(1)
						if subscriptionType, ok := s.master.MonthlyMissionSubscriptionType(id); ok && subscriptionMissionBonus(cur["user_subscription_second"], subscriptionType, now) {
							grantTimes = 2
						}
						if err := accumulateMissionRewards(s.master, grp, missionLabel, grantTimes, len(cur["user_profile"]) > 0, true, inv, currencyDelta, itemDelta, profileDelta, &gemDelta); err != nil {
							return deltacomm.Deltas{}, store.GemChange{}, err
						}
						if amount := gemDelta - before; amount > 0 {
							credits = append(credits, gem.Credit{Amount: amount, Reason: gem.Reason{Type: gem.ReasonMission, MasterMissionID: id}})
						}
					}
				}
			}
			mintRows, mintErr := mintMissionInventory(cur, inv, now)
			if mintErr != nil {
				return deltacomm.Deltas{}, store.GemChange{}, mintErr
			}
			d := deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{"user_mission": missionRows}}
			for tbl, rows := range mintRows {
				d.PutItems[tbl] = rows
				invPut[tbl] = rows
			}
			var err error
			currencyRows, err = applyCurrencyGrants(cur["user_currency"], currencyDelta)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			itemRows, err = applyItemGrants(cur["user_item"], itemDelta)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			if len(currencyRows) > 0 {
				d.PutItems["user_currency"] = currencyRows
			}
			if len(itemRows) > 0 {
				d.PutItems["user_item"] = itemRows
			}
			if len(profileDelta) > 0 && len(cur["user_profile"]) > 0 {
				profileRow = cur["user_profile"][0]
				for f, amt := range profileDelta {
					if err := addRowReward(profileRow, f, amt); err != nil {
						return deltacomm.Deltas{}, store.GemChange{}, err
					}
				}
				d.PutItems["user_profile"] = []deltacomm.Row{profileRow}
			}
			return d, store.GemChange{Add: gemDelta, Credits: credits}, nil
		})
	if err != nil {
		s.log.Error("mission/receive", "err", err)
		s.fail(w, r, 1, "mission receive failed")
		return
	}
	put := map[string]any{"user_mission": missionRows}
	for tbl, rows := range invPut {
		put[tbl] = rows
	}
	if len(currencyRows) > 0 {
		put["user_currency"] = currencyRows
	}
	if len(itemRows) > 0 {
		put["user_item"] = itemRows
	}
	if profileRow != nil {
		put["user_profile"] = []deltacomm.Row{profileRow}
	}
	s.respond(w, r, s.envelope(map[string]any{
		"tables":         map[string]any{"putItems": put},
		"hashes":         emptyMapAsArray(hashes),
		"pendMissionIds": []any{},
	}))
}

// --- gift/receive: move gift rewards into inventory and mark gifts received ---

type giftReceiveRequest struct {
	Hdr           string  `json:"hdr"`
	ClientGiftIDs []int64 `json:"clientGiftIds"`
	ServerGiftIDs []int64 `json:"serverGiftIds"`
}

const rewardCategoryItem = 1

func (s *Server) handleGiftReceive(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.playerIDChecked(w, r)
	if !ok {
		return
	}
	var req giftReceiveRequest
	if err := s.decode(r, &req); err != nil {
		s.fail(w, r, 1, "bad gift request")
		return
	}
	if len(req.ClientGiftIDs)+len(req.ServerGiftIDs) > 1000 {
		s.fail(w, r, 1, "too many gifts")
		return
	}
	now := s.gameNow(r.Context()).Unix()
	put := map[string]any{}
	hashes, err := s.store.MutateWithGems(r.Context(), userID,
		[]string{"user_server_gift", "user_client_gift", "user_item", "user_term_stock_item",
			"user_currency", "user_accessory", "user_stock_system", "user_character", "user_profile"},
		func(cur map[string][]deltacomm.Row) (deltacomm.Deltas, store.GemChange, error) {
			serverGifts := indexByInt(cur["user_server_gift"], "_giftId")
			clientGifts := indexByInt(cur["user_client_gift"], "_giftId")
			var recvServer, recvClient []deltacomm.Row
			grants := newGiftGrants()
			// Server gifts describe their rewards directly; client gifts resolve
			// MasterReward. Both return the granted rows in this response.
			collectServer := func(g deltacomm.Row) error {
				switch asInt(g["_rewardCategory"]) {
				case rewardCategoryItem:
					id, num := asInt(g["_itemId"]), asInt(g["_itemNum"])
					if id <= 0 || num <= 0 {
						return errors.New("invalid gift item")
					}
					return accumulateReward(grants.items, id, num)
				case rewardCategoryTermStock:
					itemID, num := asInt(g["_itemId"]), asInt(g["_itemNum"])
					if itemID <= 0 || num <= 0 {
						return errors.New("invalid gift term-stock item")
					}
					days := int64(30)
					if s.master != nil {
						days = s.master.TermStockEffectiveDays(itemID)
					}
					grants.termRows = append(grants.termRows, newTermStockRow(itemID, num, now, days))
				case master.RewardCategoryHardCurrency:
					return grants.addQuartz(giftGemAmount(g), gem.Reason{Type: gem.ReasonServerGift, MasterReasonID: asInt(g["_masterReasonId"])})
				default:
					return errors.New("unsupported server gift reward category")
				}
				return nil
			}
			for _, id := range req.ServerGiftIDs {
				if g, ok := serverGifts[id]; ok && !asBool(g["_isReceived"]) {
					if err := collectServer(g); err != nil {
						return deltacomm.Deltas{}, store.GemChange{}, err
					}
					g["_isReceived"], g["_receivedAt"] = true, now
					recvServer = append(recvServer, g)
				}
			}
			for _, id := range req.ClientGiftIDs {
				if g, ok := clientGifts[id]; ok && !asBool(g["_isReceived"]) {
					if err := grants.collectClient(s.master, g, now); err != nil {
						return deltacomm.Deltas{}, store.GemChange{}, err
					}
					g["_isReceived"], g["_receivedAt"] = true, now
					recvClient = append(recvClient, g)
				}
			}
			rows, err := grants.tables(s.master, cur)
			if err != nil {
				return deltacomm.Deltas{}, store.GemChange{}, err
			}
			d := deltacomm.Deltas{PutItems: rows}
			if len(recvServer) > 0 {
				d.PutItems["user_server_gift"] = recvServer
			}
			if len(recvClient) > 0 {
				d.PutItems["user_client_gift"] = recvClient
				if receipts, ok := s.store.(store.GiftSettlementStore); ok {
					ids := make([]int64, 0, len(recvClient))
					for _, gift := range recvClient {
						ids = append(ids, asInt(gift["_giftId"]))
					}
					if err := receipts.RecordClientGiftSettlements(r.Context(), userID, ids); err != nil {
						return deltacomm.Deltas{}, store.GemChange{}, err
					}
				}
			}
			for name, rows := range d.PutItems {
				put[name] = rows
			}
			return d, store.GemChange{Add: grants.quartz, Credits: grants.credits}, nil
		})
	if err != nil {
		s.log.Error("gift/receive", "err", err)
		s.fail(w, r, 1, "gift receive failed")
		return
	}
	s.respond(w, r, s.envelope(map[string]any{
		"tables":            map[string]any{"putItems": put},
		"hashes":            emptyMapAsArray(hashes),
		"pendClientGiftIds": []any{},
		"pendServerGiftIds": []any{},
	}))
}

func giftGemAmount(g deltacomm.Row) int64 {
	if n := asInt(g["_itemNum"]); n > 0 {
		return n
	}
	return asInt(g["_num"])
}

// --- daily/update: stamp profile, grant looping/start-dash login bonuses,
// reset weekday dailies + garden drops, increment login records ---

func (s *Server) handleDailyUpdate(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.playerIDChecked(w, r)
	if !ok {
		return
	}
	now := s.gameNow(r.Context()).Unix()
	put := map[string]any{}
	hashes, err := s.store.MutateUnderLock(r.Context(), userID,
		[]string{"user_profile", "user_life", "user_spirit", "user_login_bonus", "user_server_gift", "user_mission", "user_garden_drop_item", "user_record"},
		func(cur map[string][]deltacomm.Row) (deltacomm.Deltas, error) {
			d := deltacomm.Deltas{PutItems: map[string][]deltacomm.Row{}}
			var profile deltacomm.Row
			if len(cur["user_profile"]) > 0 {
				profile = cur["user_profile"][0]
			}
			if alreadyDailyUpdated(profile, now) {
				// Same JST day: still echo current stamina so the client has a
				// well-formed putItems, but do not grant again.
				if profile != nil {
					d.PutItems["user_profile"] = []deltacomm.Row{profile}
					put["user_profile"] = d.PutItems["user_profile"]
				}
				if rows := cur["user_life"]; len(rows) > 0 {
					d.PutItems["user_life"] = []deltacomm.Row{rows[0]}
					put["user_life"] = d.PutItems["user_life"]
				}
				if rows := cur["user_spirit"]; len(rows) > 0 {
					d.PutItems["user_spirit"] = []deltacomm.Row{rows[0]}
					put["user_spirit"] = d.PutItems["user_spirit"]
				}
				return d, nil
			}

			if profile != nil {
				profile["_lastDailyUpdatedAt"] = now
				for k := range profile {
					if dailyTimestampField(k) {
						profile[k] = now
					}
				}
				d.PutItems["user_profile"] = []deltacomm.Row{profile}
				put["user_profile"] = d.PutItems["user_profile"]
			} else {
				return deltacomm.Deltas{}, errors.New("save has no profile")
			}
			if rows := cur["user_life"]; len(rows) > 0 {
				d.PutItems["user_life"] = []deltacomm.Row{rows[0]}
				put["user_life"] = d.PutItems["user_life"]
			}
			if rows := cur["user_spirit"]; len(rows) > 0 {
				d.PutItems["user_spirit"] = []deltacomm.Row{rows[0]}
				put["user_spirit"] = d.PutItems["user_spirit"]
			}

			registeredAt := int64(0)
			if profile != nil {
				registeredAt = asInt(profile["_registeredAt"])
			}
			existingBonus := indexByInt(cur["user_login_bonus"], "_masterLoginId")
			var bonusRows []deltacomm.Row
			var giftRows []deltacomm.Row
			if s.master != nil {
				for _, bonus := range s.master.LoginBonuses() {
					prev := existingBonus[bonus.ID]
					started := prev != nil
					if !s.master.IsOpened(bonus.ReleaseLabel, now) {
						continue
					}
					if bonus.TimeLimitSec > 0 && registeredAt > 0 && now > registeredAt+bonus.TimeLimitSec && !started {
						continue
					}
					day, lap, ok := nextLoginBonusProgress(prev, bonus)
					if !ok {
						continue
					}
					bonusRows = append(bonusRows, deltacomm.Row{
						"_masterLoginId":   bonus.ID,
						"_lastReceivedLap": lap,
						"_lastReceivedDay": day,
						"_lastReceivedAt":  now,
					})
					gifts, err := loginBonusGifts(s.master, bonus, day, now)
					if err != nil {
						return deltacomm.Deltas{}, err
					}
					giftRows = append(giftRows, gifts...)
				}
			}
			if len(bonusRows) > 0 {
				d.PutItems["user_login_bonus"] = bonusRows
				put["user_login_bonus"] = bonusRows
			}
			if len(giftRows) > 0 {
				d.PutItems["user_server_gift"] = giftRows
				put["user_server_gift"] = giftRows
			}

			// Official new-player day 1 does not emit daily missions; they appear
			// from the second login day onward.
			hadPriorLogin := false
			for _, r := range cur["user_record"] {
				if asInt(r["_type"]) == recordLoginDays && asInt(r["_value"]) > 0 {
					hadPriorLogin = true
					break
				}
			}
			if s.master != nil && hadPriorLogin {
				expireAt := jstNextDailyReset(now)
				var missions []deltacomm.Row
				for _, id := range s.master.DailyMissionsForWeekday(int(jstWeekday(now))) {
					missions = append(missions, deltacomm.Row{
						"_masterMissionId": id,
						"_state":           0,
						"_progress":        0,
						"_expireAt":        expireAt,
						"_isDisplayed":     true,
					})
				}
				if len(missions) > 0 {
					d.PutItems["user_mission"] = missions
					put["user_mission"] = missions
				}
				var garden []deltacomm.Row
				for _, id := range s.master.OpenGardenDropIDs(now) {
					garden = append(garden, deltacomm.Row{"_masterGardenDropItemId": id, "_state": gardenDropReady})
				}
				if len(garden) > 0 {
					d.PutItems["user_garden_drop_item"] = garden
					put["user_garden_drop_item"] = garden
				}
			}

			records := []deltacomm.Row{
				incrementRecord(cur["user_record"], recordLoginDays),
				incrementRecord(cur["user_record"], recordLoginKindA),
				incrementRecord(cur["user_record"], recordLoginKindB),
			}
			d.PutItems["user_record"] = records
			put["user_record"] = records
			return d, nil
		})
	if err != nil {
		s.log.Error("daily/update", "err", err)
		s.fail(w, r, 1, "daily update failed")
		return
	}
	s.respond(w, r, s.envelope(map[string]any{
		"tables":                 map[string]any{"putItems": put},
		"hashes":                 emptyMapAsArray(hashes),
		"triggeredProductLabels": []any{},
	}))
}

var dailyTimestampFields = map[string]bool{
	"_lastDailyUpdatedAt":        true,
	"_lastReceivedLoginBonusAt":  true,
	"_lastGardenDropItemResetAt": true,
	"_lastDailyMissionResetAt":   true,
	"_lastDailyStaminaUpdatedAt": true,
	"_lastDailySpiritUpdatedAt":  true,
	"_lastDailyShopItemResetAt":  true,
}

func dailyTimestampField(k string) bool { return dailyTimestampFields[k] }

// --- row helpers ---

func indexByInt(rows []deltacomm.Row, key string) map[int64]deltacomm.Row {
	out := make(map[int64]deltacomm.Row, len(rows))
	for _, r := range rows {
		out[asInt(r[key])] = r
	}
	return out
}

func asInt(v any) int64 {
	switch t := v.(type) {
	case json.Number:
		n, _ := t.Int64()
		return n
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	default:
		return 0
	}
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

// applyItemGrants merges item-quantity grants (itemID -> added num) into the
// current user_item rows, returning only the changed rows (additive _num/_totalNum).
func applyItemGrants(current []deltacomm.Row, grants map[int64]int64) ([]deltacomm.Row, error) {
	items := indexByInt(current, "_id")
	var changed []deltacomm.Row
	for id, num := range grants {
		if id == 0 || num == 0 {
			continue
		}
		row, existed := items[id]
		if !existed {
			row = deltacomm.Row{"_id": id, "_num": int64(0), "_reservedNum": 0,
				"_isAlreadyPossessed": false, "_totalNum": int64(0), "_isLocked": false}
		}
		if err := addRowReward(row, "_num", num); err != nil {
			return nil, err
		}
		if err := addRowReward(row, "_totalNum", num); err != nil {
			return nil, err
		}
		if existed {
			row["_isAlreadyPossessed"] = true
		}
		items[id] = row
		changed = append(changed, row)
	}
	return changed, nil
}

// applyCurrencyGrants merges currency grants (currencyID -> added num) into the
// current user_currency rows, returning the changed rows (absolute _num totals).
func applyCurrencyGrants(current []deltacomm.Row, grants map[int64]int64) ([]deltacomm.Row, error) {
	cur := indexByInt(current, "_id")
	var changed []deltacomm.Row
	for id, num := range grants {
		if num == 0 {
			continue
		}
		total, err := addReward(asInt(cur[id]["_num"]), num)
		if err != nil {
			return nil, err
		}
		changed = append(changed, deltacomm.Row{"_id": id, "_num": total})
	}
	return changed, nil
}
