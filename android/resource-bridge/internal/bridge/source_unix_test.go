//go:build linux || android

package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func fixtureSources(t *testing.T) (*sources, string) {
	t.Helper()
	root := t.TempDir()
	unityFile := filepath.Join(root, "UnityCache", "Shared", filepath.FromSlash(unityPath))
	if err := os.MkdirAll(filepath.Dir(unityFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "Sound"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unityFile, []byte("UnityFS\x00fixture bundle payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Sound", soundPath), []byte("@UTFfixture sound payload"), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := openSources(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, root
}

func TestPayloadDescriptorCannotWriteOrMapSharedWritable(t *testing.T) {
	s, _ := fixtureSources(t)
	for _, req := range []Request{{Kind: UnityBundle, Path: unityPath}, {Kind: Sound, Path: soundPath}} {
		p, status, err := s.Open(req.Kind, req.Path)
		if err != nil || status != OK {
			t.Fatalf("open kind=%d status=%s err=%v", req.Kind, status, err)
		}
		fd := int(p.File.Fd())
		if _, err := syscall.Write(fd, []byte("write")); !errors.Is(err, syscall.EBADF) {
			t.Fatalf("write through readonly descriptor error=%v", err)
		}
		mapped, err := syscall.Mmap(fd, 0, int(p.Size), syscall.PROT_READ, syscall.MAP_SHARED)
		if err != nil {
			t.Fatalf("readonly mmap: %v", err)
		}
		if !HasPayloadSignature(req.Kind, mapped) {
			t.Fatal("readonly mmap did not contain resource signature")
		}
		syscall.Munmap(mapped)
		if mapped, err := syscall.Mmap(fd, 0, int(p.Size), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED); err == nil {
			syscall.Munmap(mapped)
			t.Fatal("readonly descriptor admitted shared writable mapping")
		}
		buf := make([]byte, 4)
		if _, err := p.File.ReadAt(buf, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := p.File.Seek(0, 0); err != nil {
			t.Fatalf("seek failed: %v", err)
		}
		p.File.Close()
	}
}

func TestNoSymlinkTraversalOrMetadataExposure(t *testing.T) {
	s, root := fixtureSources(t)
	outside := filepath.Join(t.TempDir(), "resource")
	if err := os.WriteFile(outside, []byte("UnityFS\x00outside payload"), 0600); err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(root, "UnityCache", "Shared", filepath.FromSlash(unityPath))
	if err := os.Remove(filePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filePath); err != nil {
		t.Fatal(err)
	}
	if p, status, err := s.Open(UnityBundle, unityPath); p != nil || err == nil || status != InvalidResource {
		t.Fatalf("symlink payload accepted: status=%s err=%v", status, err)
	}
	if p, status, err := s.Open(UnityBundle, filepath.ToSlash(filepath.Dir(unityPath))+"/__info"); p != nil || err == nil || status != InvalidRequest {
		t.Fatalf("metadata accepted: status=%s err=%v", status, err)
	}
	if p, _, err := s.Open(Sound, "_bcdb0_"); p != nil || err == nil {
		t.Fatal("save file admitted")
	}

	parent := filepath.Dir(filePath)
	if err := os.RemoveAll(parent); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), parent); err != nil {
		t.Fatal(err)
	}
	if p, status, err := s.Open(UnityBundle, unityPath); p != nil || err == nil || status != InvalidResource {
		t.Fatalf("symlink directory accepted: status=%s err=%v", status, err)
	}
}

func TestPayloadFormatAndSpecialFilesRejected(t *testing.T) {
	s, root := fixtureSources(t)
	soundFile := filepath.Join(root, "Sound", soundPath)
	if err := os.WriteFile(soundFile, []byte("SQLite format 3\x00save"), 0600); err != nil {
		t.Fatal(err)
	}
	if p, status, err := s.Open(Sound, soundPath); p != nil || err == nil || status != InvalidResource {
		t.Fatalf("nonresource content accepted: status=%s err=%v", status, err)
	}
	if err := os.Remove(soundFile); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(soundFile, 0600); err != nil {
		t.Fatal(err)
	}
	finished := make(chan Status, 1)
	go func() {
		p, status, _ := s.Open(Sound, soundPath)
		if p != nil {
			p.File.Close()
		}
		finished <- status
	}()
	select {
	case status := <-finished:
		if status != InvalidResource {
			t.Fatalf("FIFO status=%s", status)
		}
	case <-time.After(time.Second):
		t.Fatal("special file blocked the daemon")
	}
	if err := os.Remove(soundFile); err != nil {
		t.Fatal(err)
	}
	if p, status, err := s.Open(Sound, soundPath); p != nil || err == nil || status != NotFound {
		t.Fatalf("missing resource status=%s err=%v", status, err)
	}
}

func TestOpenDescriptorSurvivesSourceUnlink(t *testing.T) {
	s, root := fixtureSources(t)
	p, status, err := s.Open(Sound, soundPath)
	if err != nil || status != OK {
		t.Fatal(err)
	}
	defer p.File.Close()
	if err := os.Remove(filepath.Join(root, "Sound", soundPath)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := p.File.ReadAt(buf, 0); err != nil || !bytes.Equal(buf, []byte("@UTF")) {
		t.Fatalf("open FD lost payload after unlink: %q err=%v", buf, err)
	}
}

func TestRuntimeConfigRejectsSymlinkOrUntrustedFile(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "bridge.json")
	data, _ := json.Marshal(validConfig())
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadRuntimeConfig(configPath)
	if os.Geteuid() == 0 && err != nil {
		t.Fatalf("root-owned protected configuration refused: %v", err)
	}
	if os.Geteuid() != 0 && err == nil {
		t.Fatal("configuration owned by a client UID accepted")
	}
	alias := configPath + ".link"
	if err := os.Symlink(configPath, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRuntimeConfig(alias); err == nil {
		t.Fatal("symlink configuration accepted")
	}
	if err := os.Chmod(configPath, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRuntimeConfig(configPath); err == nil {
		t.Fatal("writable configuration accepted")
	}
}
