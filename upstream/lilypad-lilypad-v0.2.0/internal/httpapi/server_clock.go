package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"lilypad/internal/gameclock"
)

// SetGameClock is called before admitting requests; the platform catalog shares
// the same clock. Clock edits never change session or save-write timestamps.
func (s *Server) SetGameClock(clock *gameclock.Clock) { s.clock = clock }

func (s *Server) clockSnapshot(ctx context.Context) gameclock.Snapshot {
	if snapshot, ok := gameclock.FromContext(ctx); ok {
		return snapshot
	}
	return s.clock.Snapshot()
}

func (s *Server) gameNow(ctx context.Context) time.Time { return s.clockSnapshot(ctx).Now }

func (s *Server) clockMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/admin/server-clock" || r.Method != http.MethodPost {
			r = r.WithContext(gameclock.Bind(r.Context(), s.clock.Snapshot()))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) clockAdminReady(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "admin disabled"})
		return false
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return false
	}
	return true
}

func (s *Server) writeClock(w http.ResponseWriter, snapshot gameclock.Snapshot) {
	mode := "realtime"
	if snapshot.OffsetSeconds != 0 {
		mode = "adjusted"
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{
		"ok": true, "schemaVersion": 1, "mode": mode,
		"nowUnix": snapshot.Now.Unix(), "nowUnixMs": snapshot.Now.UnixMilli(),
		"nowJst":   snapshot.Now.In(time.FixedZone("JST", 9*3600)).Format("2006-01-02 15:04:05"),
		"realUnix": snapshot.Real.Unix(), "realUnixMs": snapshot.Real.UnixMilli(),
		"offsetSeconds": snapshot.OffsetSeconds, "revision": snapshot.Revision,
		"updatedAt": snapshot.UpdatedAt, "persistent": s.clock.Persistent(),
	})
}

func (s *Server) handleAdminServerClock(w http.ResponseWriter, r *http.Request) {
	if s.clockAdminReady(w, r) {
		s.writeClock(w, s.clockSnapshot(r.Context()))
	}
}

func (s *Server) handleAdminServerClockChange(w http.ResponseWriter, r *http.Request) {
	if !s.clockAdminReady(w, r) {
		return
	}
	var request struct {
		Mode             string  `json:"mode"`
		AtJst            string  `json:"atJst"`
		Seconds          *int64  `json:"seconds"`
		ExpectedRevision *uint64 `json:"expectedRevision"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&request); err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid clock request"})
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "expected one JSON document"})
		return
	}
	var value int64
	switch request.Mode {
	case "realtime":
		if request.AtJst != "" || request.Seconds != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "realtime does not take a date or shift"})
			return
		}
	case "set":
		date, err := time.ParseInLocation("2006-01-02 15:04:05", request.AtJst, time.FixedZone("JST", 9*3600))
		if err != nil || request.Seconds != nil {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "atJst must be YYYY-MM-DD HH:MM:SS"})
			return
		}
		value = date.Unix()
	case "shift":
		if request.Seconds == nil || request.AtJst != "" {
			writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "shift requires integer seconds"})
			return
		}
		value = *request.Seconds
	default:
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "mode must be realtime, set or shift"})
		return
	}
	snapshot, err := s.clock.Change(request.Mode, value, request.ExpectedRevision)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, gameclock.ErrConflict) {
			status = http.StatusConflict
		} else if errors.Is(err, gameclock.ErrPersist) {
			status = http.StatusServiceUnavailable
		}
		writeAdminJSON(w, status, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	s.log.Info("game clock adjusted", "offsetSeconds", snapshot.OffsetSeconds, "revision", snapshot.Revision)
	s.writeClock(w, snapshot)
}
