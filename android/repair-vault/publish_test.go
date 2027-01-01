package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPublishNewDirectoryUsesAtomicNoReplace(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "source"), filepath.Join(root, "destination")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "marker"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishNewDirectory(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("source still exists after atomic publish", err)
	}
	data, err := os.ReadFile(filepath.Join(dst, "marker"))
	if err != nil || string(data) != "fixture" {
		t.Fatal("published contents changed", err)
	}
}

func TestPublishNewDirectoryRejectsEmbeddedNUL(t *testing.T) {
	root := t.TempDir()
	if err := publishNewDirectory(filepath.Join(root, "source")+"\x00", filepath.Join(root, "destination")); err == nil {
		t.Fatal("NUL source accepted")
	}
}
