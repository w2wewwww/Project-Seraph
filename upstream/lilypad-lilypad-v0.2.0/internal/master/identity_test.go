package master

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestIdentityBindsLoadedFilesUntilReload(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(`{"items":[{"id":1,"label":"fixture"}]}`)
	if err := os.WriteFile(filepath.Join(dir, "MasterReward.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ignored.bin"), []byte("opaque"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	file := sha256.Sum256(raw)
	list := sha256.Sum256([]byte("MasterReward.json:" + hex.EncodeToString(file[:]) + "\n"))
	expected := hex.EncodeToString(list[:])
	if d.Fingerprint() != expected || d.FileCount() != 1 {
		t.Fatal("identity differs from exact loaded JSON")
	}
	if err = os.WriteFile(filepath.Join(dir, "MasterReward.json"), []byte(`{"items":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if d.Fingerprint() != expected {
		t.Fatal("disk replacement changed running identity")
	}
	reloaded, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Fingerprint() == expected {
		t.Fatal("reload did not adopt changed data")
	}
}
