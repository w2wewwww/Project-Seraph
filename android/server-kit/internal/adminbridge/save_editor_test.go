package adminbridge

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const testSaveUID = "9007199254740993"
const testSaveArchive = `{"format":"lilypad-export/1","account":{"userId":9007199254740993},"tables":{"user_profile":[{"_id":9007199254740993,"value":1.234567890123456789}]} ,"editorRevision":"revision-one"}`

func editorFixture(t *testing.T, upstream http.HandlerFunc) (*Bridge, string, string, string) {
	t.Helper()
	server := httptest.NewServer(upstream)
	t.Cleanup(server.Close)
	instance := t.TempDir()
	master := t.TempDir()
	if err := os.WriteFile(filepath.Join(master, "MasterItem.json"), []byte(`{"items":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := New(Options{AdminToken: "synthetic-admin-token-only", LilypadBase: server.URL, HTML: []byte("management"), SaveEditor: &SaveEditorOptions{HTML: []byte("save-editor"), InstanceDir: instance, MasterDir: master}})
	if err != nil {
		t.Fatal(err)
	}
	token, err := b.issueSession()
	if err != nil {
		t.Fatal(err)
	}
	return b, token, instance, master
}

func editorRequest(b *Bridge, token, method, path string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:18767"+path, bytes.NewReader(body))
	r.Header.Set("X-Tool-Token", token)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	return w
}

func TestSaveEditorAuthenticationAndOriginProtectEveryDataRoute(t *testing.T) {
	var calls atomic.Int32
	b, token, _, _ := editorFixture(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write([]byte(testSaveArchive)) })
	for _, path := range []string{"export", "import", "state", "modify", "backups?userId=1", "backup/archive-1-20260101-000000-before.json?userId=1", "names", "master/MasterItem.json"} {
		w := editorRequest(b, "", "GET", editorPrefix+path, nil)
		if w.Code != 401 {
			t.Fatalf("unauthorized %s status %d", path, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://127.0.0.1:18767"+editorPrefix+"export", nil)
	r.Header.Set("X-Tool-Token", token)
	r.Header.Set("Origin", "http://example.invalid")
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	if w.Code != 403 || calls.Load() != 0 {
		t.Fatal("cross-origin request reached upstream")
	}
	w = editorRequest(b, "", "GET", "/save/", nil)
	if w.Code != 200 || w.Body.String() != "save-editor" {
		t.Fatal("public login shell unavailable")
	}
}

func TestSaveEditorExportAndBackupsPreserveRawNumbersAndAccount(t *testing.T) {
	b, token, _, _ := editorFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Admin-Token") != "synthetic-admin-token-only" || r.URL.Path != "/api/admin/save/export" {
			t.Error("wrong upstream credential or path")
		}
		w.Write([]byte(testSaveArchive))
	})
	w := editorRequest(b, token, "GET", editorPrefix+"export", nil)
	if w.Code != 200 || w.Body.String() != testSaveArchive {
		t.Fatal("archive bytes were changed")
	}
	w = editorRequest(b, token, "GET", editorPrefix+"backups?userId="+testSaveUID, nil)
	var list struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Items) != 1 {
		t.Fatal("server backup not listed")
	}
	name := list.Items[0].Name
	w = editorRequest(b, token, "GET", editorPrefix+"backup/"+name+"?userId="+testSaveUID, nil)
	if w.Code != 200 || w.Body.String() != testSaveArchive {
		t.Fatal("backup roundtrip lost precision")
	}
	w = editorRequest(b, token, "GET", editorPrefix+"backup/"+name+"?userId=1", nil)
	if w.Code != 400 {
		t.Fatal("other-account backup accepted")
	}
	w = editorRequest(b, token, "GET", editorPrefix+"backup/../../outside?userId="+testSaveUID, nil)
	if w.Code != 400 {
		t.Fatal("backup traversal accepted")
	}
	w = editorRequest(b, token, "GET", editorPrefix+"export?userId=1", nil)
	if w.Code != 502 {
		t.Fatal("mismatching upstream archive accepted")
	}
}

func TestSaveEditorBackupFailureRefusesSuccessfulExport(t *testing.T) {
	b, token, instance, _ := editorFixture(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(testSaveArchive)) })
	dir := filepath.Join(instance, "backups")
	if err := os.Rename(dir, dir+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	w := editorRequest(b, token, "GET", editorPrefix+"export", nil)
	if w.Code != 503 || strings.Contains(w.Body.String(), testSaveUID) {
		t.Fatal("backup failure returned a successful archive")
	}
}

func TestSaveEditorModifyRequiresExplicitTargetAndPreservesBody(t *testing.T) {
	var calls atomic.Int32
	body := []byte(`{"userId":9007199254740993,"revision":"old","rank":17,"amount":1.234567890123456789}`)
	b, token, _, _ := editorFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		got, _ := io.ReadAll(r.Body)
		if !bytes.Equal(got, body) || r.URL.Query().Get("userId") != testSaveUID {
			t.Error("edit target or body changed")
		}
		w.WriteHeader(409)
		w.Write([]byte(`{"ok":false,"error":"save changed"}`))
	})
	for _, invalid := range []string{`{}`, `{"userId":0}`, `{"userId":1.5}`, `{"userId":1} {}`} {
		w := editorRequest(b, token, "POST", editorPrefix+"modify", []byte(invalid))
		if w.Code != 400 {
			t.Fatalf("invalid target accepted: %s", invalid)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid edit reached upstream")
	}
	w := editorRequest(b, token, "POST", editorPrefix+"modify?userId="+testSaveUID, body)
	if w.Code != 409 || calls.Load() != 1 {
		t.Fatal("upstream conflict not preserved")
	}
	w = editorRequest(b, token, "POST", editorPrefix+"import", body)
	if w.Code != 400 {
		t.Fatal("import accepted without target")
	}
}

func TestSaveEditorRejectsAmbiguousAccountQuery(t *testing.T) {
	var calls atomic.Int32
	b, token, _, _ := editorFixture(t, func(w http.ResponseWriter, r *http.Request) { calls.Add(1) })
	for _, query := range []string{"userId=", "userId=1&userId=2", "userId=01", "userId=-1"} {
		if editorRequest(b, token, "GET", editorPrefix+"export?"+query, nil).Code != 400 {
			t.Fatal("ambiguous account query accepted")
		}
	}
	if calls.Load() != 0 {
		t.Fatal("ambiguous request reached upstream")
	}
}

func TestSaveEditorMasterAndNamesStayInsideTheirRoots(t *testing.T) {
	b, token, instance, master := editorFixture(t, func(w http.ResponseWriter, r *http.Request) { t.Error("file route reached upstream") })
	w := editorRequest(b, token, "GET", editorPrefix+"master/MasterItem.json", nil)
	if w.Code != 200 {
		t.Fatal("master read unavailable")
	}
	for _, path := range []string{"master/../secret.json", "master/config.android-test.yaml", "master/MasterItem.json/extra"} {
		if editorRequest(b, token, "GET", editorPrefix+path, nil).Code != 400 {
			t.Fatal("invalid master path accepted")
		}
	}
	for _, body := range []string{`{"lang":"../../private","json":"{}"}`, `{"lang":"ja","json":"[]"}`, `{"lang":"ja","json":"null"}`} {
		if editorRequest(b, token, "POST", editorPrefix+"names", []byte(body)).Code != 400 {
			t.Fatal("invalid dictionary accepted")
		}
	}
	body := []byte(`{"lang":"zh-CN","json":"{\"item\":{\"1\":\"测试\"}}"}`)
	if editorRequest(b, token, "POST", editorPrefix+"names", body).Code != 200 {
		t.Fatal("dictionary write failed")
	}
	w = editorRequest(b, token, "GET", editorPrefix+"names", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "zh-CN") {
		t.Fatal("dictionary not persisted")
	}
	if _, err := os.Stat(filepath.Join(instance, "state", "names", "zh-CN.json")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(master, "MasterItem.json"))
	if err != nil || string(raw) != `{"items":[]}` {
		t.Fatal("master changed")
	}
}

func TestSaveEditorSymlinkEscapeFailsWithoutReadingOutside(t *testing.T) {
	b, token, _, master := editorFixture(t, func(w http.ResponseWriter, r *http.Request) {})
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("outside-secret-fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(master, "MasterEscape.json")); err != nil {
		t.Skip("OS cannot create symlinks for this fixture")
	}
	w := editorRequest(b, token, "GET", editorPrefix+"master/MasterEscape.json", nil)
	if w.Code != 404 || strings.Contains(w.Body.String(), "outside-secret-fixture") {
		t.Fatal("master symlink escaped configured root")
	}
}
