//go:build linux || android

package bridge

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The optional probe is built from the production C client. This exercises both
// independent codecs and FD validation rather than treating Go roundtrips as
// evidence that the C resource provider can consume the daemon's response.
func TestNativeClientWithFixtureDaemon(t *testing.T) {
	probePath := os.Getenv("SERAPH_RESOURCE_PROBE")
	if probePath == "" {
		t.Skip("SERAPH_RESOURCE_PROBE is not set; native client executable not available")
	}
	roots, _ := fixtureSources(t)
	cfg := validConfig()
	cfg.AllowedUID = int64(os.Getuid())
	cfg.SocketName = fmt.Sprintf("@seraph.resource.test.%d.%d", os.Getpid(), time.Now().UnixNano())
	server := &Server{config: cfg, roots: roots}
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-finished; err != nil {
			t.Errorf("fixture daemon: %v", err)
		}
	})
	deadline := time.Now().Add(time.Second)
	for {
		conn, err := net.DialTimeout("unixpacket", cfg.SocketName, 50*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("fixture listener did not become ready: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	uid := strconv.Itoa(os.Getuid())
	for _, tt := range []struct {
		kind string
		path string
	}{
		{"unity", unityPath},
		{"sound", soundPath},
	} {
		output, err := exec.Command(probePath, cfg.SocketName, uid, tt.kind, tt.path).CombinedOutput()
		if err != nil || !strings.Contains(string(output), "readonly fd received:") {
			t.Fatalf("C client kind=%s err=%v output=%s", tt.kind, err, output)
		}
	}
	output, err := exec.Command(probePath, cfg.SocketName, uid, "sound", strings.Repeat("A", 32)).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "status=4") {
		t.Fatalf("C client missing resource err=%v output=%s", err, output)
	}
	output, err = exec.Command(probePath, cfg.SocketName, strconv.Itoa(os.Getuid()+1), "sound", soundPath).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "errno=13") {
		t.Fatalf("C client accepted wrong daemon UID: err=%v output=%s", err, output)
	}
}
