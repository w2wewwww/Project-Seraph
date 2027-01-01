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
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"lilypad/internal/config"
	"lilypad/internal/deltacomm"
	"lilypad/internal/gem"
	"lilypad/internal/sign"
	"lilypad/internal/store"
	"lilypad/internal/store/postgres"
)

func editorSyntheticTables() map[string][]store.Row {
	return map[string][]store.Row{
		"user_profile":  {{"_rank": int64(1), "future": "retained"}},
		"opaque_future": {{"key": json.Number("9007199254740993"), "precision": json.Number("1.23456789012345678901")}},
	}
}

func TestSaveEditorArchiveRejectsAmbiguityAndPreservesExactNumbers(t *testing.T) {
	raw := []byte(`{"format":"lilypad-export/1","account":{"userId":7},"tables":{"opaque_future":[{"key":9007199254740993,"precision":1.23456789012345678901}]},"extras":{"paymentBalance":{"balance_free_gem":"20","balance_charge_gem":"3"}}}`)
	doc, balance, err := parseAdminEditorArchive(raw, 7, true)
	if err != nil || *balance != (gem.Balance{Free: 20, Paid: 3}) {
		t.Fatal("valid exact archive refused", err)
	}
	if doc.Tables["opaque_future"][0]["key"] != json.Number("9007199254740993") || doc.Tables["opaque_future"][0]["precision"] != json.Number("1.23456789012345678901") {
		t.Fatal("archive numbers were converted through floating point")
	}
	invalid := []string{
		strings.Replace(string(raw), `"userId":7`, `"userId":8`, 1),
		strings.Replace(string(raw), `"userId":7`, `"userId":7,"userId":8`, 1),
		strings.Replace(string(raw), `"key":9007199254740993`, `"key":1,"key":2`, 1),
		strings.Replace(string(raw), `[{"key":9007199254740993,"precision":1.23456789012345678901}]`, `null`, 1),
		strings.Replace(string(raw), `"balance_free_gem":"20"`, `"balance_free_gem":"-1"`, 1),
		strings.Replace(string(raw), `"balance_free_gem":"20"`, `"balance_free_gem":"9223372036854775807"`, 1),
		strings.Replace(string(raw), `"balance_charge_gem":"3"`, `"balance_charge_gem":1.5`, 1),
		strings.Replace(string(raw), `"lilypad-export/1"`, `"other-format"`, 1),
		string(raw) + `{}`,
	}
	for index, input := range invalid {
		if _, _, err := parseAdminEditorArchive([]byte(input), 7, true); err == nil {
			t.Fatalf("invalid archive accepted at case %d", index)
		}
	}
	if err := decodeAdminEditorJSON([]byte(`{"archive":{},"revision":"x","force":true,"unexpected":true}`), &adminArchiveImport{}, true); err == nil {
		t.Fatal("unknown import control field accepted")
	}
}

func TestSaveEditorRevisionIncludesAccountVersionWalletAndSave(t *testing.T) {
	snapshot := store.Snapshot{Tables: editorSyntheticTables(), Hashes: map[string]string{"user_profile": "synthetic-version"}, Balance: gem.Balance{Free: 20, Paid: 3}}
	first, err := adminEditorRevision(7, snapshot)
	if err != nil || !adminRevisionPattern.MatchString(first) {
		t.Fatal("revision unavailable", err)
	}
	second, _ := adminEditorRevision(7, snapshot)
	if first != second {
		t.Fatal("same state changed revision")
	}
	for _, mutate := range []func(*store.Snapshot){
		func(s *store.Snapshot) { s.Balance.Free++ },
		func(s *store.Snapshot) { s.Hashes["user_profile"] = "next-version" },
		func(s *store.Snapshot) { s.Tables["user_profile"][0]["future"] = "changed" },
	} {
		copy := store.Snapshot{Tables: editorSyntheticTables(), Hashes: map[string]string{"user_profile": "synthetic-version"}, Balance: snapshot.Balance}
		mutate(&copy)
		changed, _ := adminEditorRevision(7, copy)
		if first == changed {
			t.Fatal("save, version or wallet change was invisible")
		}
	}
	other, _ := adminEditorRevision(8, snapshot)
	if first == other {
		t.Fatal("revision did not bind its account")
	}
}

func TestSaveEditorRequiresAdminTokenBeforeReadingState(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		for _, token := range []string{"", "incorrect-admin-token"} {
			s := &Server{adminToken: "synthetic-admin-token"}
			r := httptest.NewRequest(method, "/?userId=7", strings.NewReader(`{}`))
			r.Header.Set("X-Admin-Token", token)
			w := httptest.NewRecorder()
			if method == http.MethodGet {
				s.handleAdminSaveExport(w, r)
			} else {
				s.handleAdminSaveImport(w, r)
			}
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("missing/incorrect token status %d", w.Code)
			}
		}
	}
	s := &Server{}
	w := httptest.NewRecorder()
	s.handleAdminSaveExport(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusForbidden {
		t.Fatal("disabled administration exposed an export")
	}
}

func TestSaveEditorOpaqueArchiveNamesRoundTrip(t *testing.T) {
	tables := editorSyntheticTables()
	tables["opaque.future/next-generation"] = []store.Row{{"exact": json.Number("9007199254740993")}}
	doc, err := makeAdminArchive(7, store.Snapshot{Tables: tables, Hashes: map[string]string{}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, err := parseAdminEditorArchive(raw, 7, false)
	if err != nil || parsed.Tables["opaque.future/next-generation"][0]["exact"] != json.Number("9007199254740993") {
		t.Fatal("opaque table was not preserved", err)
	}
}

func newEditorDatabase(t *testing.T) (*postgres.Store, *pgx.Conn) {
	t.Helper()
	dsn := integrityDSN(t)
	ctx := context.Background()
	control, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	var entropy [8]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	schema := "editor_test_" + hex.EncodeToString(entropy[:])
	if _, err := control.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = control.Exec(context.Background(), "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE")
		_ = control.Close(context.Background())
	})
	parsed, err := url.Parse(dsn)
	if err == nil && (parsed.Scheme == "postgres" || parsed.Scheme == "postgresql") {
		query := parsed.Query()
		query.Set("search_path", schema)
		parsed.RawQuery = query.Encode()
		dsn = parsed.String()
	} else {
		dsn += " search_path=" + schema
	}
	pg, err := postgres.New(ctx, dsn, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	inspect, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = inspect.Close(context.Background()) })
	return pg, inspect
}

func newEditorAdmin(t *testing.T) (*Server, *postgres.Store, *pgx.Conn, int64) {
	t.Helper()
	pg, inspect := newEditorDatabase(t)
	account, err := pg.GetOrCreate(context.Background(), "synthetic-editor-account")
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.ImportSnapshot(context.Background(), account.UserID, editorSyntheticTables(), &gem.Balance{Free: 20, Paid: 3}); err != nil {
		t.Fatal(err)
	}
	s := New(&config.Config{}, sign.NoopSigner{}, pg, pg, nil, nil)
	s.adminToken = "synthetic-admin-token"
	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(runtimeDir)
	return s, pg, inspect, account.UserID
}

func TestSaveEditorImplicitSelectionRequiresExactlyOneAccount(t *testing.T) {
	pg, _ := newEditorDatabase(t)
	s := New(&config.Config{}, sign.NoopSigner{}, pg, pg, nil, nil)
	s.adminToken = "synthetic-admin-token"
	if w := editorRequest(t, s, http.MethodGet, "/api/admin/save/export", nil); w.Code != http.StatusNotFound {
		t.Fatalf("no-account export status %d", w.Code)
	}
	if w := editorRequest(t, s, http.MethodGet, "/api/admin/save/export?userId=7", nil); w.Code != http.StatusNotFound {
		t.Fatalf("nonexistent explicit account status %d", w.Code)
	}
	account, err := pg.GetOrCreate(context.Background(), "synthetic-only-editor-account")
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.ImportSnapshot(context.Background(), account.UserID, editorSyntheticTables(), nil); err != nil {
		t.Fatal(err)
	}
	if w := editorRequest(t, s, http.MethodGet, "/api/admin/save/export", nil); w.Code != http.StatusOK {
		t.Fatalf("unique account export status %d", w.Code)
	}
	for _, query := range []string{"?userId=0", "?userId=-7", "?userId=x", "?userId=7&userId=8"} {
		if w := editorRequest(t, s, http.MethodGet, "/api/admin/save/export"+query, nil); w.Code != http.StatusBadRequest {
			t.Fatalf("ambiguous target %s status %d", query, w.Code)
		}
	}
	if w := editorRequest(t, s, http.MethodPost, "/api/admin/save/import", nil); w.Code != http.StatusConflict {
		t.Fatal("import silently selected a target account")
	}
}

func editorRequest(t *testing.T, s *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("X-Admin-Token", "synthetic-admin-token")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func editorExport(t *testing.T, s *Server, uid int64) adminArchive {
	t.Helper()
	w := editorRequest(t, s, http.MethodGet, fmt.Sprintf("/api/admin/save/export?userId=%d", uid), nil)
	var doc adminArchive
	if w.Code != 200 || decodeAdminEditorJSON(w.Body.Bytes(), &doc, false) != nil {
		t.Fatalf("editor export failed: status %d", w.Code)
	}
	return doc
}

func editorImport(t *testing.T, s *Server, uid int64, doc adminArchive, revision string, withGems, force bool) *httptest.ResponseRecorder {
	t.Helper()
	return editorRequest(t, s, http.MethodPost, fmt.Sprintf("/api/admin/save/import?userId=%d", uid), map[string]any{
		"archive": doc, "revision": revision, "withGems": withGems, "force": force,
	})
}

func editorSnapshot(t *testing.T, pg *postgres.Store, uid int64) store.Snapshot {
	t.Helper()
	snapshot, err := pg.ExportSnapshot(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func editorRecoveryCounts(t *testing.T, inspect *pgx.Conn, uid int64) []int {
	t.Helper()
	out := []int{}
	for _, table := range []string{"player_data_history", "request_results"} {
		var count int
		if err := inspect.QueryRow(context.Background(), "SELECT COUNT(*) FROM "+table+" WHERE user_id=$1", uid).Scan(&count); err != nil {
			t.Fatal(err)
		}
		out = append(out, count)
	}
	return out
}

func TestSaveEditorImportWritesBackupAndFencesSession(t *testing.T) {
	s, pg, _, uid := newEditorAdmin(t)
	ctx := context.Background()
	if err := pg.BeginSession(ctx, uid, "synthetic-before-editor", 1); err != nil {
		t.Fatal(err)
	}
	doc := editorExport(t, s, uid)
	before := editorSnapshot(t, pg, uid)
	doc.Tables["user_profile"][0]["_rank"] = json.Number("2")
	delete(doc.Tables, "opaque_future")
	doc.Extras["paymentBalance"].(map[string]any)["balance_free_gem"] = "50"
	w := editorImport(t, s, uid, doc, doc.EditorRevision, false, false)
	if w.Code != 200 {
		t.Fatalf("import status %d", w.Code)
	}
	var response struct {
		Backup string `json:"backup"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &response)
	raw, err := os.ReadFile(filepath.Join("..", "backups", response.Backup))
	if err != nil {
		t.Fatal("durable backup missing", err)
	}
	backup, _, err := parseAdminEditorArchive(raw, uid, true)
	if err != nil || !reflect.DeepEqual(backup.Tables, before.Tables) {
		t.Fatal("backup does not contain the complete pre-edit state", err)
	}
	after := editorSnapshot(t, pg, uid)
	if _, present := after.Tables["opaque_future"]; present || after.Tables["user_profile"][0]["_rank"] != json.Number("2") || after.Balance != before.Balance {
		t.Fatal("full replacement or unchecked wallet semantics changed")
	}
	if _, err := pg.CheckSession(ctx, uid, "synthetic-before-editor", 999999); !errors.Is(err, store.ErrSession) {
		t.Fatal("old client remained admitted", err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join("..", "backups", response.Backup))
		if info.Mode().Perm() != 0600 {
			t.Fatal("backup permissions are not private")
		}
	}
}

func TestSaveEditorStaleAndCrossAccountImportsLeaveStateUntouched(t *testing.T) {
	s, pg, inspect, uid := newEditorAdmin(t)
	ctx := context.Background()
	doc := editorExport(t, s, uid)
	doc.Tables["user_profile"][0]["_rank"] = json.Number("2")
	if _, err := pg.ApplyDeltas(ctx, uid, storeDeltasProfile("concurrent", "retained"), nil); err != nil {
		t.Fatal(err)
	}
	before := editorSnapshot(t, pg, uid)
	counts := editorRecoveryCounts(t, inspect, uid)
	if w := editorImport(t, s, uid, doc, doc.EditorRevision, true, false); w.Code != 409 {
		t.Fatalf("stale import status %d", w.Code)
	}
	if !reflect.DeepEqual(before, editorSnapshot(t, pg, uid)) || !reflect.DeepEqual(counts, editorRecoveryCounts(t, inspect, uid)) {
		t.Fatal("rejected import changed persistent state")
	}
	other, err := pg.GetOrCreate(ctx, "synthetic-editor-other")
	if err != nil {
		t.Fatal(err)
	}
	otherBefore := editorSnapshot(t, pg, other.UserID)
	if w := editorImport(t, s, other.UserID, doc, doc.EditorRevision, true, true); w.Code != 400 {
		t.Fatalf("foreign archive accepted: %d", w.Code)
	}
	if !reflect.DeepEqual(otherBefore, editorSnapshot(t, pg, other.UserID)) {
		t.Fatal("foreign account changed")
	}
	if w := editorRequest(t, s, http.MethodGet, "/api/admin/save/export", nil); w.Code != 409 {
		t.Fatal("implicit multi-account target admitted")
	}
	if w := editorImport(t, s, uid, doc, doc.EditorRevision, true, true); w.Code != 200 {
		t.Fatalf("explicit override failed: %d", w.Code)
	}
}

func TestSaveEditorQuickEditsRejectStaleStateAndKeepLegacyCompatibility(t *testing.T) {
	s, pg, inspect, uid := newEditorAdmin(t)
	ctx := context.Background()
	doc := editorExport(t, s, uid)
	w := editorRequest(t, s, http.MethodGet, fmt.Sprintf("/api/admin/save/state?userId=%d", uid), nil)
	var state struct {
		EditorRevision string `json:"editorRevision"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &state) != nil || state.EditorRevision != doc.EditorRevision {
		t.Fatal("quick editor and full editor observed different baselines")
	}
	if _, err := pg.ApplyDeltas(ctx, uid, storeDeltasProfile("concurrent", "retained"), nil); err != nil {
		t.Fatal(err)
	}
	before := editorSnapshot(t, pg, uid)
	counts := editorRecoveryCounts(t, inspect, uid)
	path := fmt.Sprintf("/api/admin/save/modify?userId=%d", uid)
	for _, revision := range []string{doc.EditorRevision, "malformed-revision"} {
		w = editorRequest(t, s, http.MethodPost, path, map[string]any{"rank": 2, "revision": revision})
		if w.Code != http.StatusConflict {
			t.Fatalf("stale quick edit status %d", w.Code)
		}
	}
	if !reflect.DeepEqual(before, editorSnapshot(t, pg, uid)) || !reflect.DeepEqual(counts, editorRecoveryCounts(t, inspect, uid)) {
		t.Fatal("stale quick edit changed state or recovery history")
	}
	if files, _ := filepath.Glob(filepath.Join("..", "backups", "*.json")); len(files) != 0 {
		t.Fatal("stale quick edit created a misleading before backup")
	}
	current := editorExport(t, s, uid)
	w = editorRequest(t, s, http.MethodPost, path, map[string]any{"rank": 2, "revision": current.EditorRevision})
	if w.Code != http.StatusOK {
		t.Fatalf("current quick edit status %d: %s", w.Code, w.Body.String())
	}
	w = editorRequest(t, s, http.MethodPost, path, map[string]any{"rank": 3})
	if w.Code != http.StatusOK {
		t.Fatalf("legacy PC quick edit status %d", w.Code)
	}
	after := editorSnapshot(t, pg, uid)
	if after.Tables["user_profile"][0]["_rank"] != json.Number("3") || after.Tables["user_profile"][0]["concurrent"] != "retained" || !reflect.DeepEqual(before.Tables["opaque_future"], after.Tables["opaque_future"]) || before.Balance != after.Balance {
		t.Fatal("quick edit damaged the complete save or legacy compatibility")
	}
}

type editorWhitespaceReader struct{}

func (editorWhitespaceReader) Read(data []byte) (int, error) {
	for index := range data {
		data[index] = ' '
	}
	return len(data), nil
}

func TestSaveEditorLargeArchivesUseImportSpecificLimit(t *testing.T) {
	s, pg, inspect, uid := newEditorAdmin(t)
	doc := editorExport(t, s, uid)
	payload := strings.Repeat("x", maxRequestBody+1)
	doc.Tables["opaque_future"][0]["largeFutureField"] = payload
	w := editorImport(t, s, uid, doc, doc.EditorRevision, false, false)
	if w.Code != http.StatusOK {
		t.Fatalf("archive above game-body limit refused: status %d", w.Code)
	}
	before := editorSnapshot(t, pg, uid)
	if before.Tables["opaque_future"][0]["largeFutureField"] != payload {
		t.Fatal("large archive did not persist completely")
	}
	counts := editorRecoveryCounts(t, inspect, uid)
	r := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/admin/save/import?userId=%d", uid), io.LimitReader(editorWhitespaceReader{}, adminArchiveLimit+(1<<20)+1))
	r.Header.Set("X-Admin-Token", "synthetic-admin-token")
	w = httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized import status %d", w.Code)
	}
	if !reflect.DeepEqual(before, editorSnapshot(t, pg, uid)) || !reflect.DeepEqual(counts, editorRecoveryCounts(t, inspect, uid)) {
		t.Fatal("oversized import changed save or recovery history")
	}
}

func storeDeltasProfile(field string, value any) deltacomm.Deltas {
	return deltacomm.Deltas{PutItems: map[string][]store.Row{"user_profile": {{field: value}}}}
}

type editorFailImport struct{ *postgres.Store }

func (s *editorFailImport) ImportSnapshot(ctx context.Context, uid int64, tables map[string][]store.Row, balance *gem.Balance) error {
	if err := s.Store.ImportSnapshot(ctx, uid, tables, balance); err != nil {
		return err
	}
	return errors.New("synthetic failure after nested writes")
}

func TestSaveEditorNestedFailureRollsBackSaveWalletHistoryAndSession(t *testing.T) {
	s, pg, inspect, uid := newEditorAdmin(t)
	ctx := context.Background()
	if err := pg.BeginSession(ctx, uid, "synthetic-rollback-process", 1); err != nil {
		t.Fatal(err)
	}
	doc := editorExport(t, s, uid)
	doc.Tables["user_profile"][0]["_rank"] = json.Number("2")
	doc.Extras["paymentBalance"].(map[string]any)["balance_free_gem"] = "50"
	before := editorSnapshot(t, pg, uid)
	counts := editorRecoveryCounts(t, inspect, uid)
	s.store = &editorFailImport{Store: pg}
	if w := editorImport(t, s, uid, doc, doc.EditorRevision, true, false); w.Code != 500 {
		t.Fatalf("failing transaction status %d", w.Code)
	}
	if !reflect.DeepEqual(before, editorSnapshot(t, pg, uid)) || !reflect.DeepEqual(counts, editorRecoveryCounts(t, inspect, uid)) {
		t.Fatal("failed transaction committed save, wallet or history")
	}
	if _, err := pg.CheckSession(ctx, uid, "synthetic-rollback-process", 2); err != nil {
		t.Fatal("failed import revoked the old session", err)
	}
}

func TestSaveEditorBackupFailurePreventsMutation(t *testing.T) {
	s, pg, inspect, uid := newEditorAdmin(t)
	doc := editorExport(t, s, uid)
	doc.Tables["user_profile"][0]["_rank"] = json.Number("2")
	if err := os.WriteFile(filepath.Join("..", "backups"), []byte("synthetic blocking file"), 0600); err != nil {
		t.Fatal(err)
	}
	before := editorSnapshot(t, pg, uid)
	counts := editorRecoveryCounts(t, inspect, uid)
	if w := editorImport(t, s, uid, doc, doc.EditorRevision, true, false); w.Code != 500 {
		t.Fatalf("backup failure status %d", w.Code)
	}
	if !reflect.DeepEqual(before, editorSnapshot(t, pg, uid)) || !reflect.DeepEqual(counts, editorRecoveryCounts(t, inspect, uid)) {
		t.Fatal("missing backup allowed a mutation")
	}
}

func TestSaveEditorRejectsSymlinkBackupDirectory(t *testing.T) {
	runtimeDir := filepath.Join(t.TempDir(), "runtime")
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(runtimeDir, "..", "backups")); err != nil {
		t.Skip("platform cannot create a test symlink")
	}
	t.Chdir(runtimeDir)
	s := &Server{}
	if _, err := s.writeAdminEditorBackup(7, []byte(`{"synthetic":true}`)); err == nil {
		t.Fatal("symlink backup directory was accepted")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatal("backup followed an external symlink", err)
	}
}

type editorBlockedExport struct {
	*postgres.Store
	entered chan struct{}
	resume  chan struct{}
	reads   atomic.Int32
}

func (s *editorBlockedExport) ExportSnapshot(ctx context.Context, uid int64) (store.Snapshot, error) {
	snapshot, err := s.Store.ExportSnapshot(ctx, uid)
	if s.reads.Add(1) == 1 {
		close(s.entered)
		select {
		case <-s.resume:
		case <-ctx.Done():
			return store.Snapshot{}, ctx.Err()
		}
	}
	return snapshot, err
}

func TestSaveEditorRevisionBackupAndImportSharePlayerLock(t *testing.T) {
	s, pg, _, uid := newEditorAdmin(t)
	doc := editorExport(t, s, uid)
	doc.Tables["user_profile"][0]["_rank"] = json.Number("2")
	wrapped := &editorBlockedExport{Store: pg, entered: make(chan struct{}), resume: make(chan struct{})}
	s.store = wrapped
	imported := make(chan int, 1)
	go func() { imported <- editorImport(t, s, uid, doc, doc.EditorRevision, false, false).Code }()
	<-wrapped.entered
	writer := make(chan error, 1)
	go func() {
		_, err := pg.ApplyDeltas(context.Background(), uid, storeDeltasProfile("concurrentProgress", "retained"), nil)
		writer <- err
	}()
	select {
	case err := <-writer:
		t.Fatal("writer passed the held snapshot lock", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(wrapped.resume)
	if status := <-imported; status != 200 {
		t.Fatalf("import status %d", status)
	}
	if err := <-writer; err != nil {
		t.Fatal(err)
	}
	after := editorSnapshot(t, pg, uid)
	if after.Tables["user_profile"][0]["concurrentProgress"] != "retained" || after.Tables["user_profile"][0]["_rank"] != json.Number("2") {
		t.Fatal("serially arriving progress was overwritten")
	}
}
