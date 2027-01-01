package adminbridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigRequiresIsolatedCompleteLoopbackSettings(t *testing.T) {
	valid := "listen: '127.0.0.1:18443'\ndata_dir: '../master'\ndb:\n  dsn: 'postgres://synthetic@127.0.0.1:15432/synthetic'\nconstants:\n  adminToken: 'synthetic-admin-token-for-tests'\nasset:\n  version: '6.13.0'\n"
	for name, body := range map[string]string{"valid": valid, "no-database": strings.Replace(valid, "postgres://synthetic@127.0.0.1:15432/synthetic", "", 1), "no-master": strings.Replace(valid, "../master", "", 1), "wildcard": strings.Replace(valid, "127.0.0.1:18443", "0.0.0.0:18443", 1), "multiple-documents": valid + "---\nlisten: '127.0.0.1:1'\n", "short-token": strings.Replace(valid, "synthetic-admin-token-for-tests", "tiny", 1)} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			settings, err := LoadSettings(path)
			if name == "valid" {
				if err != nil || settings.BaseURL() != "http://127.0.0.1:18443" {
					t.Fatalf("valid config rejected: %v", err)
				}
			} else if err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestUpstreamMustBeAnExplicitLoopbackOrigin(t *testing.T) {
	for _, base := range []string{"http://0.0.0.0:18443", "http://192.168.1.2:18443", "http://localhost:18443", "http://user:password@127.0.0.1:18443", "http://127.0.0.1:18443/api", "http://127.0.0.1:18443?secret=1"} {
		if _, err := New(Options{AdminToken: testAdminToken, LilypadBase: base}); err == nil {
			t.Errorf("unsafe upstream accepted: %s", base)
		}
	}
}
