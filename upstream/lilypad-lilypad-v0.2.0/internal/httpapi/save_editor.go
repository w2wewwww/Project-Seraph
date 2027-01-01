package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/hashing"
	"lilypad/internal/store"
)

const adminArchiveFormat = "lilypad-export/1"
const adminArchiveLimit = 64 << 20

var adminRevisionPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var errAdminArchiveRejected = errors.New("administrative archive rejected")

type adminArchive struct {
	Format         string                 `json:"format"`
	ExportedAt     int64                  `json:"exportedAt"`
	Account        map[string]any         `json:"account"`
	Tables         map[string][]store.Row `json:"tables"`
	Hashes         map[string]string      `json:"hashes"`
	Stats          map[string]any         `json:"stats"`
	Extras         map[string]any         `json:"extras"`
	EditorRevision string                 `json:"editorRevision"`
}

type adminArchiveImport struct {
	Archive  json.RawMessage `json:"archive"`
	Revision string          `json:"revision"`
	WithGems bool            `json:"withGems"`
	Force    bool            `json:"force"`
}

type uniqueEditorUser interface {
	UniqueUserID(context.Context) (int64, bool, error)
}

func (s *Server) editorUser(w http.ResponseWriter, r *http.Request, explicit bool) (int64, bool) {
	values, present := r.URL.Query()["userId"]
	if present {
		if len(values) == 1 {
			if uid, err := strconv.ParseInt(values[0], 10, 64); err == nil && uid > 0 {
				exists, err := s.store.UserExists(r.Context(), uid)
				if err != nil {
					writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "could not resolve editor account"})
					return 0, false
				}
				if !exists {
					writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "target account does not exist"})
					return 0, false
				}
				return uid, true
			}
		}
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid target userId"})
		return 0, false
	}
	if !explicit {
		if resolver, ok := s.store.(uniqueEditorUser); ok {
			uid, unique, err := resolver.UniqueUserID(r.Context())
			if err != nil {
				writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "could not resolve editor account"})
				return 0, false
			}
			if unique && uid > 0 {
				return uid, true
			}
			if uid == 0 {
				writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "no account found"})
				return 0, false
			}
		}
	}
	writeAdminJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": "select an explicit account userId"})
	return 0, false
}

func (s *Server) editorArchives(w http.ResponseWriter, r *http.Request) (store.ArchiveStore, bool) {
	if s.adminToken == "" {
		writeAdminJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "administration is disabled"})
		return nil, false
	}
	if !s.adminAuthorized(r) {
		writeAdminJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "invalid admin token"})
		return nil, false
	}
	archives, ok := s.store.(store.ArchiveStore)
	if !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "atomic save transfers unavailable"})
	}
	return archives, ok
}

func adminEditorRevision(uid int64, snapshot store.Snapshot) (string, error) {
	raw, err := hashing.CanonicalJSON(map[string]any{
		"userId": uid, "tables": snapshot.Tables, "hashes": snapshot.Hashes,
		"balance": map[string]int64{"free": snapshot.Balance.Free, "paid": snapshot.Balance.Paid},
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func makeAdminArchive(uid int64, snapshot store.Snapshot) (adminArchive, error) {
	if err := snapshot.Balance.Validate(); err != nil {
		return adminArchive{}, err
	}
	revision, err := adminEditorRevision(uid, snapshot)
	if err != nil {
		return adminArchive{}, err
	}
	doc := adminArchive{
		Format: adminArchiveFormat, ExportedAt: time.Now().Unix(),
		Account: map[string]any{"userId": uid}, Tables: snapshot.Tables, Hashes: snapshot.Hashes,
		Stats: map[string]any{"tableCount": len(snapshot.Tables)}, EditorRevision: revision,
		Extras: map[string]any{"paymentBalance": map[string]any{
			"balance_free_gem":   strconv.FormatInt(snapshot.Balance.Free, 10),
			"balance_charge_gem": strconv.FormatInt(snapshot.Balance.Paid, 10),
			"balance_total_gem":  strconv.FormatInt(snapshot.Balance.Total(), 10),
		}},
	}
	if rows := snapshot.Tables["user_profile"]; len(rows) > 0 {
		for key, field := range map[string]string{"userName": "_userName", "rank": "_rank", "registeredAt": "_registeredAt", "country": "_country", "language": "_language"} {
			doc.Account[key] = rows[0][field]
		}
	}
	if rows := snapshot.Tables["user_version"]; len(rows) > 0 {
		doc.Account["bundleVersion"] = rows[0]["_bundleVersion"]
	}
	rowCount, empty := 0, 0
	for _, rows := range snapshot.Tables {
		rowCount += len(rows)
		if len(rows) == 0 {
			empty++
		}
	}
	doc.Stats["rowCount"], doc.Stats["emptyTables"] = rowCount, empty
	return doc, nil
}

func (s *Server) handleAdminSaveExport(w http.ResponseWriter, r *http.Request) {
	archives, ok := s.editorArchives(w, r)
	if !ok {
		return
	}
	uid, ok := s.editorUser(w, r, false)
	if !ok {
		return
	}
	snapshot, err := archives.ExportSnapshot(r.Context(), uid)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "could not read save"})
		return
	}
	if len(snapshot.Tables) == 0 {
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "account has no save"})
		return
	}
	doc, err := makeAdminArchive(uid, snapshot)
	if err != nil {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "could not encode save"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeAdminJSON(w, http.StatusOK, doc)
}

func (s *Server) handleAdminSaveImport(w http.ResponseWriter, r *http.Request) {
	archives, ok := s.editorArchives(w, r)
	if !ok {
		return
	}
	uid, ok := s.editorUser(w, r, true)
	if !ok {
		return
	}
	player, ok := s.store.(store.PlayerTransactionStore)
	if !ok {
		writeAdminJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "atomic save edits unavailable"})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, adminArchiveLimit+(1<<20)))
	if err != nil {
		writeAdminJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "invalid or oversized save request"})
		return
	}
	var request adminArchiveImport
	if err := decodeAdminEditorJSON(raw, &request, true); err != nil || len(request.Archive) > adminArchiveLimit || !adminRevisionPattern.MatchString(request.Revision) {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid archive request or revision"})
		return
	}
	doc, balance, err := parseAdminEditorArchive(request.Archive, uid, request.WithGems)
	if err != nil {
		writeAdminJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	status := http.StatusOK
	result := map[string]any{}
	err = player.RunPlayerTransaction(ctx, uid, func(ctx context.Context) error {
		before, err := archives.ExportSnapshot(ctx, uid)
		if err != nil || len(before.Tables) == 0 {
			status, result = http.StatusNotFound, map[string]any{"ok": false, "error": "could not read target save"}
			return errAdminArchiveRejected
		}
		revision, err := adminEditorRevision(uid, before)
		if err != nil {
			return err
		}
		if !request.Force && revision != request.Revision {
			status, result = http.StatusConflict, map[string]any{"ok": false, "error": "save changed since it was loaded; reload or explicitly confirm overwrite"}
			return errAdminArchiveRejected
		}
		beforeDoc, err := makeAdminArchive(uid, before)
		if err != nil {
			return err
		}
		backupRaw, err := json.Marshal(beforeDoc)
		if err != nil {
			return err
		}
		backup, err := s.writeAdminEditorBackup(uid, backupRaw)
		if err != nil {
			status, result = http.StatusInternalServerError, map[string]any{"ok": false, "error": "could not persist pre-edit backup; save was not changed"}
			return errAdminArchiveRejected
		}
		if err := archives.ImportSnapshot(ctx, uid, doc.Tables, balance); err != nil {
			return err
		}
		after, err := archives.ExportSnapshot(ctx, uid)
		if err != nil {
			return err
		}
		afterRevision, err := adminEditorRevision(uid, after)
		if err != nil {
			return err
		}
		result = map[string]any{"ok": true, "userId": uid, "backup": backup, "editorRevision": afterRevision,
			"message": "Save imported. Restart the game and pull the current state."}
		return nil
	})
	if err != nil && !errors.Is(err, errAdminArchiveRejected) {
		writeAdminJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "save transaction failed; reload the current save before retrying"})
		return
	}
	writeAdminJSON(w, status, result)
}

func parseAdminEditorArchive(raw []byte, uid int64, withGems bool) (adminArchive, *gem.Balance, error) {
	var doc adminArchive
	if err := decodeAdminEditorJSON(raw, &doc, false); err != nil {
		return doc, nil, fmt.Errorf("invalid JSON archive")
	}
	if doc.Format != adminArchiveFormat || len(doc.Tables) == 0 {
		return doc, nil, fmt.Errorf("unsupported or empty archive")
	}
	var archiveUID int64
	switch value := doc.Account["userId"].(type) {
	case json.Number:
		archiveUID, _ = value.Int64()
	case string:
		archiveUID, _ = strconv.ParseInt(value, 10, 64)
	}
	if archiveUID <= 0 || archiveUID != uid {
		return doc, nil, fmt.Errorf("archive account does not match target userId")
	}
	for name, rows := range doc.Tables {
		if name == "" || strings.IndexByte(name, 0) >= 0 || rows == nil {
			return doc, nil, fmt.Errorf("invalid table name or row array")
		}
		if err := deltacomm.ValidateArchiveRows(name, rows); err != nil {
			return doc, nil, err
		}
		if _, err := hashing.CanonicalJSON(rows); err != nil {
			return doc, nil, fmt.Errorf("invalid save numbers")
		}
	}
	var balance *gem.Balance
	if withGems {
		wallet, ok := doc.Extras["paymentBalance"].(map[string]any)
		if !ok {
			return doc, nil, fmt.Errorf("archive has no quartz balance")
		}
		field := func(value any) (int64, error) {
			switch value := value.(type) {
			case json.Number:
				return value.Int64()
			case string:
				return strconv.ParseInt(value, 10, 64)
			default:
				return 0, fmt.Errorf("invalid quartz balance")
			}
		}
		free, freeErr := field(wallet["balance_free_gem"])
		paid, paidErr := field(wallet["balance_charge_gem"])
		balance = &gem.Balance{Free: free, Paid: paid}
		if freeErr != nil || paidErr != nil || balance.Validate() != nil {
			return doc, nil, fmt.Errorf("invalid quartz balance")
		}
	}
	return doc, balance, nil
}

func decodeAdminEditorJSON(raw []byte, target any, strict bool) error {
	keys := json.NewDecoder(bytes.NewReader(raw))
	keys.UseNumber()
	var consume func(int) error
	consume = func(depth int) error {
		if depth > 256 {
			return fmt.Errorf("JSON nesting too deep")
		}
		token, err := keys.Token()
		if err != nil {
			return err
		}
		delimiter, nested := token.(json.Delim)
		if !nested {
			return nil
		}
		switch delimiter {
		case '{':
			seen := map[string]bool{}
			for keys.More() {
				token, err := keys.Token()
				if err != nil {
					return err
				}
				key, ok := token.(string)
				if !ok || seen[key] {
					return fmt.Errorf("duplicate JSON object field")
				}
				seen[key] = true
				if err := consume(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for keys.More() {
				if err := consume(depth + 1); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("invalid JSON delimiter")
		}
		_, err = keys.Token()
		return err
	}
	if err := consume(0); err != nil {
		return err
	}
	if _, err := keys.Token(); err != io.EOF {
		return fmt.Errorf("expected one JSON document")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if strict {
		decoder.DisallowUnknownFields()
	}
	return decoder.Decode(target)
}

func (s *Server) writeAdminEditorBackup(uid int64, raw []byte) (string, error) {
	dir, err := filepath.Abs(s.saveBackupDir())
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	for path := dir; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("unsafe backup directory")
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		return "", fmt.Errorf("backup directory changed")
	}
	var entropy [8]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	name := fmt.Sprintf("archive-%d-%s-%d-before.json", uid, time.Now().Format("20060102-150405"), binary.BigEndian.Uint64(entropy[:]))
	temporary := strings.TrimSuffix(name, ".json") + ".tmp"
	file, err := root.OpenFile(temporary, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer root.Remove(temporary)
	_, writeErr := file.Write(raw)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return "", err
	}
	if _, err := root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("backup filename collision")
	}
	if err := root.Rename(temporary, name); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		directory, err := root.Open(".")
		if err != nil {
			return "", err
		}
		syncErr := directory.Sync()
		closeErr := directory.Close()
		if err := errors.Join(syncErr, closeErr); err != nil {
			return "", err
		}
	}
	return name, nil
}
