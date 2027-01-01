package adminbridge

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const editorPrefix = "/api/save-editor/"
const editorArchiveLimit = 64 << 20
const editorRequestLimit = 65 << 20

// Paths are supplied by the isolated instance, never by browser requests.
type SaveEditorOptions struct {
	HTML        []byte
	InstanceDir string
	MasterDir   string
}

type saveEditor struct {
	html             []byte
	instance, master string
}

var backupPattern = regexp.MustCompile(`^archive-([1-9][0-9]*)-[0-9]{8}-[0-9]{6}(?:-[0-9]+)?-[a-z]+\.json$`)
var masterPattern = regexp.MustCompile(`^Master[A-Za-z0-9_]+\.json$`)
var languagePattern = regexp.MustCompile(`^[a-z]{2}(?:-[A-Za-z]{2,4})?$`)

func newSaveEditor(o SaveEditorOptions) (*saveEditor, error) {
	if len(o.HTML) == 0 || o.InstanceDir == "" || o.MasterDir == "" {
		return nil, errors.New("save editor needs isolated instance and master paths")
	}
	instance, err := filepath.Abs(o.InstanceDir)
	if err != nil {
		return nil, err
	}
	master, err := filepath.Abs(o.MasterDir)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(instance)
	if err != nil {
		return nil, errors.New("cannot open isolated save editor instance")
	}
	defer root.Close()
	if err = root.MkdirAll("backups", 0700); err != nil {
		return nil, errors.New("cannot prepare save backups")
	}
	if err = root.MkdirAll("state/names", 0700); err != nil {
		return nil, errors.New("cannot prepare isolated name dictionaries")
	}
	m, err := os.OpenRoot(master)
	if err != nil {
		return nil, errors.New("cannot open read-only master directory")
	}
	m.Close()
	return &saveEditor{html: append([]byte(nil), o.HTML...), instance: instance, master: master}, nil
}

func editorUID(r *http.Request, required bool) (string, bool) {
	values, present := r.URL.Query()["userId"]
	if !present {
		return "", !required
	}
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	v := values[0]
	n, err := strconv.ParseInt(v, 10, 64)
	return v, err == nil && n > 0 && strconv.FormatInt(n, 10) == v
}

func (b *Bridge) serveSaveEditor(w http.ResponseWriter, r *http.Request) bool {
	if b.save == nil {
		return false
	}
	if r.URL.Path == "/save" || r.URL.Path == "/save/" {
		if !requireMethod(w, r, http.MethodGet) {
			return true
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Write(b.save.html)
		return true
	}
	if !strings.HasPrefix(r.URL.Path, editorPrefix) {
		return false
	}
	if !b.authorized(r.Header.Get("X-Tool-Token")) {
		writeJSON(w, 401, map[string]any{"ok": false, "error": "not logged in"})
		return true
	}
	p := strings.TrimPrefix(r.URL.Path, editorPrefix)
	method, path := "", ""
	switch p {
	case "export":
		method, path = "GET", "/api/admin/save/export"
	case "import":
		method, path = "POST", "/api/admin/save/import"
	case "state":
		method, path = "GET", "/api/admin/save/state"
	case "modify":
		method, path = "POST", "/api/admin/save/modify"
	}
	if path != "" {
		if !requireMethod(w, r, method) {
			return true
		}
		uid, valid := editorUID(r, p == "import" || p == "state")
		if !valid {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "explicit valid userId required"})
			return true
		}
		b.editorProxy(w, r, path, uid, p == "export")
		return true
	}
	switch {
	case p == "backups":
		if !requireMethod(w, r, "GET") {
			return true
		}
		b.editorBackups(w, r)
	case strings.HasPrefix(p, "backup/"):
		if !requireMethod(w, r, "GET") {
			return true
		}
		b.editorBackup(w, r, strings.TrimPrefix(p, "backup/"))
	case strings.HasPrefix(p, "master/"):
		if !requireMethod(w, r, "GET") {
			return true
		}
		b.editorMaster(w, r, strings.TrimPrefix(p, "master/"))
	case p == "names":
		if r.Method == "GET" {
			b.editorNames(w, r)
		} else if r.Method == "POST" {
			b.editorSaveNames(w, r)
		} else {
			requireMethod(w, r, "GET")
		}
	default:
		writeJSON(w, 404, map[string]any{"ok": false, "error": "unsupported save editor route"})
	}
	return true
}

func (b *Bridge) editorProxy(w http.ResponseWriter, r *http.Request, path, uid string, backup bool) {
	var body []byte
	var err error
	if r.Method == "POST" {
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, editorRequestLimit))
		if err != nil {
			writeJSON(w, 413, map[string]any{"ok": false, "error": "archive exceeds size limit"})
			return
		}
	}
	if path == "/api/admin/save/modify" {
		var target struct {
			UserID json.Number `json:"userId"`
		}
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.UseNumber()
		if dec.Decode(&target) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "invalid edit target"})
			return
		}
		n, err := target.UserID.Int64()
		bodyUID := strconv.FormatInt(n, 10)
		if err != nil || n <= 0 || (uid != "" && uid != bodyUID) {
			writeJSON(w, 400, map[string]any{"ok": false, "error": "explicit matching edit userId required"})
			return
		}
		uid = bodyUID
	}
	u := *b.base
	u.Path = path
	u.RawQuery = ""
	if uid != "" {
		u.RawQuery = url.Values{"userId": {uid}}.Encode()
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		upstreamError(w)
		return
	}
	req.Header.Set("X-Admin-Token", b.adminToken)
	if r.Method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	client := *b.client
	client.Timeout = 40 * time.Second
	resp, err := client.Do(req)
	if err != nil {
		upstreamError(w)
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, editorArchiveLimit+1))
	if err != nil || len(raw) > editorArchiveLimit {
		upstreamError(w)
		return
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		upstreamError(w)
		return
	}
	if resp.StatusCode == 200 && backup {
		archiveUID, err := archiveUserID(raw)
		if err != nil || (uid != "" && archiveUID != uid) {
			upstreamError(w)
			return
		}
		if err = b.save.writeBackup(archiveUID, raw); err != nil {
			writeJSON(w, 503, map[string]any{"ok": false, "error": "cannot write isolated server backup; retry after checking storage"})
			return
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(resp.StatusCode)
	w.Write(raw)
}

func archiveUserID(raw []byte) (string, error) {
	var doc struct {
		Format  string `json:"format"`
		Account struct {
			UserID json.Number `json:"userId"`
		} `json:"account"`
		Tables map[string]json.RawMessage `json:"tables"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&doc) != nil || dec.Decode(new(any)) != io.EOF || doc.Format != "lilypad-export/1" || doc.Tables == nil {
		return "", errors.New("invalid archive")
	}
	n, err := strconv.ParseInt(doc.Account.UserID.String(), 10, 64)
	if err != nil || n <= 0 {
		return "", errors.New("invalid archive account")
	}
	return strconv.FormatInt(n, 10), nil
}

func (e *saveEditor) subroot(name string) (*os.Root, error) {
	r, err := os.OpenRoot(e.instance)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return r.OpenRoot(name)
}

func atomicRootWrite(root *os.Root, name string, raw []byte) error {
	var entropy [12]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return err
	}
	tmp := ".save-editor-" + hex.EncodeToString(entropy[:]) + ".tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	closed := f.Close()
	if err == nil {
		err = closed
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, name)
}

func (e *saveEditor) writeBackup(uid string, raw []byte) error {
	r, err := e.subroot("backups")
	if err != nil {
		return err
	}
	defer r.Close()
	name := fmt.Sprintf("archive-%s-%s-%d-server.json", uid, time.Now().Format("20060102-150405"), time.Now().UnixNano())
	if err = atomicRootWrite(r, name, raw); err != nil {
		return err
	}
	// Keep recent per-account snapshots. Before-write copies are created by Lilypad.
	items, err := backupEntries(r, uid)
	if err != nil {
		return err
	}
	for i := 60; i < len(items); i++ {
		if items[i].kind == "server" {
			if err = r.Remove(items[i].name); err != nil {
				return err
			}
		}
	}
	return nil
}

type backupEntry struct {
	name  string
	size  int64
	mtime time.Time
	kind  string
}

func backupEntries(root *os.Root, uid string) ([]backupEntry, error) {
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	items := []backupEntry{}
	for _, entry := range entries {
		m := backupPattern.FindStringSubmatch(entry.Name())
		if len(m) == 0 || m[1] != uid || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(entry.Name(), ".json"), "-")
		items = append(items, backupEntry{entry.Name(), info.Size(), info.ModTime(), parts[len(parts)-1]})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].mtime.Equal(items[j].mtime) {
			return items[i].name > items[j].name
		}
		return items[i].mtime.After(items[j].mtime)
	})
	return items, nil
}

func (b *Bridge) editorBackups(w http.ResponseWriter, r *http.Request) {
	uid, valid := editorUID(r, true)
	if !valid {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "explicit valid userId required"})
		return
	}
	root, err := b.save.subroot("backups")
	if err != nil {
		editorFileError(w)
		return
	}
	defer root.Close()
	items, err := backupEntries(root, uid)
	if err != nil {
		editorFileError(w)
		return
	}
	result := []map[string]any{}
	for _, v := range items {
		result = append(result, map[string]any{"name": v.name, "size": v.size, "mtime": v.mtime.Format(time.RFC3339)})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "dir": "instance/backups", "kept": 60, "items": result})
}

func (b *Bridge) editorBackup(w http.ResponseWriter, r *http.Request, name string) {
	uid, valid := editorUID(r, true)
	m := backupPattern.FindStringSubmatch(name)
	if !valid || len(m) == 0 || m[1] != uid {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "backup does not belong to selected account"})
		return
	}
	root, err := b.save.subroot("backups")
	if err != nil {
		editorFileError(w)
		return
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "backup unavailable"})
		return
	}
	raw, err := readRootFile(root, name, editorArchiveLimit)
	if err != nil {
		editorFileError(w)
		return
	}
	archiveUID, err := archiveUserID(raw)
	if err != nil || archiveUID != uid {
		writeJSON(w, 409, map[string]any{"ok": false, "error": "backup account mismatch"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(raw)
}

func readRootFile(root *os.Root, name string, limit int64) ([]byte, error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil, errors.New("file exceeds limit")
	}
	return raw, nil
}
func editorFileError(w http.ResponseWriter) {
	writeJSON(w, 503, map[string]any{"ok": false, "error": "isolated editor file unavailable"})
}

func (b *Bridge) editorMaster(w http.ResponseWriter, r *http.Request, name string) {
	if !masterPattern.MatchString(name) {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "invalid master filename"})
		return
	}
	root, err := os.OpenRoot(b.save.master)
	if err != nil {
		editorFileError(w)
		return
	}
	defer root.Close()
	raw, err := readRootFile(root, name, editorArchiveLimit)
	if err != nil {
		writeJSON(w, 404, map[string]any{"ok": false, "error": "master file unavailable"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(raw)
}

func (b *Bridge) editorNames(w http.ResponseWriter, r *http.Request) {
	root, err := b.save.subroot("state/names")
	if err != nil {
		editorFileError(w)
		return
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		editorFileError(w)
		return
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		editorFileError(w)
		return
	}
	files := map[string]string{}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".json")
		if name == entry.Name() || !languagePattern.MatchString(name) {
			continue
		}
		raw, err := readRootFile(root, entry.Name(), 2<<20)
		if err != nil {
			editorFileError(w)
			return
		}
		files[name] = string(raw)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "dir": "instance/state/names", "files": files})
}

func (b *Bridge) editorSaveNames(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Lang string `json:"lang"`
		JSON string `json:"json"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 3<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || !languagePattern.MatchString(input.Lang) || len(input.JSON) > 2<<20 {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "invalid name dictionary"})
		return
	}
	var object map[string]json.RawMessage
	if json.Unmarshal([]byte(input.JSON), &object) != nil || object == nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "dictionary must be one JSON object"})
		return
	}
	root, err := b.save.subroot("state/names")
	if err != nil {
		editorFileError(w)
		return
	}
	defer root.Close()
	if err = atomicRootWrite(root, input.Lang+".json", []byte(input.JSON)); err != nil {
		editorFileError(w)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "file": input.Lang + ".json", "bytes": len(input.JSON)})
}
