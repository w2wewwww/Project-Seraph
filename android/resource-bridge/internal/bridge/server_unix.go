//go:build linux || android

package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
)

type Server struct {
	config Config
	roots  *sources
}

func CheckRuntime(string) error {
	if os.Geteuid() != 0 {
		return errors.New("resource daemon must run as root; clients do not need root")
	}
	return nil
}

func LoadRuntimeConfig(configPath string) (Config, error) {
	fd, err := syscall.Open(configPath, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Config{}, err
	}
	f := os.NewFile(uintptr(fd), "resource-daemon-config")
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Config{}, err
	}
	// Validate the open descriptor and decode that same descriptor. A path
	// replacement after validation cannot substitute another configuration.
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || !st.Mode().IsRegular() || owner.Uid != 0 || st.Mode().Perm()&0022 != 0 {
		return Config{}, errors.New("config must be a root-owned regular file without group/other write permission")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxConfigLen+1))
	if err != nil {
		return Config{}, err
	}
	return DecodeConfig(data)
}

func NewServer(config Config) (*Server, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	roots, err := openSources(config.SourceFilesRoot)
	if err != nil {
		return nil, err
	}
	return &Server{config: config, roots: roots}, nil
}

func (s *Server) Close() {
	s.roots.Close()
}

func (s *Server) Serve(ctx context.Context) error {
	listener, err := net.ListenUnix("unixpacket", &net.UnixAddr{Name: s.config.SocketName, Net: "unixpacket"})
	if err != nil {
		return err
	}
	defer listener.Close()
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			listener.Close()
		case <-stopWatch:
		}
	}()
	capacity := make(chan struct{}, s.config.MaxClients)
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case capacity <- struct{}{}:
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { <-capacity }()
				defer conn.Close()
				if err := s.serveOnce(conn); err != nil {
					log.Printf("resource request failed: %v", err)
				}
			}()
		default:
			conn.SetWriteDeadline(time.Now().Add(s.config.Timeout()))
			writeResponse(conn, Response{Status: Busy}, nil)
			conn.Close()
		}
	}
}

func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var sockErr error
	if err := raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if sockErr != nil {
		return 0, sockErr
	}
	if cred == nil || cred.Pid <= 0 {
		return 0, errors.New("missing kernel peer credentials")
	}
	return cred.Uid, nil
}

func (s *Server) serveOnce(conn *net.UnixConn) error {
	if err := conn.SetDeadline(time.Now().Add(s.config.Timeout())); err != nil {
		return err
	}
	uid, err := peerUID(conn)
	if err != nil || int64(uid) != s.config.AllowedUID {
		return writeResponse(conn, Response{Status: Unauthorized}, nil)
	}
	requestBuf := make([]byte, MaxRequestLen)
	// Reject incoming descriptors and close any that the kernel delivers. Clients
	// may ask for a resource but cannot inject a file or storage root into daemon.
	controlBuf := make([]byte, syscall.CmsgSpace(16*4))
	n, controlN, flags, _, err := conn.ReadMsgUnix(requestBuf, controlBuf)
	if controlN > 0 {
		closeReceivedRights(controlBuf[:controlN])
	}
	if err != nil {
		return err
	}
	if controlN != 0 || flags&(syscall.MSG_TRUNC|syscall.MSG_CTRUNC) != 0 {
		return writeResponse(conn, Response{Status: InvalidRequest}, nil)
	}
	req, err := DecodeRequest(requestBuf[:n])
	if err != nil {
		return writeResponse(conn, Response{Status: InvalidRequest, Kind: req.Kind, ID: req.ID}, nil)
	}
	if req.Kind != UnityBundle && req.Kind != Sound {
		return writeResponse(conn, Response{Status: UnsupportedKind, Kind: req.Kind, ID: req.ID}, nil)
	}
	payload, status, err := s.roots.Open(req.Kind, req.Path)
	if err != nil {
		return writeResponse(conn, Response{Status: status, Kind: req.Kind, ID: req.ID}, nil)
	}
	defer payload.File.Close()
	return writeResponse(conn, Response{Status: OK, Kind: req.Kind, ID: req.ID, Size: payload.Size, ModifiedNS: payload.ModifiedNS}, payload.File)
}

func closeReceivedRights(control []byte) {
	msgs, err := syscall.ParseSocketControlMessage(control)
	if err != nil {
		return
	}
	for _, msg := range msgs {
		if msg.Header.Level != syscall.SOL_SOCKET || msg.Header.Type != syscall.SCM_RIGHTS {
			continue
		}
		fds, err := syscall.ParseUnixRights(&msg)
		if err == nil {
			for _, fd := range fds {
				syscall.Close(fd)
			}
		}
	}
}

func writeResponse(conn *net.UnixConn, response Response, f *os.File) error {
	var control []byte
	if f != nil {
		if response.Status != OK {
			return errors.New("refuse descriptor in error response")
		}
		control = syscall.UnixRights(int(f.Fd()))
	}
	n, controlN, err := conn.WriteMsgUnix(EncodeResponse(response), control, nil)
	if err != nil {
		return err
	}
	if n != ResponseLen || controlN != len(control) {
		return fmt.Errorf("short seqpacket response")
	}
	return nil
}
