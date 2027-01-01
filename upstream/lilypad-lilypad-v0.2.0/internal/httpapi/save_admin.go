package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"lilypad/internal/master"
	"lilypad/internal/store"
)

// 存档管理：rank 与主线通关标志的查询与安全修改。
//
// 修改走"全量快照 → 改行 → ImportTables 整档导入"（ImportTables 是全量
// 替换语义，必须带全部表）。修改前先把完整快照写成面板可恢复的 archive
// 文件（format lilypad-export/1，落入面板备份目录，现有"备份"页可直接
// 整档回滚）。安全约束：
//   - rank 只允许上调（防任务进度/解锁回退）
//   - _clearedMainStoryId 只允许上调（主线解锁单向）
//   - user_latest_story 的 _isClear 只允许置 true（不允许撤销通关）
//   - 全程同一玩家事务：备份、剧情奖励入箱、导入与会话隔离原子提交

// saveBackupDir resolves the panel's backup directory (seraph\backups);
// start-lilypad.ps1 runs lilypad with seraph\lilypad as the working dir.
func (s *Server) saveBackupDir() string {
	return filepath.Join("..", "backups")
}

func (s *Server) saveResolveUser(w http.ResponseWriter, r *http.Request) (int64, bool) {
	uid := int64(0)
	if q := r.URL.Query().Get("userId"); q != "" {
		if v, err := strconv.ParseInt(q, 10, 64); err == nil {
			uid = v
		}
	}
	if uid == 0 {
		if nr, ok := s.store.(userResolver); ok {
			if id, found := nr.NewestUserID(r.Context()); found {
				uid = id
			}
		}
	}
	if uid == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no account found"})
		return 0, false
	}
	return uid, true
}

// handleAdminSaveState GET /api/admin/save/state?userId=
func (s *Server) handleAdminSaveState(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	as, ok := s.store.(store.ArchiveStore)
	if !ok {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "store does not support snapshots"})
		return
	}
	uid, ok := s.saveResolveUser(w, r)
	if !ok {
		return
	}
	snap, err := as.ExportSnapshot(r.Context(), uid)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	profile := map[string]any{}
	if rows := snap.Tables["user_profile"]; len(rows) > 0 {
		profile = rows[0]
	}
	// 语义索引：主线日目（MasterStory，label MCxx_xx）与章节标题（MasterChapter）
	storyIndex := []map[string]any{}
	chapterIndex := []map[string]any{}
	if s.master != nil {
		if f, ok := s.master.File("MasterStory"); ok {
			for _, row := range f.Items {
				lbl, _ := row["label"].(string)
				if !strings.HasPrefix(lbl, "MC") {
					continue
				}
				desc, _ := row["description"].(string)
				storyIndex = append(storyIndex, map[string]any{
					"id":      asInt(row["id"]),
					"label":   lbl,
					"chapter": row["masterChapterLabel"],
					"day":     asInt(row["dayNum"]),
					"desc":    firstLine(desc),
				})
			}
		}
		if f, ok := s.master.File("MasterChapter"); ok {
			for _, row := range f.Items {
				title, _ := row["title"].(string)
				lbl, _ := row["label"].(string)
				chapterIndex = append(chapterIndex, map[string]any{
					"id":       asInt(row["id"]),
					"label":    lbl,
					"title":    title,
					"category": asInt(row["chapterCategory"]), // 0=主线MC 1=活动剧情AC 2=镇压战DC
				})
			}
		}
	}
	memoryStoryIndex := []map[string]any{}
	if s.master != nil {
		if f, ok := s.master.File("MasterMemoryStory"); ok {
			for _, row := range f.Items {
				nm, _ := row["name"].(string)
				cl, _ := row["characterLabel"].(string)
				lbl, _ := row["label"].(string)
				memoryStoryIndex = append(memoryStoryIndex, map[string]any{
					"id":        asInt(row["id"]),
					"label":     lbl,
					"character": cl,
					"name":      nm,
				})
			}
		}
	}
	// 徽章达成度：MasterTitleBadgeGroup 语义 + 每分组 已获得/总数
	badgeGroups := []map[string]any{}
	if s.master != nil {
		acq := map[int64]bool{}
		for _, row := range snap.Tables["user_title_badge"] {
			acq[asInt(row["_masterTitleBadgeId"])] = true
		}
		type gMeta struct{ character, desc string }
		gm := map[string]gMeta{}
		if f, ok := s.master.File("MasterTitleBadgeGroup"); ok {
			for _, row := range f.Items {
				lbl, _ := row["label"].(string)
				cl, _ := row["characterLabel"].(string)
				ds, _ := row["description"].(string)
				gm[lbl] = gMeta{character: cl, desc: ds}
			}
		}
		totals := map[string]int{}
		acqByGroup := map[string]int{}
		if f, ok := s.master.File("MasterTitleBadge"); ok {
			for _, row := range f.Items {
				gl, _ := row["groupLabel"].(string)
				if gl == "" {
					continue
				}
				totals[gl]++
				if acq[asInt(row["id"])] {
					acqByGroup[gl]++
				}
			}
		}
		for gl, total := range totals {
			meta := gm[gl]
			badgeGroups = append(badgeGroups, map[string]any{
				"label": gl, "character": meta.character, "description": meta.desc,
				"total": total, "acquired": acqByGroup[gl],
			})
		}
		sort.Slice(badgeGroups, func(i, j int) bool {
			return badgeGroups[i]["label"].(string) < badgeGroups[j]["label"].(string)
		})
	}
	revision, err := adminEditorRevision(uid, snap)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "could not encode save revision"})
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"userId":             uid,
		"editorRevision":     revision,
		"rank":               profile["_rank"],
		"clearedMainStoryId": profile["_clearedMainStoryId"],
		"userName":           profile["_userName"],
		"latestStory":        snap.Tables["user_latest_story"],
		"userStory":          snap.Tables["user_story"],
		"sixSense":           snap.Tables["user_six_sense"],
		"memoryStory":        snap.Tables["user_memory_story"],
		"memoryStoryIndex":   memoryStoryIndex,
		"titleBadge":         snap.Tables["user_title_badge"],
		"badgeGroups":        badgeGroups,
		"storyIndex":         storyIndex,
		"chapterIndex":       chapterIndex,
	})
}

type saveMemoryReq struct {
	ID       int64 `json:"id"`
	Acquired bool  `json:"acquired"`
}

type saveChapterReq struct {
	Chapter float64 `json:"chapter"`
	IsClear bool    `json:"isClear"`
}

var errAdminSaveRejected = errors.New("admin save edit rejected")

// handleAdminSaveModify POST /api/admin/save/modify
// {userId?, rank?, clearedMainStoryId?, chapters?:[{"chapter":N,"isClear":true}]}
func (s *Server) handleAdminSaveModify(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	as, ok := s.store.(store.ArchiveStore)
	if !ok {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "store does not support snapshots"})
		return
	}
	uid, ok := s.saveResolveUser(w, r)
	if !ok {
		return
	}
	ps, ok := s.store.(store.PlayerTransactionStore)
	if !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "store does not support atomic save edits"})
		return
	}
	if _, ok := s.store.(store.AdminClientGiftStore); !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "store does not support story rewards"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	buffer := &responseBuffer{header: make(http.Header)}
	err := ps.RunPlayerTransaction(ctx, uid, func(ctx context.Context) error {
		s.modifyAdminSave(buffer, r.WithContext(ctx), uid, as)
		if buffer.status >= http.StatusBadRequest {
			return errAdminSaveRejected
		}
		return nil
	})
	if err != nil && !errors.Is(err, errAdminSaveRejected) {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "save transaction: " + err.Error()})
		return
	}
	for key, values := range buffer.Header() {
		w.Header()[key] = values
	}
	w.WriteHeader(buffer.status)
	_, _ = w.Write(buffer.body.Bytes())
}

func (s *Server) modifyAdminSave(w http.ResponseWriter, r *http.Request, uid int64, as store.ArchiveStore) {
	var p struct {
		Revision           string `json:"revision"`
		Rank               *int64 `json:"rank"`
		ClearedMainStoryID *int64 `json:"clearedMainStoryId"`
		// StoryID: 同步日流程推进位置（user_story._masterStoryId），
		// 并保证 clearedMainStoryId 不低于它 —— 真正移动剧情进度。
		StoryID *int64 `json:"storyId"`
		// SixSense: 六维数据（user_six_sense），键为 _activity*/_novel* 白名单。
		SixSense map[string]int64 `json:"sixSense"`
		// MemoryStories: 交流剧情（user_memory_story），置 _acquired=true。
		MemoryStories []saveMemoryReq `json:"memoryStories"`
		// 一键全完成：全部交流剧情已获得 + 全任务通关数≥1（主线内交流）+
		// 全角色噪声等级拉满（NoiseLevel/QuestClearCount 前置条件满足）。
		MemoryAll bool `json:"memoryAll"`
		QuestsAll bool `json:"questsAll"`
		NoiseAll  bool `json:"noiseAll"`
		// TieAll: 全角色羁绊等级拉满 —— 每角色上限取其能力树
		// openConditionList 里 TieLevel(角色)>=N 的最大 N（各角色不同）。
		TieAll bool `json:"tieAll"`
		// GalleryAll: 画廊 CG 全收集 —— 为 MasterGalleryPhoto 全量补
		// user_gallery_photo 行（_readState=1）。
		GalleryAll bool `json:"galleryAll"`
		// HardModeBadgesAll: 异时层通关徽章全部完成 —— 补齐
		// groupLabel 为 TitleBadge.<角色>.HardMode.<敌体> 的 user_title_badge 行。
		HardModeBadgesAll bool `json:"hardModeBadgesAll"`
		// SyncBadgeExp: 按徽章库存重算各角色 _titleBadgeExp（仅上调）。
		SyncBadgeExp bool `json:"syncBadgeExp"`
		// MasterlyCounterAll: 大师技能的计数类条件任务置为已领取。
		MasterlyCounterAll        bool                     `json:"masterlyCounterAll"`
		Chapters                  []saveChapterReq         `json:"chapters"`
		StoryRewardRepairs        saveStoryRepairs         `json:"storyRewardRepairs"`
		StoryRewardReceiptRepairs []saveStoryReceiptRepair `json:"storyRewardReceiptRepairs"`
		MainStoryRewardRepairs    []int64                  `json:"mainStoryRewardRepairs"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&p); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON: " + err.Error()})
		return
	}
	if p.Rank == nil && p.ClearedMainStoryID == nil && p.StoryID == nil && len(p.Chapters) == 0 && len(p.SixSense) == 0 && len(p.MemoryStories) == 0 && !p.MemoryAll && !p.QuestsAll && !p.NoiseAll && !p.TieAll && !p.GalleryAll && !p.HardModeBadgesAll && !p.SyncBadgeExp && !p.MasterlyCounterAll && p.StoryRewardRepairs.empty() && len(p.StoryRewardReceiptRepairs) == 0 && len(p.MainStoryRewardRepairs) == 0 {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "nothing to modify"})
		return
	}
	if p.MemoryAll || len(p.MemoryStories) > 0 || len(p.StoryRewardRepairs.MemoryStoryIDs) > 0 {
		if err := requireStoryMaster(s.master, "MasterMemoryStory"); err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}
	if p.QuestsAll || len(p.StoryRewardRepairs.QuestIDs) > 0 {
		if err := requireStoryMaster(s.master, "MasterQuest"); err != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
	}

	// 1) 全量快照（修改数据源 + 备份数据源同源）
	snap, err := as.ExportSnapshot(r.Context(), uid)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "export: " + err.Error()})
		return
	}
	if len(snap.Tables) == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "account has no save"})
		return
	}
	if p.Revision != "" {
		revision, err := adminEditorRevision(uid, snap)
		if err != nil || !adminRevisionPattern.MatchString(p.Revision) || revision != p.Revision {
			writeAdminJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "save changed since it was loaded; reload before modifying"})
			return
		}
	}
	beforeStories := completedAdminStories(snap.Tables)

	// 2) 修改前备份：完整快照写成面板可恢复的 archive 文件
	backup := map[string]any{
		"format":     "lilypad-export/1",
		"exportedAt": time.Now().Unix(),
		"account":    map[string]any{"userId": uid},
		"tables":     snap.Tables,
		"hashes":     snap.Hashes,
		"extras": map[string]any{"paymentBalance": map[string]any{
			"balance_free_gem":   strconv.FormatInt(snap.Balance.Free, 10),
			"balance_charge_gem": strconv.FormatInt(snap.Balance.Paid, 10),
			"balance_total_gem":  strconv.FormatInt(snap.Balance.Total(), 10),
		}},
	}
	backupRaw, err := json.Marshal(backup)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "backup marshal: " + err.Error()})
		return
	}
	dir := s.saveBackupDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "backup mkdir: " + err.Error()})
		return
	}
	backupFile, err := os.CreateTemp(dir, fmt.Sprintf("archive-%d-%s-*-saveedit.json", uid, time.Now().Format("20060102-150405")))
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "backup create: " + err.Error()})
		return
	}
	backupName := filepath.Base(backupFile.Name())
	_, writeErr := backupFile.Write(backupRaw)
	if writeErr == nil {
		writeErr = backupFile.Sync()
	}
	closeErr := backupFile.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "backup write: " + err.Error()})
		return
	}

	// 3) 应用修改（只升不降 / 章节只置 true）
	applied := []string{}
	profRows := snap.Tables["user_profile"]
	if len(profRows) == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "user_profile missing"})
		return
	}
	prof := profRows[0]
	if p.Rank != nil {
		cur := asInt(prof["_rank"])
		if *p.Rank < cur {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
				"error": fmt.Sprintf("rank 只允许上调（当前 %d）", cur)})
			return
		}
		prof["_rank"] = *p.Rank
		applied = append(applied, fmt.Sprintf("rank %d→%d", cur, *p.Rank))
	}
	if p.ClearedMainStoryID != nil {
		cur := asInt(prof["_clearedMainStoryId"])
		if *p.ClearedMainStoryID < cur {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
				"error": fmt.Sprintf("主线通关标志只允许上调（当前 %d）", cur)})
			return
		}
		prof["_clearedMainStoryId"] = *p.ClearedMainStoryID
		applied = append(applied, fmt.Sprintf("clearedMainStoryId %d→%d", cur, *p.ClearedMainStoryID))
	}
	// v2：storyId 同步 —— 把日流程推进位置设为所选话数，并保证
	// clearedMainStoryId 不低于它（MasterStory 校验话数存在）。
	if p.StoryID != nil {
		found := false
		if s.master != nil {
			if f, ok := s.master.File("MasterStory"); ok {
				for _, row := range f.Items {
					if asInt(row["id"]) == *p.StoryID {
						found = true
						break
					}
				}
			}
		}
		if !found {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
				"error": fmt.Sprintf("话数 %d 不在 MasterStory 中", *p.StoryID)})
			return
		}
		// 剧情当前位置：user_latest_story 的 chapter-0 行 _story 才是游戏
		// 展示的进度（旧行 _story=15000202 即"第二章day2"），一并同步。
		if lsRows := snap.Tables["user_latest_story"]; len(lsRows) > 0 {
			for _, row := range lsRows {
				if asInt(row["_chapter"]) == 0 {
					curStory := asInt(row["_story"])
					row["_story"] = *p.StoryID
					applied = append(applied, fmt.Sprintf("剧情位置(chapter0) %d→%d", curStory, *p.StoryID))
					break
				}
			}
		}
		if rows := snap.Tables["user_story"]; len(rows) > 0 {
			cur := asInt(rows[0]["_masterStoryId"])
			rows[0]["_masterStoryId"] = *p.StoryID
			applied = append(applied, fmt.Sprintf("剧情推进位置 %d→%d", cur, *p.StoryID))
		}
		if prof["_clearedMainStoryId"] == nil || asInt(prof["_clearedMainStoryId"]) < *p.StoryID {
			cur := asInt(prof["_clearedMainStoryId"])
			prof["_clearedMainStoryId"] = *p.StoryID
			applied = append(applied, fmt.Sprintf("clearedMainStoryId %d→%d", cur, *p.StoryID))
		}
	}
	if len(p.Chapters) > 0 {
		rows := snap.Tables["user_latest_story"]
		byChapter := map[int64]map[string]any{}
		for _, row := range rows {
			byChapter[asInt(row["_chapter"])] = row
		}
		for _, ch := range p.Chapters {
			row, found := byChapter[int64(ch.Chapter)]
			if !found {
				writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
					"error": fmt.Sprintf("章节 %.0f 不在存档中", ch.Chapter)})
				return
			}
			if !ch.IsClear {
				writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
					"error": "章节通关标志只允许置 true（不允许撤销）"})
				return
			}
			if done, _ := row["_isClear"].(bool); !done {
				row["_isClear"] = true
				applied = append(applied, fmt.Sprintf("章节 %.0f 已通关", ch.Chapter))
			}
			// 取证实证：话数级 isClear 按行内 _story 指针判定（>= 话数 id），
			// 只置 _isClear 不够 —— 必须把 _story 推进到章节最后话数。
			if last := chapterLastStoryId(s.master, int64(ch.Chapter)); last > 0 && asInt(row["_story"]) < last {
				applied = append(applied, fmt.Sprintf("章节 %.0f 剧情指针 →%d", ch.Chapter, last))
				row["_story"] = last
			}
		}
		// 自愈：已通关但指针落后的历史行（AC/DC）一并同步
		for _, row := range rows {
			if done, _ := row["_isClear"].(bool); !done {
				continue
			}
			cid := asInt(row["_chapter"])
			if cid == 0 {
				continue // 主线 chapter-0 行由 storyId 流程管理
			}
			if last := chapterLastStoryId(s.master, cid); last > 0 && asInt(row["_story"]) < last {
				row["_story"] = last
				applied = append(applied, fmt.Sprintf("自愈章节 %d 剧情指针 →%d", cid, last))
			}
		}
	}
	// 六维数据：user_six_sense 单对象表，白名单键，仅允许 0..999
	if len(p.SixSense) > 0 {
		var allowed = map[string]bool{
			"_activityCharisma": true, "_activityCrazy": true, "_activityHeart": true,
			"_activityKind": true, "_activityMental": true, "_activityNatural": true,
			"_novelCharisma": true, "_novelCrazy": true, "_novelHeart": true,
			"_novelKind": true, "_novelMental": true, "_novelNatural": true,
		}
		rows := snap.Tables["user_six_sense"]
		if len(rows) == 0 {
			writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "user_six_sense missing"})
			return
		}
		for k, v := range p.SixSense {
			if !allowed[k] {
				writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "未知六维键: " + k})
				return
			}
			if v < 0 || v > 999 {
				writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "六维值超出范围 0..999: " + k})
				return
			}
			cur := asInt(rows[0][k])
			if cur != v {
				rows[0][k] = v
				applied = append(applied, fmt.Sprintf("六维 %s %d→%d", strings.TrimPrefix(k, "_"), cur, v))
			}
		}
	}
	// 交流剧情：user_memory_story 行（_masterMemoryStoryId + _acquired），
	// 仅允许置 true（不允许撤销）；master 校验 id 存在并给出语义名称。
	if len(p.MemoryStories) > 0 {
		type memMeta struct{ name, character string }
		meta := map[int64]memMeta{}
		if s.master != nil {
			if f, ok := s.master.File("MasterMemoryStory"); ok {
				for _, row := range f.Items {
					id := asInt(row["id"])
					nm, _ := row["name"].(string)
					cl, _ := row["characterLabel"].(string)
					meta[id] = memMeta{name: nm, character: cl}
				}
			}
		}
		rows := snap.Tables["user_memory_story"]
		idx := map[int64]map[string]any{}
		for _, row := range rows {
			idx[asInt(row["_masterMemoryStoryId"])] = row
		}
		for _, m := range p.MemoryStories {
			if !m.Acquired {
				writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
					"error": "交流剧情只允许标记为已获得（不允许撤销）"})
				return
			}
			mm, known := meta[m.ID]
			if !known {
				writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false,
					"error": fmt.Sprintf("MemoryStory %d 不在 MasterMemoryStory 中", m.ID)})
				return
			}
			if row, ok := idx[m.ID]; ok {
				if done, _ := row["_acquired"].(bool); !done {
					row["_acquired"] = true
					applied = append(applied, fmt.Sprintf("交流剧情 %s(%s) 已获得", mm.name, mm.character))
				}
				continue
			}
			nrow := map[string]any{"_masterMemoryStoryId": m.ID, "_acquired": true}
			rows = append(rows, nrow)
			idx[m.ID] = nrow
			applied = append(applied, fmt.Sprintf("交流剧情 %s(%s) 已获得(新增行)", mm.name, mm.character))
		}
		snap.Tables["user_memory_story"] = rows
	}
	// 一键全完成：交流剧情全量已获得
	if p.MemoryAll {
		rows := snap.Tables["user_memory_story"]
		idx := map[int64]map[string]any{}
		for _, row := range rows {
			idx[asInt(row["_masterMemoryStoryId"])] = row
		}
		added := 0
		if s.master != nil {
			if f, ok := s.master.File("MasterMemoryStory"); ok {
				for _, row := range f.Items {
					id := asInt(row["id"])
					if r, ok2 := idx[id]; ok2 {
						if done, _ := r["_acquired"].(bool); !done {
							r["_acquired"] = true
							added++
						}
						continue
					}
					nrow := map[string]any{"_masterMemoryStoryId": id, "_acquired": true}
					rows = append(rows, nrow)
					idx[id] = nrow
					added++
				}
			}
		}
		if added > 0 {
			snap.Tables["user_memory_story"] = rows
			applied = append(applied, fmt.Sprintf("交流剧情全部已获得（新增/补齐 %d 条）", added))
		}
	}
	// 一键全完成：全任务通关数 ≥1（满足 QuestClearCount 前置；含主线内交流任务）
	if p.QuestsAll {
		rows := snap.Tables["user_quest"]
		idx := map[int64]map[string]any{}
		for _, row := range rows {
			idx[asInt(row["_masterQuestId"])] = row
		}
		added := 0
		if s.master != nil {
			if f, ok := s.master.File("MasterQuest"); ok {
				for _, row := range f.Items {
					id := asInt(row["id"])
					if r, ok2 := idx[id]; ok2 {
						if asInt(r["_clearCount"]) < 1 {
							r["_clearCount"] = 1
							added++
						}
						continue
					}
					nrow := map[string]any{"_masterQuestId": id, "_clearCount": 1}
					rows = append(rows, nrow)
					idx[id] = nrow
					added++
				}
			}
		}
		if added > 0 {
			snap.Tables["user_quest"] = rows
			applied = append(applied, fmt.Sprintf("任务通关数补齐（新增/补齐 %d 条）", added))
		}
	}
	// 一键全完成：全角色噪声等级拉满（满足 NoiseLevel 前置）
	if p.NoiseAll {
		rows := snap.Tables["user_noise_character"]
		idx := map[string]map[string]any{}
		for _, row := range rows {
			if lbl, _ := row["_characterLabel"].(string); lbl != "" {
				idx[lbl] = row
			}
		}
		maxLvl := map[string]int64{}
		if s.master != nil {
			if f, ok := s.master.File("MasterNoiseCharacter"); ok {
				for _, row := range f.Items {
					lbl, _ := row["characterLabel"].(string)
					lvl := asInt(row["noiseLevel"])
					if lbl != "" && lvl > maxLvl[lbl] {
						maxLvl[lbl] = lvl
					}
				}
			}
		}
		added := 0
		for lbl, lvl := range maxLvl {
			if lvl <= 0 {
				continue
			}
			if r, ok := idx[lbl]; ok {
				if asInt(r["_level"]) < lvl {
					r["_level"] = lvl
					added++
				}
				continue
			}
			nrow := map[string]any{"_characterLabel": lbl, "_level": lvl}
			rows = append(rows, nrow)
			idx[lbl] = nrow
			added++
		}
		if added > 0 {
			snap.Tables["user_noise_character"] = rows
			applied = append(applied, fmt.Sprintf("噪声等级拉满（新增/补齐 %d 条）", added))
		}
	}
	// 一键全完成：全角色羁绊等级拉满（上限=该角色能力树最高 TieLevel 条件）
	if p.TieAll {
		caps := map[string]int64{}
		if s.master != nil {
			if f, ok := s.master.File("MasterAbilityTreePart"); ok {
				re := regexp.MustCompile(`TieLevel\((\w+)\)\s*>=\s*(\d+)`)
				for _, row := range f.Items {
					oc := row["openConditionList"]
					list, ok2 := oc.([]any)
					if !ok2 {
						continue
					}
					for _, cond := range list {
						s, _ := cond.(string)
						if s == "" {
							continue
						}
						if m := re.FindStringSubmatch(s); m != nil {
							lbl := m[1]
							v, _ := strconv.ParseInt(m[2], 10, 64)
							if v > caps[lbl] {
								caps[lbl] = v
							}
						}
					}
				}
			}
		}
		idToLabel := map[int64]string{}
		if s.master != nil {
			if f, ok := s.master.File("MasterCharacter"); ok {
				for _, row := range f.Items {
					id := asInt(row["id"])
					lbl, _ := row["label"].(string)
					if id > 0 && lbl != "" {
						idToLabel[id] = lbl
					}
				}
			}
		}
		rows := snap.Tables["user_character"]
		updated := 0
		for _, row := range rows {
			lbl := idToLabel[asInt(row["_masterCharacterId"])]
			cap := caps[lbl]
			if lbl == "" || cap <= 0 {
				continue // 无羁绊门槛数据的角色不动
			}
			if asInt(row["_tieLevel"]) < cap {
				row["_tieLevel"] = cap
				updated++
			}
		}
		if updated > 0 {
			snap.Tables["user_character"] = rows
			applied = append(applied, fmt.Sprintf("羁绊等级拉满（按角色上限更新 %d 个）", updated))
		}
	}
	// 一键全完成：画廊 CG 全收集
	if p.GalleryAll {
		rows := snap.Tables["user_gallery_photo"]
		idx := map[int64]map[string]any{}
		for _, row := range rows {
			idx[asInt(row["_galleryPhotoMasterId"])] = row
		}
		added := 0
		if s.master != nil {
			if f, ok := s.master.File("MasterGalleryPhoto"); ok {
				for _, row := range f.Items {
					id := asInt(row["id"])
					if id <= 0 {
						continue
					}
					if r, ok2 := idx[id]; ok2 {
						if asInt(r["_readState"]) < 1 {
							r["_readState"] = 1
							added++
						}
						continue
					}
					nrow := map[string]any{
						"_galleryPhotoMasterId": id,
						"_homeSettingOffsetX":   int64(0),
						"_homeSettingOffsetY":   int64(0),
						"_homeSettingScale":     int64(0),
						"_isExchanged":          false,
						"_isGallaryPlay":        false,
						"_isNew":                false,
						"_readState":            1,
					}
					rows = append(rows, nrow)
					idx[id] = nrow
					added++
				}
			}
		}
		if added > 0 {
			snap.Tables["user_gallery_photo"] = rows
			applied = append(applied, fmt.Sprintf("画廊 CG 全收集（新增/补齐 %d 张）", added))
		}
	}

	// 一键全完成：异时层通关徽章（TitleBadge.<角色>.HardMode.<敌体>）
	if p.HardModeBadgesAll {
		rows := snap.Tables["user_title_badge"]
		idx := map[int64]bool{}
		for _, row := range rows {
			idx[asInt(row["_masterTitleBadgeId"])] = true
		}
		added := 0
		if s.master != nil {
			if f, ok := s.master.File("MasterTitleBadge"); ok {
				for _, row := range f.Items {
					gl, _ := row["groupLabel"].(string)
					if !strings.Contains(gl, ".HardMode.") {
						continue
					}
					id := asInt(row["id"])
					if id <= 0 || idx[id] {
						continue
					}
					nrow := map[string]any{"_masterTitleBadgeId": id, "_isDisplayed": true}
					rows = append(rows, nrow)
					idx[id] = true
					added++
				}
			}
		}
		if added > 0 {
			snap.Tables["user_title_badge"] = rows
			applied = append(applied, fmt.Sprintf("异时层通关徽章全完成（新增 %d 枚）", added))
		}
	}

	// 经验同步：按徽章库存重算各角色 _titleBadgeExp（仅上调）。
	// 链：徽章.missionLabel → MasterMission.masterRewardGroupLabel →
	// MasterReward category16（masterLabel=角色, num=经验）。
	// 客户端经 MasterTitleBadgeRank 阈值推导段位与能力效果。
	if p.SyncBadgeExp {
		if s.master != nil {
			badgeMission := map[int64]string{}
			if f, ok := s.master.File("MasterTitleBadge"); ok {
				for _, row := range f.Items {
					id := asInt(row["id"])
					ml, _ := row["missionLabel"].(string)
					if id > 0 && ml != "" {
						badgeMission[id] = ml
					}
				}
			}
			missionGroup := map[string]string{}
			if f, ok := s.master.File("MasterMission"); ok {
				for _, row := range f.Items {
					lbl, _ := row["label"].(string)
					g, _ := row["masterRewardGroupLabel"].(string)
					if lbl != "" && g != "" {
						missionGroup[lbl] = g
					}
				}
			}
			groupExp := map[string]map[string]int64{}
			if f, ok := s.master.File("MasterReward"); ok {
				for _, row := range f.Items {
					if asInt(row["category"]) != 16 {
						continue
					}
					g, _ := row["groupLabel"].(string)
					ml, _ := row["masterLabel"].(string)
					num := asInt(row["num"])
					if g == "" || ml == "" || num <= 0 {
						continue
					}
					if groupExp[g] == nil {
						groupExp[g] = map[string]int64{}
					}
					groupExp[g][ml] += num
				}
			}
			charRow := map[string]map[string]any{}
			charLabelOf := map[int64]string{}
			if f, ok := s.master.File("MasterCharacter"); ok {
				for _, row := range f.Items {
					id := asInt(row["id"])
					lbl, _ := row["label"].(string)
					if id > 0 && lbl != "" {
						charLabelOf[id] = lbl
					}
				}
			}
			for _, row := range snap.Tables["user_character"] {
				if lbl := charLabelOf[asInt(row["_masterCharacterId"])]; lbl != "" {
					charRow[lbl] = row
				}
			}
			charGain := map[string]int64{}
			for _, row := range snap.Tables["user_title_badge"] {
				id := asInt(row["_masterTitleBadgeId"])
				ml := badgeMission[id]
				if ml == "" {
					continue
				}
				g := missionGroup[ml]
				if g == "" {
					continue
				}
				if per := groupExp[g]; per != nil {
					for ch, e := range per {
						charGain[ch] += e
					}
				}
			}
			updated := 0
			for ch, gain := range charGain {
				row := charRow[ch]
				if row == nil {
					continue
				}
				cur := asInt(row["_titleBadgeExp"])
				if gain > cur {
					row["_titleBadgeExp"] = gain
					updated++
				}
			}
			if updated > 0 {
				applied = append(applied, fmt.Sprintf("徽章经验重算（更新 %d 个角色）", updated))
			}
		}
	}

	// 一键全完成：大师技能的计数类条件（使用x次技能/组队x次类）
	// 任务置为已领取（_state=3；rpc.go 实证的权威完成态）。
	// 计数类 missionType：106 组队戰鬥 / 107 回復技能 / 109 竞技场组队 /
	// 114 EX技能 / 128 技能 / 135 SP技能 / 117 break态戰鬥。
	if p.MasterlyCounterAll {
		if s.master != nil {
			rows := snap.Tables["user_mission"]
			idx := map[int64]map[string]any{}
			for _, row := range rows {
				idx[asInt(row["_masterMissionId"])] = row
			}
			added := 0
			if f, ok := s.master.File("MasterMission"); ok {
				for _, row := range f.Items {
					lbl, _ := row["label"].(string)
					if !strings.HasPrefix(lbl, "mission.MasterlySkill.") {
						continue
					}
					mt := asInt(row["missionType"])
					counterType := mt == 106 || mt == 107 || mt == 109 || mt == 114 || mt == 128 || mt == 135 || mt == 117
					if !counterType {
						continue
					}
					id := asInt(row["id"])
					progress := asInt(row["conditionValue"])
					if r, ok2 := idx[id]; ok2 {
						if asInt(r["_state"]) == 3 {
							continue
						}
						r["_state"] = 3
						if progress > 0 {
							r["_progress"] = progress
						}
						added++
						continue
					}
					nrow := map[string]any{
						"_masterMissionId": id,
						"_state":           3,
						"_progress":        progress,
						"_expireAt":        int64(0),
						"_isDisplayed":     true,
					}
					rows = append(rows, nrow)
					idx[id] = nrow
					added++
				}
			}
			if added > 0 {
				snap.Tables["user_mission"] = rows
				applied = append(applied, fmt.Sprintf("大师技能计数条件完成（%d 个任务置为已领取）", added))
			}
		}
	}

	gifts, err := s.adminStoryGifts(beforeStories, snap.Tables, p.StoryRewardRepairs)
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "story rewards: " + err.Error()})
		return
	}
	queued, err := s.store.(store.AdminClientGiftStore).MintAdminClientGifts(r.Context(), uid, storyGiftLifetime, gifts)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "story gift issuance: " + err.Error()})
		return
	}
	if queued > 0 {
		giftTables, err := s.store.GetTables(r.Context(), uid, []string{"user_client_gift"})
		if err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "story gift snapshot: " + err.Error()})
			return
		}
		snap.Tables["user_client_gift"] = giftTables["user_client_gift"]
		applied = append(applied, fmt.Sprintf("剧情奖励送入礼物箱（%d 项，需在游戏领取）", queued))
	}

	repaired, err := s.repairAdminStoryReceipts(r.Context(), uid, snap.Tables, p.StoryRewardReceiptRepairs)
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "story gift receipt repair: " + err.Error()})
		return
	}
	if repaired > 0 {
		applied = append(applied, fmt.Sprintf("已领取剧情奖励修复（补齐 %d 项）", repaired))
	}
	mainRepaired, mainMissions, err := s.repairAdminMainStoryRewards(r.Context(), uid, snap.Tables, p.MainStoryRewardRepairs)
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "main-story reward repair: " + err.Error()})
		return
	}
	if mainRepaired > 0 {
		applied = append(applied, fmt.Sprintf("主线必给奖励修复（补齐 %d 项，开放 %d 个任务）", mainRepaired, mainMissions))
	}

	// 4) 整档导入（ImportTables 全量替换语义，事务内持玩家锁；
	// 导入会吊销会话，客户端需重新登录同步）
	if len(applied) > 0 {
		if err := s.store.ImportTables(r.Context(), uid, snap.Tables); err != nil {
			writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "import: " + err.Error()})
			return
		}
	}
	sort.Strings(applied)
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok":                        true,
		"userId":                    uid,
		"backup":                    backupName,
		"applied":                   applied,
		"storyRewardGifts":          queued,
		"storyRewardReceiptRepairs": repaired,
		"mainStoryRewardRepairs":    mainRepaired,
		"mainStoryMissionsOpened":   mainMissions,
	})
}

// firstLine returns the first line of a multi-line description.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// chapterLastStoryId resolves the chapter's final story piece id:
// MasterChapter id -> label (e.g. AC01), then the max MasterStory id whose
// label starts with "<label>_" (e.g. AC01_01..AC01_02). Returns 0 when unknown.
func chapterLastStoryId(md *master.Data, chapterID int64) int64 {
	if md == nil || chapterID <= 0 {
		return 0
	}
	var chLabel string
	if f, ok := md.File("MasterChapter"); ok {
		for _, row := range f.Items {
			if asInt(row["id"]) == chapterID {
				chLabel, _ = row["label"].(string)
				break
			}
		}
	}
	if chLabel == "" {
		return 0
	}
	prefix := chLabel + "_"
	last := int64(0)
	if f, ok := md.File("MasterStory"); ok {
		for _, row := range f.Items {
			lbl, _ := row["label"].(string)
			if strings.HasPrefix(lbl, prefix) {
				if id := asInt(row["id"]); id > last {
					last = id
				}
			}
		}
	}
	return last
}
