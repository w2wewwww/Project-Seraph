//go:build linux || android

package bridge

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type Payload struct {
	File       *os.File
	Size       uint64
	ModifiedNS int64
}

type sources struct {
	unity *os.File
	sound *os.File
}

func openSources(filesRoot string) (*sources, error) {
	// The configured root is trusted operator input. Android's /storage prefix
	// can itself contain system-managed symlinks. Resolve that prefix once and
	// pin the resulting directory; every descendant is opened with NOFOLLOW.
	resolved, err := filepath.EvalSymlinks(filesRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve source root: %w", err)
	}
	rootFD, err := syscall.Open(resolved, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("open source root: %w", err)
	}
	defer syscall.Close(rootFD)
	cacheFD, err := openDirectoryAt(rootFD, "UnityCache")
	if err != nil {
		return nil, fmt.Errorf("open UnityCache: %w", err)
	}
	defer syscall.Close(cacheFD)
	unityFD, err := openDirectoryAt(cacheFD, "Shared")
	if err != nil {
		return nil, fmt.Errorf("open Shared: %w", err)
	}
	soundFD, err := openDirectoryAt(rootFD, "Sound")
	if err != nil {
		syscall.Close(unityFD)
		return nil, fmt.Errorf("open Sound: %w", err)
	}
	return &sources{unity: os.NewFile(uintptr(unityFD), "unity-payload-root"), sound: os.NewFile(uintptr(soundFD), "sound-payload-root")}, nil
}

func openDirectoryAt(parentFD int, component string) (int, error) {
	return syscall.Openat(parentFD, component, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
}

func (s *sources) Close() {
	if s.unity != nil {
		s.unity.Close()
	}
	if s.sound != nil {
		s.sound.Close()
	}
}

func (s *sources) Open(kind Kind, relative string) (*Payload, Status, error) {
	if kind != UnityBundle && kind != Sound {
		return nil, UnsupportedKind, errors.New("unsupported resource kind")
	}
	if err := ValidatePath(kind, relative); err != nil {
		return nil, InvalidRequest, err
	}
	root := s.unity
	if kind == Sound {
		root = s.sound
	}
	parts := strings.Split(relative, "/")
	parentFD := int(root.Fd())
	ownedFD := -1
	defer func() {
		if ownedFD >= 0 {
			syscall.Close(ownedFD)
		}
	}()
	for _, component := range parts[:len(parts)-1] {
		nextFD, err := openDirectoryAt(parentFD, component)
		if err != nil {
			return nil, classifyOpenError(err), err
		}
		if ownedFD >= 0 {
			syscall.Close(ownedFD)
		}
		ownedFD, parentFD = nextFD, nextFD
	}
	// NONBLOCK prevents a malicious or stale special file from blocking before
	// fstat rejects it. On a regular file it does not change pread/mmap behavior.
	fd, err := syscall.Openat(parentFD, parts[len(parts)-1], syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, classifyOpenError(err), err
	}
	f := os.NewFile(uintptr(fd), "shared-resource-payload")
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, IOError, err
	}
	if !st.Mode().IsRegular() || st.Size() < 4 {
		f.Close()
		return nil, InvalidResource, errors.New("payload is not a nonempty regular resource file")
	}
	header := make([]byte, 8)
	n, err := f.ReadAt(header, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		f.Close()
		return nil, IOError, err
	}
	if !HasPayloadSignature(kind, header[:n]) {
		f.Close()
		return nil, InvalidResource, errors.New("payload signature is outside the supported resource formats")
	}
	return &Payload{File: f, Size: uint64(st.Size()), ModifiedNS: st.ModTime().UnixNano()}, OK, nil
}

func classifyOpenError(err error) Status {
	if errors.Is(err, syscall.ENOENT) {
		return NotFound
	}
	if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) {
		return InvalidResource
	}
	if errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return Unavailable
	}
	return IOError
}
