package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func seed(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	s := filepath.Join(root, "server")
	v := filepath.Join(root, "vault")
	for _, p := range []string{"instance/private", "instance/state/sdk-gateway", "instance/lilypad", "instance/master", "pg/data/global"} {
		if e := os.MkdirAll(filepath.Join(s, p), 0700); e != nil {
			t.Fatal(e)
		}
	}
	k, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	kb := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})
	expected, e := keyDigest(kb)
	if e != nil {
		t.Fatal(e)
	}
	files := map[string][]byte{"instance/instance.json": []byte(`{"instanceId":"synthetic"}`), "instance/private/game-response-rsa.pem": kb, "instance/private/sdk-gateway.json": []byte(`{"private":"fixture"}`), "instance/private/sdk-client.json": []byte(`{"kind":"seraph-android-sdk-client","packageName":"com.heavenburnsred.seraph","enabled":true}`), "instance/state/sdk-gateway/registry.json": []byte(`{"bound":"synthetic"}`), "instance/lilypad/config.android-test.yaml": []byte("listen: \"127.0.0.1:18443\"\ndb:\n  dsn: \"synthetic-do-not-change\"\nsigning:\n  mode: \"noop\"\n  private_key_pem: \"\"\nasset:\n  version: \"6.14.0\"\n  hash: \"\"\n"), "instance/master/master.json": []byte(`{"fixture":1}`), "pg/data/PG_VERSION": []byte("18\n"), "pg/data/global/pg_control": []byte("synthetic-pg-control"), "pg/data/current-user-state": []byte("newest-progress")}
	for p, b := range files {
		if e := os.WriteFile(filepath.Join(s, p), b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	return s, v, expected
}
func TestCheckpointRestoreAndExistingDatabaseNeverReverted(t *testing.T) {
	s, v, key := seed(t)
	m, e := checkpoint(s, v, os.Geteuid(), key)
	if e != nil {
		t.Fatal(e)
	}
	if m.FileCount < 8 {
		t.Fatal("incomplete snapshot")
	}
	if _, e = loadMeta(v, key); e != nil {
		t.Fatal(e)
	}
	target := filepath.Join(t.TempDir(), "restored-server")
	done, e := restore(target, v, os.Geteuid(), key)
	if e != nil || !done {
		t.Fatalf("restore=%t error=%v", done, e)
	}
	a, _ := os.ReadFile(filepath.Join(s, "pg/data/current-user-state"))
	b, _ := os.ReadFile(filepath.Join(target, "pg/data/current-user-state"))
	if string(a) != string(b) {
		t.Fatal("database payload changed")
	}
	if e = os.WriteFile(filepath.Join(target, "pg/data/current-user-state"), []byte("progress-after-checkpoint"), 0600); e != nil {
		t.Fatal(e)
	}
	done, e = restore(target, v, os.Geteuid(), key)
	if e != nil || done {
		t.Fatal("existing DB must be preserved")
	}
	b, _ = os.ReadFile(filepath.Join(target, "pg/data/current-user-state"))
	if string(b) != "progress-after-checkpoint" {
		t.Fatal("new progress reverted")
	}
	if e = apply(target, v, os.Geteuid(), -1, key); e != nil {
		t.Fatal(e)
	}
	cfg, _ := os.ReadFile(filepath.Join(target, "instance/lilypad/config.android-test.yaml"))
	if !strings.Contains(string(cfg), "mode: \"rsa\"") || !strings.Contains(string(cfg), "synthetic-do-not-change") {
		t.Fatal("signing recovery changed DB scope")
	}
}
func TestRejectRunningDatabaseBadPairCorruptedArchiveAndPartialState(t *testing.T) {
	for _, mode := range []string{"running", "wrong-key", "corrupt-archive", "incomplete-target"} {
		t.Run(mode, func(t *testing.T) {
			s, v, key := seed(t)
			if mode == "running" {
				os.WriteFile(filepath.Join(s, "pg/data/postmaster.pid"), []byte("1234"), 0600)
				if _, e := checkpoint(s, v, os.Geteuid(), key); e == nil {
					t.Fatal("running DB snapshot accepted")
				}
				return
			}
			m, e := checkpoint(s, v, os.Geteuid(), key)
			if e != nil {
				t.Fatal(e)
			}
			target := filepath.Join(t.TempDir(), "server")
			switch mode {
			case "wrong-key":
				key = strings.Repeat("f", 64)
			case "corrupt-archive":
				os.WriteFile(filepath.Join(v, m.Archive), []byte("corrupted"), 0600)
			case "incomplete-target":
				os.Mkdir(target, 0700)
				os.WriteFile(filepath.Join(target, "foreign"), []byte("preserve"), 0600)
			}
			if _, e = restore(target, v, os.Geteuid(), key); e == nil {
				t.Fatal("unsafe restoration accepted")
			}
			if mode == "incomplete-target" {
				b, _ := os.ReadFile(filepath.Join(target, "foreign"))
				if string(b) != "preserve" {
					t.Fatal("foreign state modified")
				}
			}
		})
	}
}
func TestArchiveLinksAndTraversalNeverExtracted(t *testing.T) {
	for _, name := range []string{"payload/../../escape", "payload/instance/private/link"} {
		t.Run(name, func(t *testing.T) {
			s, v, key := seed(t)
			m, e := checkpoint(s, v, os.Geteuid(), key)
			if e != nil {
				t.Fatal(e)
			}
			f, e := os.OpenFile(filepath.Join(v, m.Archive), os.O_WRONLY|os.O_TRUNC, 0600)
			if e != nil {
				t.Fatal(e)
			}
			g := gzip.NewWriter(f)
			w := tar.NewWriter(g)
			if e = w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0600}); e != nil {
				t.Fatal(e)
			}
			w.Close()
			g.Close()
			f.Close()
			m.SHA256, _ = sum(filepath.Join(v, m.Archive))
			raw, _ := json.Marshal(m)
			os.WriteFile(filepath.Join(v, "vault.json"), raw, 0600)
			target := filepath.Join(t.TempDir(), "server")
			if _, e = restore(target, v, os.Geteuid(), key); e == nil {
				t.Fatal("unsafe archive accepted")
			}
			if _, e = os.Stat(target); !os.IsNotExist(e) {
				t.Fatal("failed archive published")
			}
		})
	}
}
func TestSignedConfigurationKeepsCredentialsAndRejectsAmbiguity(t *testing.T) {
	s, _, _ := seed(t)
	p := filepath.Join(s, "instance/lilypad/config.android-test.yaml")
	b, _ := os.ReadFile(p)
	out, e := signedConfig(b, s, resourceVersion, catalogHash)
	if e != nil || !strings.Contains(string(out), "synthetic-do-not-change") {
		t.Fatal("DB credential modified")
	}
	if _, e = signedConfig(append(b, []byte("signing:\n  mode: noop\n")...), s, resourceVersion, catalogHash); e == nil {
		t.Fatal("duplicate config accepted")
	}
}

func TestRootParentLinksAndExistingPublishTargetAreRefused(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "app")
	os.Mkdir(base, 0700)
	outside := filepath.Join(root, "outside")
	os.Mkdir(outside, 0700)
	os.Symlink(outside, filepath.Join(base, "files"))
	if safeParents(base, filepath.Join(base, "files/server"), os.Geteuid()) == nil {
		t.Fatal("Root followed app directory link")
	}
	src := filepath.Join(root, "source")
	dst := filepath.Join(root, "destination")
	os.Mkdir(src, 0700)
	os.Mkdir(dst, 0700)
	os.WriteFile(filepath.Join(dst, "preserve"), []byte("unchanged"), 0600)
	if publishNewDirectory(src, dst) == nil {
		t.Fatal("atomic publish replaced existing directory")
	}
	b, _ := os.ReadFile(filepath.Join(dst, "preserve"))
	if string(b) != "unchanged" {
		t.Fatal("existing destination changed")
	}
}
