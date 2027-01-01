package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"lilypad/internal/master"
)

// evStr extracts a string field from a master row.
func evStr(v any) string {
	s, _ := v.(string)
	return s
}

// adminEventRow is one schedule-overview entry of the admin event surface.
type adminEventRow struct {
	ID            int64                    `json:"id"`
	Kind          string                   `json:"kind"` // side|score|pickup|conquest
	Label         string                   `json:"label"`
	Name          string                   `json:"name"`
	EventType     int64                    `json:"eventType,omitempty"`
	EventCategory int64                    `json:"eventCategory,omitempty"`
	ReleaseLabel  string                   `json:"releaseLabel"`
	EventPeriod   string                   `json:"eventPeriod,omitempty"`
	Challenge     string                   `json:"challenge,omitempty"`
	Related       string                   `json:"related,omitempty"`
	Priority      int64                    `json:"priority,omitempty"`
	Window        master.ReleaseWindowInfo `json:"window"`
	Open          bool                     `json:"open"`
	// Override is the event-label-keyed admin schedule override; nil = auto.
	Override *master.EventOverride `json:"override,omitempty"`
	// EffectiveOpen is the open verdict after the override layer.
	EffectiveOpen bool `json:"effectiveOpen"`
	// ExtraReleaseLabels: release labels of the own score attack sub-items
	// sub-items (battles/rules/rewards/missions) to force-open along.
	ExtraReleaseLabels []string `json:"extraReleaseLabels,omitempty"`
}

// handleAdminEvents serves the schedule overview of every master-driven game
// event: story side events, score attacks, pickups and conquest, each with its
// MasterRelease window and the server's current open/closed verdict. Read-only
// — this is the panel's scheduling overview, not a control surface.
// GET /api/admin/events
func (s *Server) handleAdminEvents(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	if s.master == nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "master data not loaded"})
		return
	}
	now := s.gameNow(r.Context()).Unix()
	rows := make([]adminEventRow, 0, 256)

	add := func(kind, label, name, releaseLabel, eventPeriod, challenge, related string, eventType, eventCategory, priority, id int64) {
		if releaseLabel == "" {
			releaseLabel = eventPeriod
		}
		rows = append(rows, adminEventRow{
			ID: id, Kind: kind, Label: label, Name: name,
			EventType: eventType, EventCategory: eventCategory,
			ReleaseLabel: releaseLabel, EventPeriod: eventPeriod,
			Challenge: challenge, Related: related, Priority: priority,
			Window:        s.master.ReleaseWindow(releaseLabel),
			Open:          s.master.IsOpened(releaseLabel, now),
			Override:      s.master.EventOverrideFor(label),
			EffectiveOpen: s.master.EventEffectiveOpen(label, releaseLabel, now),
		})
	}

	if f, ok := s.master.File("MasterSideEvent"); ok {
		for _, row := range f.Items {
			add("side", evStr(row["label"]), evStr(row["name"]),
				evStr(row["releaseLabel"]), evStr(row["eventPeriod"]),
				evStr(row["challengeConditionText"]),
				evStr(row["requiredStoryLabel"]),
				asInt(row["eventType"]), asInt(row["eventCategory"]),
				asInt(row["priority"]), asInt(row["id"]))
		}
	}
	if f, ok := s.master.File("MasterScoreAttackEvent"); ok {
		for _, row := range f.Items {
			add("score", evStr(row["label"]), evStr(row["name"]),
				evStr(row["releaseLabel"]), evStr(row["eventPeriod"]),
				"", evStr(row["sideEventLabel"]), 0, 0, 0, asInt(row["id"]))
		}
	}
	if f, ok := s.master.File("MasterEventPickUp"); ok {
		for _, row := range f.Items {
			add("pickup", evStr(row["label"]), evStr(row["targetEventLabel"]),
				evStr(row["releaseLabel"]), evStr(row["clearBonusPeriod"]),
				"", evStr(row["targetEventLabel"]), 0, 0, 0, asInt(row["id"]))
		}
	}
	if f, ok := s.master.File("MasterDimension"); ok {
		for _, row := range f.Items {
			add("dimension", evStr(row["label"]), evStr(row["label"]),
				evStr(row["releaseLabel"]), "",
				"", "", 0, 0, 0, asInt(row["id"]))
		}
	}
	if f, ok := s.master.File("MasterStoryHardModeExSchedule"); ok {
		for _, row := range f.Items {
			add("hardmodeex", evStr(row["label"]), evStr(row["contentLabel"]),
				evStr(row["releaseLabel"]), "",
				"", "", 0, 0, 0, asInt(row["id"]))
		}
	}
	if f, ok := s.master.File("MasterWaveBattle"); ok {
		for _, row := range f.Items {
			add("wave", evStr(row["label"]), evStr(row["name"]),
				evStr(row["releaseLabel"]), "",
				"", "", 0, 0, 0, asInt(row["id"]))
		}
	}
	if f, ok := s.master.File("MasterConquest"); ok {
		for _, row := range f.Items {
			add("conquest", evStr(row["label"]), evStr(row["conquestName"]),
				evStr(row["releaseLabel"]), evStr(row["eventPeriod"]),
				"", evStr(row["expeditionLabel"]), 0, 0, 0, asInt(row["id"]))
		}
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Window.OpenUnix != rows[j].Window.OpenUnix {
			return rows[i].Window.OpenUnix < rows[j].Window.OpenUnix
		}
		if rows[i].Kind != rows[j].Kind {
			return rows[i].Kind < rows[j].Kind
		}
		return rows[i].ID < rows[j].ID
	})

	// Score attacks may inherit their parent activity. Exchange shops use an
	// independent schedule and are managed by the exchange-shop endpoints.
	for i := range rows {
		if rows[i].Kind == "score" && rows[i].Override == nil && rows[i].Related != "" {
			if pov := s.master.EventOverrideFor(rows[i].Related); pov != nil {
				rows[i].Override = pov
				rows[i].EffectiveOpen = s.master.EventOpenWithOverrideFor(pov, rows[i].ReleaseLabel, now)
			}
		}
	}

	// 子项窗口对齐：score 覆盖生效时，收集战斗/特殊规则/奖励/任务自带的
	// release.scoreattack_N* 标签随行下发，插件据此强制放行（规则与奖励
	// 的窗口跟随调整后的覆盖窗口）。
	for i := range rows {
		if rows[i].Kind == "score" && rows[i].Override != nil && len(rows[i].ExtraReleaseLabels) == 0 {
			rows[i].ExtraReleaseLabels = scoreAttackExtraReleases(s.master, rows[i].Label)
		}
	}

	open := 0
	for _, e := range rows {
		if e.EffectiveOpen {
			open++
		}
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok": true, "now": now, "open": open, "events": rows,
	})
}

// handleAdminEventOverride sets or clears one event's schedule override.
// POST /api/admin/events/override
// {label:string, mode:"auto"|"open"|"closed"|"window", openAt?, closeAt?}
// window bounds are "YYYY-MM-DD HH:MM:SS" JST wall clock; either side may be
// empty (unbounded). mode "auto" removes the override.
func (s *Server) handleAdminEventOverride(w http.ResponseWriter, r *http.Request) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled (no adminToken configured)"})
		return
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return
	}
	if s.master == nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "master data not loaded"})
		return
	}
	var p struct {
		Label   string `json:"label"`
		Mode    string `json:"mode"`
		OpenAt  string `json:"openAt"`
		CloseAt string `json:"closeAt"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&p); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON: " + err.Error()})
		return
	}
	if p.Label == "" {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "label required"})
		return
	}
	if _, ok := s.master.ExchangeShopLabel(p.Label); ok {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "use the exchange-shop override endpoint"})
		return
	}
	if err := s.master.SetEventOverride(p.Label, p.Mode, p.OpenAt, p.CloseAt); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ov := s.master.EventOverrideFor(p.Label)
	writeAdminJSON(w, http.StatusOK, map[string]any{"ok": true, "label": p.Label, "override": ov})
}

// scoreAttackExtraReleases collects every release label used by the score
// attack's own sub-items (battles / special rules / high-score & mission
// rewards) that belongs to the event's window family
// (release.scoreattack_<N> and release.scoreattack_<N>_*).
func scoreAttackExtraReleases(md *master.Data, eventLabel string) []string {
	const prefix = "ScoreAttackEvent"
	if !strings.HasPrefix(eventLabel, prefix) {
		return nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(eventLabel, prefix))
	if err != nil {
		return nil
	}
	base := "release.scoreattack_" + strconv.Itoa(n)
	seen := map[string]bool{}
	var out []string
	scan := func(file string) {
		f, ok := md.File(file)
		if !ok {
			return
		}
		for _, row := range f.Items {
			for _, k := range []string{"releaseLabel", "receivablePeriod", "displayablePeriod"} {
				if v, ok := row[k].(string); ok && v != "" && (v == base || strings.HasPrefix(v, base+"_")) && !seen[v] {
					seen[v] = true
					out = append(out, v)
				}
			}
		}
	}
	scan("MasterScoreAttackRule")
	scan("MasterScoreAttackBattle")
	scan("MasterScoreAttackHighScoreReward")
	scan("MasterScoreAttackTotalScoreReward")
	scan("MasterScoreAttackMissionReward")
	sort.Strings(out)
	return out
}
