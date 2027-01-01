package sdkgateway

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSingleWriterLockAndCleanRestart(t *testing.T) {
	g, settings := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, false, Options{})
	if other, err := New(settings, Options{Now: g.now}); err == nil {
		_ = other.Close()
		t.Fatal("a second gateway obtained the same registry writer lease")
	}
	_ = g.Close()
	other, err := New(settings, Options{Now: g.now})
	if err != nil {
		t.Fatal("clean shutdown did not release the registry lease")
	}
	_ = other.Close()
}

func TestRegistryInodeReplacementFailsClosedAndPreservesForeignFile(t *testing.T) {
	g, settings := fixtureGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("poisoned registry reached upstream") }, false, Options{})
	key := testKey(t)
	uuid := initializeDevice(t, g, "inode-fixture", "inode-fresh", key)
	foreign := filepath.Join(settings.instanceRoot, "state", "replacement-fixture.json")
	const contents = "foreign fixture must remain unchanged"
	if os.WriteFile(foreign, []byte(contents), 0600) != nil || os.Rename(foreign, filepath.Join(settings.instanceRoot, filepath.FromSlash(registryFile))) != nil {
		t.Fatal("cannot simulate isolated registry inode replacement")
	}
	for _, nonce := range []string{"inode-first", "inode-second"} {
		if got := serve(g, signedRequest(t, g, "POST", "/v1.0/auth/authorize", nil, nonce, uuid, key)); got.Code != 503 {
			t.Error("uncertain registry state issued a success")
		}
	}
	actual, _ := os.ReadFile(filepath.Join(settings.instanceRoot, filepath.FromSlash(registryFile)))
	if string(actual) != contents {
		t.Error("gateway overwrote the foreign registry inode")
	}
}

func TestUnknownRegistryFilesAndChangedSignerAreNeverAdopted(t *testing.T) {
	g, settings := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, false, Options{})
	_ = g.Close()
	changed := settings
	changed.ConsumerSecret = strings.Repeat("b", 64)
	if other, err := New(changed, Options{}); err == nil {
		_ = other.Close()
		t.Error("existing public-key registry silently adopted a different signer secret")
	}
	unknown := filepath.Join(settings.instanceRoot, "state", "sdk-gateway", "unknown.fixture")
	if err := os.WriteFile(unknown, []byte("preserve unknown file"), 0600); err != nil {
		t.Fatal(err)
	}
	if other, err := New(settings, Options{}); err == nil {
		_ = other.Close()
		t.Error("unknown registry contents were silently accepted")
	}
	actual, _ := os.ReadFile(unknown)
	if string(actual) != "preserve unknown file" {
		t.Error("unknown registry file was removed")
	}
}

func TestPrivateSettingsRequireEnabledMarkerFingerprintAndExactOrigins(t *testing.T) {
	for name, change := range map[string]func(*Settings){
		"disabled":             func(s *Settings) { s.Enabled = false },
		"original package":     func(s *Settings) { s.PackageName = "com.heavenburnsred" },
		"wrong instance":       func(s *Settings) { s.InstanceID = strings.Repeat("b", 32) },
		"invalid metadata":     func(s *Settings) { s.ClientFingerprint.MetadataVersion = 0 },
		"external upstream":    func(s *Settings) { s.LilypadOrigin = "http://192.0.2.10:18443" },
		"swapped ports":        func(s *Settings) { s.ServerURL, s.LilypadOrigin = s.LilypadOrigin, s.ServerURL },
		"unknown short secret": func(s *Settings) { s.ConsumerSecret = "short" },
		"uppercase secret":     func(s *Settings) { s.ConsumerSecret = strings.Repeat("A", 64) },
		"entry-only config":    func(s *Settings) { s.Config = nil },
	} {
		t.Run(name, func(t *testing.T) {
			settings := fixtureSettings(t, "http://127.0.0.1:18443", false)
			change(&settings)
			path := filepath.Join(settings.instanceRoot, "private", "sdk-gateway.json")
			writeJSONFile(t, path, settings)
			if _, err := LoadSettings(path, filepath.Join(settings.instanceRoot, "lilypad", "config.android-test.yaml"), "127.0.0.1:18767", "http://127.0.0.1:18443"); err == nil {
				t.Error("unsafe/incomplete settings were accepted")
			}
		})
	}
	settings := fixtureSettings(t, "http://127.0.0.1:18443", false)
	markerPath := filepath.Join(settings.instanceRoot, "instance.json")
	marker, _ := os.ReadFile(markerPath)
	marker = bytes.Replace(marker, []byte(`"containsImportedAccounts":false`), []byte(`"containsImportedAccounts":true`), 1)
	if err := os.WriteFile(markerPath, marker, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSettings(filepath.Join(settings.instanceRoot, "private", "sdk-gateway.json"), filepath.Join(settings.instanceRoot, "lilypad", "config.android-test.yaml"), "127.0.0.1:18767", "http://127.0.0.1:18443"); err == nil {
		t.Error("an imported-account instance enabled the SDK prototype")
	}
}

func TestPrivateSettingsAndRegistryRejectSymlinks(t *testing.T) {
	settings := fixtureSettings(t, "http://127.0.0.1:18443", false)
	privatePath := filepath.Join(settings.instanceRoot, "private", "sdk-gateway.json")
	target := filepath.Join(t.TempDir(), "external-private-fixture.json")
	data, _ := os.ReadFile(privatePath)
	if err := os.WriteFile(target, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(privatePath, privatePath+".preserved-fixture"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, privatePath); err != nil {
		t.Skip("this Windows process cannot create the symlink fixture")
	}
	if _, err := LoadSettings(privatePath, filepath.Join(settings.instanceRoot, "lilypad", "config.android-test.yaml"), "127.0.0.1:18767", "http://127.0.0.1:18443"); err == nil {
		t.Error("SDK private file symlink was followed")
	}
	actual, _ := os.ReadFile(target)
	if !bytes.Equal(actual, data) {
		t.Error("external symlink target was changed")
	}
}
