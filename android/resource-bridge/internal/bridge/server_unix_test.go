//go:build linux || android

package bridge

import (
	"bytes"
	"net"
	"os"
	"syscall"
	"testing"
	"time"
)

func fixtureSocketPair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	var pair [2]*net.UnixConn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "resource-fixture-socket")
		conn, err := net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		pair[i] = conn.(*net.UnixConn)
		t.Cleanup(func() { pair[i].Close() })
	}
	return pair[0], pair[1]
}

func fixtureExchange(t *testing.T, server *Server, data, control []byte) (Response, []int) {
	t.Helper()
	serverConn, clientConn := fixtureSocketPair(t)
	clientConn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := clientConn.WriteMsgUnix(data, control, nil); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { finished <- server.serveOnce(serverConn) }()
	buf := make([]byte, ResponseLen)
	oob := make([]byte, syscall.CmsgSpace(4))
	n, controlN, flags, _, err := clientConn.ReadMsgUnix(buf, oob)
	if err != nil {
		t.Fatal(err)
	}
	if flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 {
		t.Fatalf("truncated response flags=%d", flags)
	}
	response, err := DecodeResponse(buf[:n])
	if err != nil {
		t.Fatal(err)
	}
	var received []int
	if controlN > 0 {
		messages, err := syscall.ParseSocketControlMessage(oob[:controlN])
		if err != nil {
			t.Fatal(err)
		}
		for _, msg := range messages {
			fds, err := syscall.ParseUnixRights(&msg)
			if err != nil {
				t.Fatal(err)
			}
			received = append(received, fds...)
		}
	}
	t.Cleanup(func() {
		for _, fd := range received {
			syscall.Close(fd)
		}
	})
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	return response, received
}

func TestKernelPeerUIDAndDescriptorTransfer(t *testing.T) {
	roots, _ := fixtureSources(t)
	// The test uses its own UID, including UID 0 in root-run CI. Production
	// NewServer/DecodeConfig still reject UID 0 as a configured client.
	cfg := validConfig()
	cfg.AllowedUID = int64(os.Getuid())
	server := &Server{config: cfg, roots: roots}
	request := Request{Kind: Sound, ID: 42, Path: soundPath}
	data, _ := EncodeRequest(request)
	response, fds := fixtureExchange(t, server, data, nil)
	if response.Status != OK || response.Kind != Sound || response.ID != 42 || len(fds) != 1 {
		t.Fatalf("descriptor response=%+v fd_count=%d", response, len(fds))
	}
	buf := make([]byte, 4)
	if n, err := syscall.Pread(fds[0], buf, 0); err != nil || n != 4 || !bytes.Equal(buf, []byte("@UTF")) {
		t.Fatalf("received FD read=%q err=%v", buf, err)
	}
	if _, err := syscall.Write(fds[0], []byte("write")); err != syscall.EBADF {
		t.Fatalf("received FD was not readonly: %v", err)
	}
	if mapped, err := syscall.Mmap(fds[0], 0, int(response.Size), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED); err == nil {
		syscall.Munmap(mapped)
		t.Fatal("transferred FD admitted shared writable mmap")
	}

	server.config.AllowedUID = int64(os.Getuid()) + 1
	response, fds = fixtureExchange(t, server, data, nil)
	if response.Status != Unauthorized || len(fds) != 0 {
		t.Fatalf("wrong UID admitted: response=%+v fd_count=%d", response, len(fds))
	}
}

func TestMalformedOrIncomingFDRequestReturnsNoDescriptor(t *testing.T) {
	roots, _ := fixtureSources(t)
	cfg := validConfig()
	cfg.AllowedUID = int64(os.Getuid())
	server := &Server{config: cfg, roots: roots}
	data, _ := EncodeRequest(Request{Kind: Sound, ID: 7, Path: soundPath})
	for _, bad := range [][]byte{[]byte("not a request"), append(bytes.Clone(data), 0), bytes.Repeat([]byte{'x'}, MaxRequestLen+32)} {
		response, fds := fixtureExchange(t, server, bad, nil)
		if response.Status != InvalidRequest || len(fds) != 0 {
			t.Fatalf("bad request response=%+v fd_count=%d", response, len(fds))
		}
	}
	f, err := os.CreateTemp(t.TempDir(), "injected-fd")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	response, fds := fixtureExchange(t, server, data, syscall.UnixRights(int(f.Fd())))
	if response.Status != InvalidRequest || len(fds) != 0 {
		t.Fatalf("incoming FD admitted: response=%+v fd_count=%d", response, len(fds))
	}
}
