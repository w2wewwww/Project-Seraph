package httpapi

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"lilypad/internal/store"
)

//go:embed save_sync.html
var saveSyncHTML []byte

func (s *Server) handleSaveSyncPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	_, _ = w.Write(saveSyncHTML)
}

func (s *Server) handleSaveSyncStatus(w http.ResponseWriter, r *http.Request) {
	archives, ok := s.editorArchives(w, r)
	if !ok {
		return
	}
	if s.saveSync.loadErr != nil {
		writeAdminJSON(w, 503, map[string]any{"ok": false, "error": s.saveSync.loadErr.Error()})
		return
	}
	state := s.saveSync.state()
	hasToken := state.Config.PeerToken != ""
	state.Config.PeerToken = ""
	result := map[string]any{"ok": true, "nodeId": s.saveSync.node, "contract": s.syncContract(), "config": state.Config,
		"hasPeerToken": hasToken, "baseDigest": state.Base, "last": state.Last, "localTables": []string{"user_version"}}
	if resolver, ok := s.store.(uniqueEditorUser); ok {
		uid, unique, err := resolver.UniqueUserID(r.Context())
		if err == nil && unique {
			result["defaultUserId"] = uid
		}
	}
	if _, present := r.URL.Query()["userId"]; present {
		uid, ok := s.editorUser(w, r, true)
		if !ok {
			return
		}
		snapshot, err := archives.ExportSnapshot(r.Context(), uid)
		if err != nil {
			writeAdminJSON(w, 503, map[string]any{"ok": false, "error": "could not read selected account"})
			return
		}
		current, err := s.syncSnapshot(uid, snapshot)
		if err != nil || len(current.Archive.Tables) == 0 {
			writeAdminJSON(w, 404, map[string]any{"ok": false, "error": "selected account has no save"})
			return
		}
		result["userId"] = uid
		result["digest"] = current.Digest
		result["tableCount"] = len(current.Archive.Tables)
	}
	writeAdminJSON(w, 200, result)
}

func (s *Server) handleSaveSyncConfigure(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.editorArchives(w, r); !ok {
		return
	}
	svc := s.saveSync
	if !svc.runMu.TryLock() {
		writeAdminJSON(w, 409, map[string]any{"ok": false, "error": "a sync is already running"})
		return
	}
	defer svc.runMu.Unlock()
	if svc.loadErr != nil {
		writeAdminJSON(w, 503, map[string]any{"ok": false, "error": svc.loadErr.Error()})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
	var config syncConfig
	if err != nil || decodeAdminEditorJSON(raw, &config, true) != nil {
		writeAdminJSON(w, 400, map[string]any{"ok": false, "error": "invalid sync configuration"})
		return
	}
	previous := svc.state()
	if !config.Enabled && config.PeerURL == "" {
		previous.Config.Enabled = false
		if err = svc.persist(previous); err != nil {
			writeAdminJSON(w, 503, map[string]any{"ok": false, "error": "could not persist disabled state"})
			return
		}
		writeAdminJSON(w, 200, map[string]any{"ok": true})
		return
	}
	base, err := validateSyncURL(config.PeerURL)
	if err != nil {
		writeAdminJSON(w, 400, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	config.PeerURL = base.String()
	if config.PeerToken == "" && config.PeerURL == previous.Config.PeerURL {
		config.PeerToken = previous.Config.PeerToken
	}
	if config.LocalUID <= 0 || config.PeerUID <= 0 || len(config.PeerToken) < 16 || len(config.PeerToken) > 512 || strings.ContainsAny(config.PeerToken, "\r\n") {
		writeAdminJSON(w, 400, map[string]any{"ok": false, "error": "select both accounts and provide the peer administration token"})
		return
	}
	exists, err := s.store.UserExists(r.Context(), config.LocalUID)
	if err != nil || !exists {
		writeAdminJSON(w, 404, map[string]any{"ok": false, "error": "local account does not exist"})
		return
	}
	var peer struct {
		OK   bool   `json:"ok"`
		Node string `json:"nodeId"`
		UID  int64  `json:"userId"`
	}
	if err = syncPeerRequest(r.Context(), config, "status", nil, &peer); err != nil {
		writeAdminJSON(w, 503, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !peer.OK || !adminRevisionPattern.MatchString(peer.Node) || peer.Node == svc.node || peer.UID != config.PeerUID {
		writeAdminJSON(w, 400, map[string]any{"ok": false, "error": "peer instance or selected account does not match"})
		return
	}
	config.PeerNode = peer.Node
	state := previous
	if previous.Config.LocalUID != config.LocalUID || previous.Config.PeerUID != config.PeerUID || previous.Config.PeerNode != config.PeerNode {
		state.Base = ""
		state.Last = syncResult{Phase: "configured", Message: "Pair saved. Different initial saves require an explicit direction.", At: time.Now().UnixMilli()}
	}
	state.Config = config
	if err = svc.persist(state); err != nil {
		writeAdminJSON(w, 503, map[string]any{"ok": false, "error": "could not persist paired configuration"})
		return
	}
	writeAdminJSON(w, 200, map[string]any{"ok": true, "nodeId": svc.node, "peerNodeId": peer.Node})
}

type syncResolution struct {
	Direction string `json:"direction"`
	Local     string `json:"localDigest"`
	Peer      string `json:"peerDigest"`
}

func (s *Server) handleSaveSyncRun(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.editorArchives(w, r); !ok {
		return
	}
	var resolution syncResolution
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
	if err != nil || decodeAdminEditorJSON(raw, &resolution, true) != nil {
		writeAdminJSON(w, 400, map[string]any{"ok": false, "error": "invalid sync request"})
		return
	}
	resolve := r.URL.Path == "/api/admin/save-sync/resolve"
	if resolve && (resolution.Direction != "push" && resolution.Direction != "pull" || !adminRevisionPattern.MatchString(resolution.Local) || !adminRevisionPattern.MatchString(resolution.Peer)) ||
		!resolve && (resolution.Direction != "" || resolution.Local != "" || resolution.Peer != "") {
		writeAdminJSON(w, 400, map[string]any{"ok": false, "error": "choose a direction against both currently reviewed digests"})
		return
	}
	svc := s.saveSync
	if !svc.runMu.TryLock() {
		writeAdminJSON(w, 409, map[string]any{"ok": false, "error": "a sync is already running"})
		return
	}
	defer svc.runMu.Unlock()
	if svc.loadErr != nil {
		writeAdminJSON(w, 503, map[string]any{"ok": false, "error": svc.loadErr.Error()})
		return
	}
	result, err := svc.run(r.Context(), resolution)
	if err != nil {
		writeAdminJSON(w, 503, map[string]any{"ok": false, "error": err.Error(), "result": result})
		return
	}
	writeAdminJSON(w, 200, map[string]any{"ok": true, "result": result})
}

func (svc *saveSyncService) run(ctx context.Context, resolution syncResolution) (syncResult, error) {
	state := svc.state()
	result := syncResult{Phase: "disabled", Message: "Save synchronization is disabled.", At: time.Now().UnixMilli()}
	if !state.Config.Enabled {
		return result, nil
	}
	player, ok := svc.server.store.(store.PlayerTransactionStore)
	if !ok {
		return result, errors.New("atomic save transactions unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	lease := ""
	defer func() {
		if lease != "" {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var response any
			_ = syncPeerRequest(cleanup, state.Config, "release", map[string]any{"lease": lease}, &response)
		}
	}()
	base := state.Base
	err := player.RunPlayerTransaction(ctx, state.Config.LocalUID, func(ctx context.Context) error {
		snapshot, err := svc.server.store.(store.ArchiveStore).ExportSnapshot(ctx, state.Config.LocalUID)
		if err != nil {
			return err
		}
		local, err := svc.server.syncSnapshot(state.Config.LocalUID, snapshot)
		if err != nil {
			return err
		}
		var prepared struct {
			OK       bool         `json:"ok"`
			Lease    string       `json:"lease"`
			Snapshot syncSnapshot `json:"snapshot"`
		}
		if err = syncPeerRequest(ctx, state.Config, "prepare", map[string]any{}, &prepared); err != nil {
			return err
		}
		lease = prepared.Lease
		peer := prepared.Snapshot
		if !prepared.OK || !adminRevisionPattern.MatchString(lease) || peer.Node != state.Config.PeerNode || syncArchiveUID(peer.Archive) != state.Config.PeerUID {
			return errors.New("peer instance, account or lease identity changed; review the pairing")
		}
		if err = validSyncSnapshot(peer); err != nil {
			return err
		}
		result.Local, result.Peer = local.Digest, peer.Digest
		if err = svc.preserve(local); err != nil {
			return err
		}
		if err = svc.preserve(peer); err != nil {
			return err
		}
		if err = compatibleSync(local, peer); err != nil {
			result.Phase = "incompatible"
			result.Message = err.Error()
			return nil
		}
		direction := syncDirection(base, local.Digest, peer.Digest)
		if resolution.Direction != "" {
			if local.Digest != resolution.Local || peer.Digest != resolution.Peer {
				result.Phase = "conflict"
				result.Message = "A save changed after review. Reload both copies before choosing again."
				return nil
			}
			direction = resolution.Direction
		}
		switch direction {
		case "equal":
			base = local.Digest
			result.Phase = "equal"
			result.Message = "Both gameplay saves already match."
		case "initial-conflict", "conflict":
			result.Phase = direction
			result.Message = "Both copies are preserved. Choose a direction after reviewing the saves."
		case "push":
			var response struct {
				OK     bool            `json:"ok"`
				Result syncLeaseResult `json:"result"`
			}
			err = syncPeerRequest(ctx, state.Config, "commit", map[string]any{"lease": lease, "source": local}, &response)
			lease = "" // The peer either consumed this capability or will expire it.
			if err != nil {
				return err
			}
			if !response.OK || response.Result.Digest != local.Digest {
				return errors.New("peer commit was not verified; reload both saves")
			}
			base = local.Digest
			result.Peer = base
			result.Backup = response.Result.Backup
			result.Phase = "pushed"
			result.Message = "Gameplay save and quartz synchronized to the peer. Restart its game before continuing."
		case "pull":
			applied, err := svc.server.applySyncSnapshot(ctx, state.Config.LocalUID, peer, local)
			if err != nil {
				return err
			}
			base = peer.Digest
			result.Local = base
			result.Backup = applied.Backup
			result.Phase = "pulled"
			result.Message = "Gameplay save and quartz synchronized from the peer. Restart this game before continuing."
		}
		return nil
	})
	if err != nil {
		result.Phase = "unavailable"
		result.Message = err.Error()
		state.Last = result
		_ = svc.persist(state)
		return result, err
	}
	state.Base = base
	state.Last = result
	if err = svc.persist(state); err != nil {
		return result, errors.New("save sync checkpoint could not be persisted; reload both saves before retrying")
	}
	return result, nil
}
