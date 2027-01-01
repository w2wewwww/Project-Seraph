package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"lilypad/internal/model"
	"lilypad/internal/store"
)

type syncLeaseCommand struct {
	Source *syncSnapshot
}

type syncLeaseResult struct {
	Digest   string `json:"digest,omitempty"`
	Revision string `json:"revision,omitempty"`
	Backup   string `json:"backup,omitempty"`
	Error    string `json:"error,omitempty"`
}

type syncLease struct {
	uid      int64
	commands chan syncLeaseCommand
	ready    chan syncLeaseReady
	done     chan syncLeaseResult
}

type syncLeaseReady struct {
	snapshot syncSnapshot
	err      error
}

func syncRandomToken() (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(token[:]), nil
}

func syncArchiveUID(doc adminArchive) int64 {
	switch value := doc.Account["userId"].(type) {
	case int64:
		return value
	case int:
		return int64(value)
	case json.Number:
		n, _ := value.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(value, 10, 64)
		return n
	}
	return 0
}

func validSyncSnapshot(snapshot syncSnapshot) error {
	if !adminRevisionPattern.MatchString(snapshot.Node) || !adminRevisionPattern.MatchString(snapshot.Digest) ||
		snapshot.Archive.Format != adminArchiveFormat || !adminRevisionPattern.MatchString(snapshot.Archive.EditorRevision) ||
		syncArchiveUID(snapshot.Archive) <= 0 {
		return errors.New("invalid sync snapshot identity")
	}
	digest, err := syncContent(snapshot.Archive)
	if err != nil || digest != snapshot.Digest {
		return errors.New("sync snapshot content hash differs")
	}
	raw, err := json.Marshal(snapshot.Archive)
	if err != nil {
		return err
	}
	_, _, err = parseAdminEditorArchive(raw, syncArchiveUID(snapshot.Archive), true)
	return err
}

func (s *Server) applySyncSnapshot(ctx context.Context, uid int64, source, before syncSnapshot) (syncLeaseResult, error) {
	if err := validSyncSnapshot(source); err != nil {
		return syncLeaseResult{}, err
	}
	if err := compatibleSync(source, before); err != nil {
		return syncLeaseResult{}, err
	}
	raw, err := json.Marshal(source.Archive)
	if err != nil {
		return syncLeaseResult{}, err
	}
	doc, balance, err := parseAdminEditorArchive(raw, syncArchiveUID(source.Archive), true)
	if err != nil {
		return syncLeaseResult{}, err
	}
	if version, exists := before.Archive.Tables["user_version"]; exists {
		doc.Tables["user_version"] = version
	}
	for name, rows := range before.Archive.Tables {
		if _, exists := doc.Tables[name]; !exists && len(rows) == 0 && model.SpecFor(name).Kind == model.Collection {
			doc.Tables[name] = rows
		}
	}
	beforeRaw, err := json.Marshal(before.Archive)
	if err != nil {
		return syncLeaseResult{}, err
	}
	backup, err := s.writeAdminEditorBackup(uid, beforeRaw)
	if err != nil {
		return syncLeaseResult{}, errors.New("pre-sync backup could not be persisted; save was not changed")
	}
	archives := s.store.(store.ArchiveStore)
	if err = archives.ImportSnapshot(ctx, uid, doc.Tables, balance); err != nil {
		return syncLeaseResult{}, err
	}
	after, err := archives.ExportSnapshot(ctx, uid)
	if err != nil {
		return syncLeaseResult{}, err
	}
	current, err := s.syncSnapshot(uid, after)
	if err != nil {
		return syncLeaseResult{}, err
	}
	if current.Digest != source.Digest {
		return syncLeaseResult{}, errors.New("imported content differs; sync transaction rolled back")
	}
	return syncLeaseResult{Digest: current.Digest, Revision: current.Archive.EditorRevision, Backup: backup}, nil
}

func (svc *saveSyncService) startLease(uid int64) (string, *syncLease, error) {
	player, ok := svc.server.store.(store.PlayerTransactionStore)
	if !ok {
		return "", nil, errors.New("atomic save locking unavailable")
	}
	token, err := syncRandomToken()
	if err != nil {
		return "", nil, err
	}
	lease := &syncLease{uid: uid, commands: make(chan syncLeaseCommand), ready: make(chan syncLeaseReady, 1), done: make(chan syncLeaseResult, 1)}
	svc.leaseMu.Lock()
	if len(svc.users) >= 8 || svc.users[uid] {
		svc.leaseMu.Unlock()
		return "", nil, errors.New("account is already reserved by another sync")
	}
	svc.users[uid] = true
	svc.leases[token] = lease
	svc.leaseMu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), svc.leaseDuration)
		defer cancel()
		result := syncLeaseResult{}
		prepared := false
		err := player.RunPlayerTransaction(ctx, uid, func(ctx context.Context) error {
			before, err := svc.server.store.(store.ArchiveStore).ExportSnapshot(ctx, uid)
			if err != nil {
				return err
			}
			snapshot, err := svc.server.syncSnapshot(uid, before)
			if err != nil {
				return err
			}
			if len(snapshot.Archive.Tables) == 0 {
				return errors.New("account has no save")
			}
			lease.ready <- syncLeaseReady{snapshot: snapshot}
			prepared = true
			select {
			case command := <-lease.commands:
				if command.Source == nil {
					result = syncLeaseResult{Digest: snapshot.Digest, Revision: snapshot.Archive.EditorRevision}
					return nil
				}
				result, err = svc.server.applySyncSnapshot(ctx, uid, *command.Source, snapshot)
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err != nil {
			result = syncLeaseResult{Error: "sync lease failed or expired; reload before retrying"}
		}
		if !prepared {
			lease.ready <- syncLeaseReady{err: err}
		}
		svc.leaseMu.Lock()
		delete(svc.leases, token)
		delete(svc.users, uid)
		svc.leaseMu.Unlock()
		lease.done <- result
	}()
	return token, lease, nil
}

func (s *Server) handleSaveSyncPrepare(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.editorArchives(w, r); !ok {
		return
	}
	uid, ok := s.editorUser(w, r, true)
	if !ok {
		return
	}
	token, lease, err := s.saveSync.startLease(uid)
	if err != nil {
		writeAdminJSON(w, 409, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	select {
	case ready := <-lease.ready:
		if ready.err != nil {
			writeAdminJSON(w, 503, map[string]any{"ok": false, "error": "could not lock and read account"})
			return
		}
		writeAdminJSON(w, 200, map[string]any{"ok": true, "lease": token, "expiresInSeconds": 30, "snapshot": ready.snapshot})
	case <-r.Context().Done():
		return
	}
}

func (s *Server) handleSaveSyncLease(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.editorArchives(w, r); !ok {
		return
	}
	var request struct {
		Lease  string        `json:"lease"`
		Source *syncSnapshot `json:"source,omitempty"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, adminArchiveLimit+(1<<20)))
	if err != nil {
		writeAdminJSON(w, 413, map[string]any{"ok": false, "error": "sync request too large"})
		return
	}
	if decodeAdminEditorJSON(raw, &request, true) != nil || !adminRevisionPattern.MatchString(request.Lease) ||
		(r.URL.Path == "/api/admin/save-sync/commit") != (request.Source != nil) {
		writeAdminJSON(w, 400, map[string]any{"ok": false, "error": "invalid lease command"})
		return
	}
	s.saveSync.leaseMu.Lock()
	lease := s.saveSync.leases[request.Lease]
	delete(s.saveSync.leases, request.Lease) // A capability permits exactly one command.
	s.saveSync.leaseMu.Unlock()
	if lease == nil {
		writeAdminJSON(w, 409, map[string]any{"ok": false, "error": "lease already used or expired"})
		return
	}
	select {
	case lease.commands <- syncLeaseCommand{Source: request.Source}:
	case result := <-lease.done:
		writeAdminJSON(w, 409, map[string]any{"ok": false, "error": result.Error})
		return
	case <-r.Context().Done():
		return
	}
	select {
	case result := <-lease.done:
		if result.Error != "" {
			writeAdminJSON(w, 409, map[string]any{"ok": false, "error": result.Error})
			return
		}
		writeAdminJSON(w, 200, map[string]any{"ok": true, "result": result})
	case <-r.Context().Done():
		return
	}
}

func syncPeerRequest(ctx context.Context, config syncConfig, path string, input, output any) error {
	base, err := validateSyncURL(config.PeerURL)
	if err != nil {
		return err
	}
	base.Path = "/api/admin/save-sync/" + path
	method := http.MethodGet
	var body []byte
	if input != nil {
		method = http.MethodPost
		body, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}
	if path == "prepare" || path == "status" {
		base.RawQuery = urlQueryUID(config.PeerUID)
	}
	req, err := http.NewRequestWithContext(ctx, method, base.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-Admin-Token", config.PeerToken)
	req.Header.Set("Content-Type", "application/json")
	client := syncClient()
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("peer is offline or its authenticated transport failed")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, adminArchiveLimit+(1<<20)+1))
	if err != nil || len(raw) > adminArchiveLimit+(1<<20) {
		return errors.New("invalid or oversized peer response")
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("peer refused sync request (HTTP %d)", resp.StatusCode)
	}
	if err = decodeAdminEditorJSON(raw, output, false); err != nil {
		return errors.New("invalid peer JSON response")
	}
	return nil
}

func urlQueryUID(uid int64) string { return "userId=" + strconv.FormatInt(uid, 10) }
