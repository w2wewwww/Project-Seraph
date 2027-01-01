package mastersync

import (
	"encoding/binary"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type catalogFixture struct{ b []byte }

func (f *catalogFixture) words(v ...uint32) uint32 {
	off := uint32(len(f.b))
	for _, n := range v {
		f.b = binary.LittleEndian.AppendUint32(f.b, n)
	}
	return off
}
func (f *catalogFixture) text(s string) uint32 {
	f.words(uint32(len(s)))
	off := uint32(len(f.b))
	f.b = append(f.b, s...)
	return off
}
func (f *catalogFixture) declared(s string) uint32 { return f.words(nullOffset, f.text(s)) }
func (f *catalogFixture) array(v ...uint32) uint32 { f.words(uint32(len(v) * 4)); return f.words(v...) }
func syntheticCatalog(owners, locations int, duplicate bool) []byte {
	f := catalogFixture{b: make([]byte, 32)}
	binary.LittleEndian.PutUint32(f.b, 0x0de38942)
	binary.LittleEndian.PutUint32(f.b[4:], 2)
	deps := []uint32{}
	for i := 0; i < owners; i++ {
		hash := strings.Repeat(string(rune('a'+i)), 32)
		hashAt := uint32(len(f.b))
		for j := 0; j < 16; j++ {
			f.b = append(f.b, byte(0xaa+i*0x11))
		}
		opts := f.words(hashAt, 0, 1, 128, 0)
		extra := f.words(f.declared(bundleOptions), opts)
		dep := f.words(nullOffset, f.text("https://assets/release_8/Android/"+hash+".bundle"), f.text(bundleProvider), nullOffset, nullOffset, extra, f.declared(bundleType))
		deps = append(deps, dep)
	}
	if duplicate && len(deps) > 0 {
		deps = append(deps, deps[0])
	}
	name := f.text("MasterSynthetic")
	location := f.words(name, f.text("Assets/Excel/MasterBin/MasterSynthetic.bytes"), nullOffset, f.array(deps...), nullOffset, nullOffset, f.declared("UnityEngine.TextAsset"))
	rootLocations := []uint32{}
	for i := 0; i < locations; i++ {
		rootLocations = append(rootLocations, location)
	}
	key := f.words(f.declared("System.String"), f.words(name, 0))
	keys := f.array(key, f.array(rootLocations...))
	binary.LittleEndian.PutUint32(f.b[8:], keys)
	return f.b
}
func TestCatalogRequiresOneLocationAndOneOwnerBundle(t *testing.T) {
	tables, err := ParseCatalog(syntheticCatalog(1, 1, false))
	if err != nil || len(tables) != 1 || tables[0].Name != "MasterSynthetic" {
		t.Fatalf("synthetic catalog: %v %v", tables, err)
	}
	for _, tc := range []struct {
		owners, locations int
		duplicate         bool
		reason            string
	}{{0, 1, false, "owner-bundle-ambiguous"}, {2, 1, false, "owner-bundle-ambiguous"}, {1, 2, false, "location-ambiguous"}, {1, 1, true, "cycle-or-duplicate"}} {
		if _, err := ParseCatalog(syntheticCatalog(tc.owners, tc.locations, tc.duplicate)); err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Fatalf("expected %s, got %v", tc.reason, err)
		}
	}
}

func TestPublicCDNBoundaryAndRedirect(t *testing.T) {
	name := "catalog_" + strings.Repeat("a", 40) + ".hash"
	root := cdnRoots[0]
	good := root + "/future_7/Android/" + name
	u, _ := url.Parse(good)
	if !cdnURL(u) {
		t.Fatal("rejected safe nonnumeric resource label")
	}
	for _, bad := range []string{strings.Replace(good, "https:", "http:", 1), good + "?token=x", good + "#x", strings.Replace(good, ".net/", ".net:443/", 1), strings.Replace(good, "future_7", "..", 1), strings.Replace(good, "future_7", "%2e%2e", 1), strings.Replace(good, "future_7", "future_7/../other", 1), strings.Replace(good, "/prod/assets/", "/prod/assets-other/", 1), strings.Replace(good, "https://", "https://user@", 1), root + "/future_7/Android/account.db"} {
		u, _ := url.Parse(bad)
		if cdnURL(u) {
			t.Fatalf("accepted %s", bad)
		}
	}
	c := newRemote()
	defer c.client.CloseIdleConnections()
	from, _ := http.NewRequest("GET", good, nil)
	cross, _ := http.NewRequest("GET", strings.Replace(good, cdnRoots[0], cdnRoots[1], 1), nil)
	if err := c.client.CheckRedirect(cross, []*http.Request{from}); err == nil {
		t.Fatal("accepted cross-origin redirect")
	}
}
func TestBundleLocationBoundary(t *testing.T) {
	hash := strings.Repeat("a", 32)
	good := "https://assets/release_8/Android/" + hash + ".bundle"
	b, err := bundleURL(good)
	if err != nil || b.Hash != hash || b.Version != "release_8" {
		t.Fatalf("%+v %v", b, err)
	}
	for _, bad := range []string{strings.Replace(good, "https:", "http:", 1), good + "?x=1", good + "#x", strings.Replace(good, "assets/", "evil.invalid/", 1), strings.Replace(good, "release_8", "..", 1), strings.Replace(good, "Android", "iOS", 1), strings.Replace(good, hash, hash[:31], 1)} {
		if _, err = bundleURL(bad); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
func TestCatalogCountsOffsetsAndLabels(t *testing.T) {
	for n := 0; n < 128; n++ {
		raw := make([]byte, n)
		if n >= 12 {
			copy(raw, []byte{0x42, 0x89, 0xe3, 0x0d, 2, 0, 0, 0, 0xff, 0xff, 0xff, 0x7f})
		}
		if _, err := ParseCatalog(raw); err == nil {
			t.Fatalf("accepted malformed catalog %d", n)
		}
	}
	if _, err := CatalogVersion([]CatalogTable{{Name: "MasterSynthetic", Bundle: Bundle{Version: "future_a"}}, {Name: "MasterOther", Bundle: Bundle{Version: "future_b"}}}); err == nil {
		t.Fatal("accepted mixed master resource labels")
	}
}
