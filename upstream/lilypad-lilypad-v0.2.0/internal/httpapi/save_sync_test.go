package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"lilypad/internal/config"
	"lilypad/internal/gem"
	"lilypad/internal/master"
	"lilypad/internal/sign"
	"lilypad/internal/store"
	"lilypad/internal/store/postgres"
)

func syntheticSync(t *testing.T, node string, uid int64, tables map[string][]store.Row) syncSnapshot {
	t.Helper()
	doc, err := makeAdminArchive(uid, store.Snapshot{Tables: tables, Hashes: map[string]string{"user_profile": "opaque-token"}, Balance: gem.Balance{Free: 20, Paid: 3}})
	if err != nil {
		t.Fatal(err)
	}
	digest, err := syncContent(doc)
	if err != nil {
		t.Fatal(err)
	}
	return syncSnapshot{Node: strings.Repeat(node, 64), Digest: digest, Archive: doc,
		Contract: syncContract{Protocol: 1, Format: adminArchiveFormat, Schema: strings.Repeat("a", 64), Master: strings.Repeat("b", 64),
			MasterData: master.Compatibility{Algorithm: master.MasterDataAlgorithm, Mode: "exact-json", ProofStatus: "missing", TableCount: 1,
				DataSHA256: strings.Repeat("d", 64), TypesSHA256: strings.Repeat("e", 64)}}}
}

func TestSaveSyncContentIgnoresLocalTokensAndVersionButIncludesWallet(t *testing.T) {
	a := syntheticSync(t, "1", 7, editorSyntheticTables())
	b := syntheticSync(t, "2", 9, editorSyntheticTables())
	b.Archive.Hashes = map[string]string{"user_profile": "different-token"}
	b.Archive.ExportedAt++
	b.Archive.Tables["user_version"] = []store.Row{{"_bundleVersion": "different-client"}}
	b.Archive.Tables["user_team"] = []store.Row{}
	digest, err := syncContent(b.Archive)
	if err != nil || digest != a.Digest {
		t.Fatal("local client metadata caused a sync loop", err)
	}
	b.Archive.Extras["paymentBalance"].(map[string]any)["balance_free_gem"] = "21"
	digest, _ = syncContent(b.Archive)
	if digest == a.Digest {
		t.Fatal("quartz change was invisible")
	}
	if b.Archive.Tables["opaque_future"][0]["key"] != json.Number("9007199254740993") {
		t.Fatal("exact identifier lost")
	}
}

func TestSaveSyncDirectionUsesCommonContentBaseline(t *testing.T) {
	for _, c := range []struct{ base, local, peer, want string }{
		{"", "a", "a", "equal"}, {"", "a", "b", "initial-conflict"}, {"a", "b", "a", "push"},
		{"a", "a", "b", "pull"}, {"a", "b", "c", "conflict"}, {"a", "b", "b", "equal"},
	} {
		if got := syncDirection(c.base, c.local, c.peer); got != c.want {
			t.Fatalf("direction %v => %s", c, got)
		}
	}
}

func loginBonusSync(t *testing.T, node string) syncSnapshot {
	return syntheticSync(t, node, 7, map[string][]store.Row{
		"user_profile": {{"_rank": int64(1)}},
		"user_login_bonus": {{"_masterLoginId": int64(2), "_lastReceivedDay": int64(1),
			"_lastReceivedLap": int64(0), "_lastReceivedAt": int64(1000)}},
	})
}

func TestSaveSyncKnownOptionalLoginBonusBoolean(t *testing.T) {
	for _, flag := range []bool{false, true} {
		t.Run(fmt.Sprint(flag), func(t *testing.T) {
			a, b := loginBonusSync(t, "1"), loginBonusSync(t, "2")
			b.Archive.Tables["user_login_bonus"][0]["_isInitialChecked"] = flag
			for _, pair := range [][2]syncSnapshot{{a, b}, {b, a}} {
				if err := compatibleSync(pair[0], pair[1]); err != nil {
					t.Fatal("known omitted client boolean blocked compatible saves", err)
				}
			}
			if _, filled := a.Archive.Tables["user_login_bonus"][0]["_isInitialChecked"]; filled ||
				b.Archive.Tables["user_login_bonus"][0]["_isInitialChecked"] != flag {
				t.Fatal("shape validation changed the actual saved fields")
			}
			left, err := syncContent(a.Archive)
			if err != nil {
				t.Fatal(err)
			}
			right, err := syncContent(b.Archive)
			if err != nil || left == right || syncDirection("", left, right) != "initial-conflict" {
				t.Fatal("known optional fields disappeared from exact content or resolved an initial choice", err)
			}
		})
	}
}

func TestSaveSyncOptionalBooleanRefusesOtherTypesAndUnknownFields(t *testing.T) {
	for _, sample := range []struct {
		name  string
		value any
	}{
		{"string", "true"}, {"number", json.Number("1")}, {"null", nil},
		{"array", []any{true}}, {"object", map[string]any{"value": true}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			a, b := loginBonusSync(t, "1"), loginBonusSync(t, "2")
			a.Archive.Tables["user_login_bonus"][0]["_isInitialChecked"] = sample.value
			if compatibleSync(a, b) == nil {
				t.Fatal("nonboolean optional field was accepted")
			}
			b.Archive.Tables["user_login_bonus"][0]["_isInitialChecked"] = sample.value
			if compatibleSync(a, b) == nil {
				t.Fatal("matching invalid optional field types were accepted")
			}
			b.Archive.Tables["user_login_bonus"] = []store.Row{}
			if compatibleSync(a, b) == nil {
				t.Fatal("empty peer table hid an invalid known field type")
			}
		})
	}
	a, b := loginBonusSync(t, "1"), loginBonusSync(t, "2")
	a.Archive.Tables["user_login_bonus"][0]["_futureInitialChecked"] = true
	if compatibleSync(a, b) == nil {
		t.Fatal("an unknown missing field inherited the optional exception")
	}
	a, b = loginBonusSync(t, "1"), loginBonusSync(t, "2")
	a.Archive.Tables["user_profile"][0]["_isInitialChecked"] = true
	if compatibleSync(a, b) == nil {
		t.Fatal("the optional exception crossed table boundaries")
	}
}

func TestSaveSyncCompatibilityChecksMasterTablesAndNestedFieldTypes(t *testing.T) {
	left := func() syncSnapshot {
		return syntheticSync(t, "1", 7, map[string][]store.Row{"user_profile": {{"_rank": int64(1), "flags": []any{}, "future": nil}}, "user_item": {}})
	}
	right := func() syncSnapshot {
		return syntheticSync(t, "2", 9, map[string][]store.Row{"user_profile": {{"_rank": int64(2), "flags": []any{map[string]any{"id": "x", "value": int64(1)}}, "future": map[string]any{"value": "known"}}}, "user_item": {{"_masterItemId": int64(7)}}})
	}
	a, b := left(), right()
	a.Contract.Asset = "older-client"
	b.Contract.Asset = "newer-client"
	b.Contract.Master = strings.Repeat("c", 64)
	if err := compatibleSync(a, b); err != nil {
		t.Fatal("compatible progression and empty arrays refused", err)
	}
	for _, change := range []func(*syncSnapshot){
		func(s *syncSnapshot) { s.Contract.MasterData.DataSHA256 = strings.Repeat("c", 64) },
		func(s *syncSnapshot) { s.Contract.MasterData.TypesSHA256 = strings.Repeat("c", 64) },
		func(s *syncSnapshot) { s.Contract.MasterData = master.Compatibility{} },
		func(s *syncSnapshot) { s.Contract.MasterData.Error = "stale evidence" },
		func(s *syncSnapshot) { s.Contract.MasterData.ProofStatus = "invalid" },
		func(s *syncSnapshot) { s.Contract.MasterData.TableCount++ },
		func(s *syncSnapshot) {
			s.Contract.MasterData.Mode = "typed-json"
			s.Contract.MasterData.ProofStatus = "verified"
		},
		func(s *syncSnapshot) { s.Contract.Schema = strings.Repeat("c", 64) },
		func(s *syncSnapshot) { delete(s.Archive.Tables, "user_profile") },
		func(s *syncSnapshot) { s.Archive.Tables["user_profile"][0]["_rank"] = "2" },
		func(s *syncSnapshot) { s.Archive.Tables["user_profile"][0]["newField"] = true },
		func(s *syncSnapshot) { s.Node = strings.Repeat("1", 64) },
	} {
		b = right()
		change(&b)
		if compatibleSync(left(), b) == nil {
			t.Fatal("incompatible save accepted")
		}
	}
	a = left()
	a.Archive.Tables["user_profile"][0]["flags"] = []any{map[string]any{"id": "x", "value": "wrong"}}
	if compatibleSync(a, right()) == nil {
		t.Fatal("nested element type mismatch accepted")
	}
	a, b = left(), right()
	b.Archive.Tables["user_team"] = []store.Row{}
	if compatibleSync(a, b) != nil {
		t.Fatal("verified empty collection required an artificial table match")
	}
	b.Archive.Tables["opaque_empty"] = []store.Row{}
	if compatibleSync(a, b) == nil {
		t.Fatal("unknown absent table was assumed compatible")
	}
}

func TestSaveSyncPeerURLAndSnapshotBoundaries(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:28443", "https://save.example.test", "http://[::1]:8443"} {
		if _, err := validateSyncURL(raw); err != nil {
			t.Fatal(raw, err)
		}
	}
	for _, raw := range []string{"http://192.0.2.1:8443", "http://localhost:8443", "file:///save", "https://u:p@save.example.test", "https://save.example.test/other", "https://save.example.test?token=x", "https://save.example.test:99999"} {
		if _, err := validateSyncURL(raw); err == nil {
			t.Fatal("unsafe peer URL accepted", raw)
		}
	}
	a := syntheticSync(t, "1", 7, editorSyntheticTables())
	if err := validSyncSnapshot(a); err != nil {
		t.Fatal(err)
	}
	a.Archive.Tables["user_profile"][0]["_rank"] = int64(10)
	if validSyncSnapshot(a) == nil {
		t.Fatal("tampered digest accepted")
	}
}

type syncTestPair struct {
	local, peer       *Server
	localDB, peerDB   *postgres.Store
	localUID, peerUID int64
}

func newSyncTestPair(t *testing.T) syncTestPair {
	t.Helper()
	root := t.TempDir()
	runtime := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(runtime)
	localDB, _ := newEditorDatabase(t)
	peerDB, _ := newEditorDatabase(t)
	mdDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(mdDir, "MasterSynthetic.json"), []byte(`{"items":[{"id":7}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	md, err := master.Load(mdDir)
	if err != nil {
		t.Fatal(err)
	}
	makeServer := func(pg *postgres.Store, token, client string) (*Server, int64) {
		account, err := pg.GetOrCreate(context.Background(), "synthetic-sync-"+client)
		if err != nil {
			t.Fatal(err)
		}
		tables := editorSyntheticTables()
		tables["user_version"] = []store.Row{{"_bundleVersion": client}}
		if err = pg.ImportSnapshot(context.Background(), account.UserID, tables, &gem.Balance{Free: 20, Paid: 3}); err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{}
		cfg.Constants.AdminToken = token
		cfg.Asset.Version = client
		s := New(cfg, sign.NoopSigner{}, pg, pg, md, nil)
		s.saveSync.directory = filepath.Join(t.TempDir(), "sync")
		return s, account.UserID
	}
	local, localUID := makeServer(localDB, "synthetic-admin-token", "client-one")
	if _, err = peerDB.GetOrCreate(context.Background(), "synthetic-unused-offset"); err != nil {
		t.Fatal(err)
	}
	peer, peerUID := makeServer(peerDB, "synthetic-peer-admin-token", "client-two")
	peerSave := editorSnapshot(t, peerDB, peerUID)
	peerSave.Tables["user_team"] = []store.Row{}
	if err = peerDB.ImportSnapshot(context.Background(), peerUID, peerSave.Tables, &peerSave.Balance); err != nil {
		t.Fatal(err)
	}
	remote := httptest.NewServer(peer)
	t.Cleanup(remote.Close)
	state := syncDisk{Protocol: 1, Config: syncConfig{Enabled: true, LocalUID: localUID, PeerUID: peerUID, PeerURL: remote.URL, PeerToken: peer.adminToken, PeerNode: peer.saveSync.node}}
	if err = local.saveSync.persist(state); err != nil {
		t.Fatal(err)
	}
	return syncTestPair{local: local, peer: peer, localDB: localDB, peerDB: peerDB, localUID: localUID, peerUID: peerUID}
}

func mutateSyncSave(t *testing.T, pg *postgres.Store, uid, rank, free int64) {
	t.Helper()
	snapshot := editorSnapshot(t, pg, uid)
	snapshot.Tables["user_profile"][0]["_rank"] = rank
	snapshot.Balance.Free = free
	if err := pg.ImportSnapshot(context.Background(), uid, snapshot.Tables, &snapshot.Balance); err != nil {
		t.Fatal(err)
	}
}

func TestSaveSyncDatabaseBothDirectionsConflictAndLocalVersion(t *testing.T) {
	p := newSyncTestPair(t)
	mutateSyncSave(t, p.localDB, p.localUID, 2, 30)
	result, err := p.local.saveSync.run(context.Background(), syncResolution{})
	if err != nil || result.Phase != "initial-conflict" {
		t.Fatal("initial difference not retained", result, err)
	}
	if asInt(editorSnapshot(t, p.peerDB, p.peerUID).Tables["user_profile"][0]["_rank"]) != 1 {
		t.Fatal("initial peer save overwritten")
	}
	result, err = p.local.saveSync.run(context.Background(), syncResolution{Direction: "push", Local: result.Local, Peer: result.Peer})
	if err != nil || result.Phase != "pushed" || result.Backup == "" {
		t.Fatal("reviewed push failed", result, err)
	}
	peer := editorSnapshot(t, p.peerDB, p.peerUID)
	if asInt(peer.Tables["user_profile"][0]["_rank"]) != 2 || peer.Balance.Free != 30 || peer.Tables["user_version"][0]["_bundleVersion"] != "client-two" {
		t.Fatal("push did not preserve peer client version and wallet")
	}
	if rows, ok := peer.Tables["user_team"]; !ok || len(rows) != 0 {
		t.Fatal("receiver's verified empty table was deleted")
	}
	mutateSyncSave(t, p.peerDB, p.peerUID, 3, 40)
	result, err = p.local.saveSync.run(context.Background(), syncResolution{})
	if err != nil || result.Phase != "pulled" {
		t.Fatal("reverse sync failed", result, err)
	}
	local := editorSnapshot(t, p.localDB, p.localUID)
	if local.Balance.Free != 40 || local.Tables["user_version"][0]["_bundleVersion"] != "client-one" || local.Tables["opaque_future"][0]["key"] != json.Number("9007199254740993") {
		t.Fatal("pull lost local metadata or exact save numbers")
	}
	mutateSyncSave(t, p.localDB, p.localUID, 4, 50)
	mutateSyncSave(t, p.peerDB, p.peerUID, 5, 60)
	result, err = p.local.saveSync.run(context.Background(), syncResolution{})
	if err != nil || result.Phase != "conflict" {
		t.Fatal("concurrent divergent saves overwritten", result, err)
	}
	mutateSyncSave(t, p.peerDB, p.peerUID, 6, 70)
	stale, err := p.local.saveSync.run(context.Background(), syncResolution{Direction: "push", Local: result.Local, Peer: result.Peer})
	if err != nil || stale.Phase != "conflict" || asInt(editorSnapshot(t, p.peerDB, p.peerUID).Tables["user_profile"][0]["_rank"]) != 6 {
		t.Fatal("stale reviewed choice overwrote new progress", stale, err)
	}
}

func TestSaveSyncDatabaseIncompatibleMasterNeverWrites(t *testing.T) {
	p := newSyncTestPair(t)
	p.peer.master = nil
	beforeLocal := editorSnapshot(t, p.localDB, p.localUID)
	beforePeer := editorSnapshot(t, p.peerDB, p.peerUID)
	result, err := p.local.saveSync.run(context.Background(), syncResolution{})
	if err != nil || result.Phase != "incompatible" {
		t.Fatal(result, err)
	}
	if !reflect.DeepEqual(beforeLocal, editorSnapshot(t, p.localDB, p.localUID)) || !reflect.DeepEqual(beforePeer, editorSnapshot(t, p.peerDB, p.peerUID)) {
		t.Fatal("incompatible synchronization mutated a save")
	}
}

func TestSaveSyncDatabaseLeaseCommitCannotBeReplayed(t *testing.T) {
	p := newSyncTestPair(t)
	mutateSyncSave(t, p.localDB, p.localUID, 2, 30)
	state := p.local.saveSync.state()
	var prepared struct {
		OK       bool         `json:"ok"`
		Lease    string       `json:"lease"`
		Snapshot syncSnapshot `json:"snapshot"`
	}
	if err := syncPeerRequest(context.Background(), state.Config, "prepare", map[string]any{}, &prepared); err != nil {
		t.Fatal(err)
	}
	source, err := p.local.syncSnapshot(p.localUID, editorSnapshot(t, p.localDB, p.localUID))
	if err != nil {
		t.Fatal(err)
	}
	command := map[string]any{"lease": prepared.Lease, "source": source}
	var result any
	if err = syncPeerRequest(context.Background(), state.Config, "commit", command, &result); err != nil {
		t.Fatal(err)
	}
	before := editorSnapshot(t, p.peerDB, p.peerUID)
	if err = syncPeerRequest(context.Background(), state.Config, "commit", command, &result); err == nil {
		t.Fatal("consumed lease accepted a second command")
	}
	if !reflect.DeepEqual(before, editorSnapshot(t, p.peerDB, p.peerUID)) {
		t.Fatal("replayed lease wrote save or wallet again")
	}
}

func TestSaveSyncDatabaseLeaseBlocksWritesAndExpiresWithoutMutation(t *testing.T) {
	p := newSyncTestPair(t)
	token, lease, err := p.peer.saveSync.startLease(p.peerUID)
	if err != nil {
		t.Fatal(err)
	}
	ready := <-lease.ready
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	before := editorSnapshot(t, p.localDB, p.localUID)
	written := make(chan error, 1)
	go func() {
		written <- p.peerDB.ImportSnapshot(context.Background(), p.peerUID, before.Tables, &gem.Balance{Free: 80, Paid: 3})
	}()
	select {
	case err := <-written:
		t.Fatal("write passed a held sync lease", err)
	case <-time.After(50 * time.Millisecond):
	}
	lease.commands <- syncLeaseCommand{}
	if result := <-lease.done; result.Error != "" {
		t.Fatal(result)
	}
	select {
	case err := <-written:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("release did not unblock writer")
	}
	p.peer.saveSync.leaseMu.Lock()
	active := p.peer.saveSync.leases[token] != nil
	p.peer.saveSync.leaseMu.Unlock()
	if active {
		t.Fatal("consumed lease still active")
	}
	p.peer.saveSync.leaseDuration = 60 * time.Millisecond
	_, expired, err := p.peer.saveSync.startLease(p.peerUID)
	if err != nil {
		t.Fatal(err)
	}
	if r := <-expired.ready; r.err != nil {
		t.Fatal(r.err)
	}
	select {
	case r := <-expired.done:
		if r.Error == "" {
			t.Fatal("expired lease reported success")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lease did not expire")
	}
	if editorSnapshot(t, p.peerDB, p.peerUID).Balance.Free != 80 {
		t.Fatal("expired lease changed save")
	}
}

func TestSaveSyncDatabaseBackupFailureRollsBackAndAuthPrecedesRead(t *testing.T) {
	p := newSyncTestPair(t)
	mutateSyncSave(t, p.localDB, p.localUID, 2, 30)
	result, err := p.local.saveSync.run(context.Background(), syncResolution{})
	if err != nil {
		t.Fatal(err)
	}
	before := editorSnapshot(t, p.peerDB, p.peerUID)
	if err = os.WriteFile(filepath.Join("..", "backups"), []byte("blocked-backup-directory"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err = p.local.saveSync.run(context.Background(), syncResolution{Direction: "push", Local: result.Local, Peer: result.Peer})
	if err == nil || !reflect.DeepEqual(before, editorSnapshot(t, p.peerDB, p.peerUID)) {
		t.Fatal("failed backup permitted a write", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/admin/save-sync/status", nil)
	w := httptest.NewRecorder()
	p.local.ServeHTTP(w, req)
	if w.Code != 401 {
		t.Fatal("unauthenticated save sync read allowed", w.Code)
	}
	w = editorRequest(t, p.local, "GET", "/api/admin/save-sync/status", nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), p.peer.adminToken) {
		t.Fatal("status leaked peer credential", w.Code)
	}
}
