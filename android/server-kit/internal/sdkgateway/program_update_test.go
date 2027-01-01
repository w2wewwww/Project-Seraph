package sdkgateway

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func unknownClientFingerprint() ClientFingerprint {
	return ClientFingerprint{VersionName: "2027.1-beta+2", VersionCode: 9001, MetadataVersion: 32,
		Il2cppBuildID: strings.Repeat("ab", 32), Il2cppSHA256: strings.Repeat("c", 64), MetadataSHA256: strings.Repeat("d", 64)}
}

func TestClientFingerprintUsesFormatRatherThanReleaseAllowlist(t *testing.T) {
	for _, fingerprint := range append(verifiedClientFingerprints(), unknownClientFingerprint()) {
		if !validClientFingerprint(fingerprint) {
			t.Fatal("valid installed descriptor rejected")
		}
	}
	for name, mutate := range map[string]func(*ClientFingerprint){
		"path":         func(f *ClientFingerprint) { f.VersionName = "../client" },
		"empty":        func(f *ClientFingerprint) { f.VersionName = "" },
		"zero code":    func(f *ClientFingerprint) { f.VersionCode = 0 },
		"metadata":     func(f *ClientFingerprint) { f.MetadataVersion = 0 },
		"odd build id": func(f *ClientFingerprint) { f.Il2cppBuildID = "abcdef123" },
		"hash":         func(f *ClientFingerprint) { f.MetadataSHA256 = "missing" },
	} {
		t.Run(name, func(t *testing.T) {
			fingerprint := unknownClientFingerprint()
			mutate(&fingerprint)
			if validClientFingerprint(fingerprint) {
				t.Fatal("malformed descriptor accepted")
			}
		})
	}
}

func TestUnregisteredClientAcceptsLegacyOrStaleMarker(t *testing.T) {
	settings := fixtureSettings(t, "http://127.0.0.1:18443", false)
	settings.ClientFingerprint = unknownClientFingerprint()
	config := filepath.Join(settings.instanceRoot, "private", "sdk-gateway.json")
	writeJSONFile(t, config, settings)
	load := func() (Settings, error) {
		return LoadSettings(config, filepath.Join(settings.instanceRoot, "lilypad", "config.android-test.yaml"), "127.0.0.1:18767", settings.LilypadOrigin)
	}
	markerPath := filepath.Join(settings.instanceRoot, "instance.json")
	body, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatal(err)
	}
	var marker map[string]any
	if json.Unmarshal(body, &marker) != nil {
		t.Fatal("invalid fixture marker")
	}
	masterVersion := marker["assetVersion"]
	for _, fingerprint := range []any{nil, VerifiedClientFingerprint(), settings.ClientFingerprint} {
		if fingerprint == nil {
			delete(marker, "clientFingerprint")
		} else {
			marker["clientFingerprint"] = fingerprint
		}
		writeJSONFile(t, markerPath, marker)
		if _, err := load(); err != nil {
			t.Fatal("valid marker must not bind a client version:", err)
		}
		if marker["assetVersion"] != masterVersion {
			t.Fatal("client change relabeled master data")
		}
	}
	invalid := unknownClientFingerprint()
	invalid.Il2cppSHA256 = "broken"
	marker["clientFingerprint"] = invalid
	writeJSONFile(t, markerPath, marker)
	if _, err := load(); err == nil {
		t.Fatal("malformed marker accepted")
	}
}

func TestClientChangesBothWaysPreserveKeysAliasesAndReplayState(t *testing.T) {
	g, settings := fixtureGateway(t, func(http.ResponseWriter, *http.Request) {}, false, Options{})
	key := testKey(t)
	uuid := initializeDevice(t, g, "program-upgrade-device", "program-upgrade-init", key)
	if got := serve(g, signedRequest(t, g, "POST", "/v1.0/auth/authorize", nil, "program-before", uuid, key)); got.Code != 200 {
		t.Fatal("initial device signature rejected")
	}
	next := g.registry.state
	next.Devices[0].Aliases = []string{"lilypad-" + strings.Repeat("b", 32)}
	if err := g.registry.commit(next); err != nil {
		t.Fatal(err)
	}
	before := g.registry.state
	now := g.now
	_ = g.Close()
	for _, fingerprint := range []ClientFingerprint{unknownClientFingerprint(), verifiedClientFingerprints()[1], VerifiedClientFingerprint()} {
		settings.ClientFingerprint = fingerprint
		updated, err := New(settings, Options{Now: now})
		if err != nil {
			t.Fatal(err)
		}
		want := before
		want.Fingerprint = fingerprint
		if !reflect.DeepEqual(updated.registry.state, want) {
			t.Fatal("client change altered device, alias, replay or clock state")
		}
		if got := serve(updated, signedRequest(t, updated, "POST", "/v1.0/auth/authorize", nil, "program-before", uuid, key)); got.Code == 200 {
			t.Fatal("client change discarded replay protection")
		}
		if got := serve(updated, signedRequest(t, updated, "POST", "/v1.0/auth/authorize", nil, "after-"+fingerprint.VersionName, uuid, key)); got.Code != 200 {
			t.Fatal("existing key cannot authenticate after client change")
		}
		before = updated.registry.state
		_ = updated.Close()
	}
	file := filepath.Join(settings.instanceRoot, filepath.FromSlash(registryFile))
	preserved, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Settings){
		"malformed fingerprint": func(s *Settings) { s.ClientFingerprint.Il2cppSHA256 = "broken" },
		"foreign signer":        func(s *Settings) { s.ConsumerSecret = strings.Repeat("b", 64) },
		"foreign instance":      func(s *Settings) { s.InstanceID = strings.Repeat("b", 32) },
		"foreign consumer":      func(s *Settings) { s.ConsumerKey = "another-public-consumer" },
		"official package":      func(s *Settings) { s.PackageName = "com.heavenburnsred" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := settings
			change(&changed)
			if foreign, err := New(changed, Options{}); err == nil {
				_ = foreign.Close()
				t.Fatal("unrelated registry adopted")
			}
			after, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(after, preserved) {
				t.Fatal("rejected transition changed the registry")
			}
		})
	}
	if restarted, err := New(settings, Options{Now: now}); err != nil {
		t.Fatal("upgraded registry cannot restart")
	} else {
		_ = restarted.Close()
	}
}
