package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPostgresDialTarget(t *testing.T) {
	socket := filepath.Join(t.TempDir(), ".s.PGSQL.15432")
	for _, tc := range []struct {
		name, address, network, target string
		fail                           bool
	}{
		{"existing-tcp", "127.0.0.1:15432", "tcp", "127.0.0.1:15432", false},
		{"absolute-unix", "unix:" + socket, "unix", socket, false},
		{"relative-unix", "unix:relative/socket", "", "", true},
		{"empty-unix", "unix:", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			network, target, err := postgresDialTarget(tc.address)
			if (err != nil) != tc.fail || network != tc.network || target != tc.target {
				t.Fatalf("dial target = (%q, %q, %v), want (%q, %q), failure=%t", network, target, err, tc.network, tc.target, tc.fail)
			}
		})
	}
}

type syntheticProcess struct {
	finished, signaled       chan struct{}
	finishOnce, signalOnce   sync.Once
	ignoreSignal, ignoreKill bool
	signals, kills, waits    atomic.Int32
}

func syntheticChild(name string, ignoreSignal, ignoreKill bool) (*managedChild, *syntheticProcess) {
	process := &syntheticProcess{finished: make(chan struct{}), signaled: make(chan struct{}), ignoreSignal: ignoreSignal, ignoreKill: ignoreKill}
	child := observeChild(name, process, func() error {
		process.waits.Add(1)
		<-process.finished
		return nil
	})
	return child, process
}

func (process *syntheticProcess) finish() { process.finishOnce.Do(func() { close(process.finished) }) }
func (process *syntheticProcess) Signal(os.Signal) error {
	process.signals.Add(1)
	process.signalOnce.Do(func() { close(process.signaled) })
	if !process.ignoreSignal {
		process.finish()
	}
	return nil
}
func (process *syntheticProcess) Kill() error {
	process.kills.Add(1)
	if !process.ignoreKill {
		process.finish()
	}
	return nil
}

func TestChildHasOneWaitAcrossRepeatedCleanup(t *testing.T) {
	child, process := syntheticChild("game", false, false)
	defer process.finish()
	for range 2 {
		if err := terminateChild(child, time.Second, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if process.waits.Load() != 1 || process.signals.Load() != 1 || process.kills.Load() != 0 {
		t.Fatal("child was waited or signaled more than once", process.waits.Load(), process.signals.Load(), process.kills.Load())
	}
}

func TestUnresponsiveChildIsKilledAndExitConfirmed(t *testing.T) {
	child, process := syntheticChild("game", true, false)
	defer process.finish()
	if err := terminateChild(child, 5*time.Millisecond, time.Second); err != nil {
		t.Fatal(err)
	}
	if process.signals.Load() != 1 || process.kills.Load() != 1 || process.waits.Load() != 1 {
		t.Fatal("unresponsive child did not receive bounded escalation")
	}
	select {
	case <-child.done:
	default:
		t.Fatal("successful stop did not confirm exit")
	}
}

func TestChildrenReceiveStopInParallel(t *testing.T) {
	game, gameProcess := syntheticChild("game", true, false)
	admin, adminProcess := syntheticChild("admin", true, false)
	defer gameProcess.finish()
	defer adminProcess.finish()
	done := make(chan error, 1)
	go func() { done <- terminateChildren([]*managedChild{game, admin}, 2*time.Second, time.Second) }()
	for _, process := range []*syntheticProcess{gameProcess, adminProcess} {
		select {
		case <-process.signaled:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("second child was blocked behind first child's grace period")
		}
	}
	gameProcess.finish()
	adminProcess.finish()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("parallel cleanup did not complete")
	}
}

func TestHTTPReadinessRequires200AndDoesNotFollowRedirects(t *testing.T) {
	for _, code := range []int{200, 201, 204, 301, 302, 401, 404, 503} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if request.URL.Path == "/healthy" {
					writer.WriteHeader(http.StatusOK)
					return
				}
				writer.Header().Set("Location", "/healthy")
				writer.WriteHeader(code)
			}))
			defer server.Close()
			err := waitHTTP(context.Background(), server.URL, 20*time.Millisecond, nil)
			if (err == nil) != (code == http.StatusOK) {
				t.Fatalf("code=%d readiness=%v", code, err)
			}
		})
	}
}

func TestHTTPReadinessRejectsIncomplete200Response(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Length", "100")
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("short"))
	}))
	defer server.Close()
	if err := waitHTTP(context.Background(), server.URL, 20*time.Millisecond, nil); err == nil {
		t.Fatal("incomplete health response was accepted")
	}
}

func lifecycleOptions(t *testing.T, gameHealth, adminHealth string) supervisorOptions {
	t.Helper()
	return supervisorOptions{statusPath: filepath.Join(t.TempDir(), "supervisor.json"),
		gameHealth: gameHealth, adminHealth: adminHealth, readyTimeout: 50 * time.Millisecond,
		stopGrace: 5 * time.Millisecond, killWait: 20 * time.Millisecond}
}

func readLifecycleStatus(t *testing.T, path string) statusFile {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var status statusFile
	if err := json.Unmarshal(body, &status); err != nil {
		t.Fatal(err)
	}
	return status
}

func TestCancelledSupervisorNeverLaunchesChild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	options := lifecycleOptions(t, "", "")
	starts := 0
	err := supervise(ctx, options, func(name string, _ *exec.Cmd) (*managedChild, error) {
		starts++
		return nil, errors.New("unexpected start")
	})
	if err != nil || starts != 0 {
		t.Fatal("pre-cancelled supervisor launched a child", starts, err)
	}
	if status := readLifecycleStatus(t, options.statusPath); status.State != "stopped" {
		t.Fatal(status.State)
	}
}

func TestStatusPublishFailurePreventsLaunch(t *testing.T) {
	options := lifecycleOptions(t, "", "")
	options.statusPath = filepath.Join(t.TempDir(), "missing", "supervisor.json")
	notifications := 0
	options.statusPublished = func(statusFile) { notifications++ }
	starts := 0
	err := supervise(context.Background(), options, func(name string, _ *exec.Cmd) (*managedChild, error) {
		starts++
		return nil, errors.New("unexpected start")
	})
	if err == nil || starts != 0 || notifications != 0 {
		t.Fatal("failed status publication launched a child or announced success", starts, notifications, err)
	}
}

func TestCancellationDuringGameReadinessNeverStartsAdmin(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		cancel()
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	options := lifecycleOptions(t, server.URL, server.URL)
	var starts []string
	err := supervise(ctx, options, func(name string, _ *exec.Cmd) (*managedChild, error) {
		starts = append(starts, name)
		child, _ := syntheticChild(name, false, false)
		return child, nil
	})
	if err != nil || len(starts) != 1 || starts[0] != "game" {
		t.Fatal("cancelled startup continued", starts, err)
	}
	if status := readLifecycleStatus(t, options.statusPath); status.State != "stopped" {
		t.Fatal("cancelled startup was not cleaned up", status.State)
	}
}

func TestExitedGameCannotUseUnrelatedHealthyEndpoint(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { requests.Add(1); writer.WriteHeader(http.StatusOK) }))
	defer server.Close()
	options := lifecycleOptions(t, server.URL, server.URL)
	starts := 0
	err := supervise(context.Background(), options, func(name string, _ *exec.Cmd) (*managedChild, error) {
		starts++
		child, process := syntheticChild(name, false, false)
		process.finish()
		<-child.done
		return child, nil
	})
	if err == nil || starts != 1 || requests.Load() != 0 {
		t.Fatal("dead game reached admin startup or health check", err)
	}
	if status := readLifecycleStatus(t, options.statusPath); status.State != "failed" {
		t.Fatal(status.State)
	}
}

func TestAdminMustBecomeHealthyBeforeReady(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/game" {
			writer.WriteHeader(http.StatusOK)
		} else {
			writer.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer server.Close()
	options := lifecycleOptions(t, server.URL+"/game", server.URL+"/admin")
	var children []*managedChild
	err := supervise(context.Background(), options, func(name string, _ *exec.Cmd) (*managedChild, error) {
		child, _ := syntheticChild(name, false, false)
		children = append(children, child)
		return child, nil
	})
	if err == nil || len(children) != 2 {
		t.Fatal("unhealthy admin was accepted", err)
	}
	if status := readLifecycleStatus(t, options.statusPath); status.State != "failed" {
		t.Fatal(status.State)
	}
	for _, child := range children {
		select {
		case <-child.done:
		default:
			t.Fatal("failed startup left a child running")
		}
	}
}

func TestReadySupervisorPublishesStoppedAfterBothExits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { writer.WriteHeader(http.StatusOK) }))
	defer server.Close()
	options := lifecycleOptions(t, server.URL, server.URL)
	options.readyTimeout = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	exited := make(chan struct{})
	published := make(chan statusFile, 4)
	// The Android rename operation allows concurrent readers, but Windows'
	// MoveFileEx cannot replace an open destination even with delete sharing.
	// Observe successful publication without opening files during replacement,
	// then verify the actual ready/stopped files while no writes are pending.
	options.statusPublished = func(status statusFile) { published <- status }
	t.Cleanup(func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(time.Second):
			t.Error("supervisor goroutine did not finish during cleanup")
		}
	})
	go func() {
		defer close(exited)
		done <- supervise(ctx, options, func(name string, _ *exec.Cmd) (*managedChild, error) {
			child, _ := syntheticChild(name, false, false)
			return child, nil
		})
	}()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	var lastStatus statusFile
	ready := false
	for !ready {
		select {
		case err := <-done:
			t.Fatalf("supervisor exited before ready: %v; last published status=%+v", err, lastStatus)
		case lastStatus = <-published:
			ready = lastStatus.State == "ready"
		case <-deadline.C:
			t.Fatalf("both healthy children never reached ready; last published status=%+v", lastStatus)
		}
	}
	if status := readLifecycleStatus(t, options.statusPath); status.State != "ready" || status.Error != "" {
		t.Fatal("ready notification was not backed by the actual status file", status.State, status.Error)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stop did not complete")
	}
	if status := readLifecycleStatus(t, options.statusPath); status.State != "stopped" || status.Error != "" {
		t.Fatal("successful stop was not published", status.State, status.Error)
	}
}

func TestUnconfirmedExitNeverPublishesStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		cancel()
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	options := lifecycleOptions(t, server.URL, server.URL)
	var process *syntheticProcess
	err := supervise(ctx, options, func(name string, _ *exec.Cmd) (*managedChild, error) {
		var child *managedChild
		child, process = syntheticChild(name, true, true)
		return child, nil
	})
	defer process.finish()
	if err == nil || !strings.Contains(err.Error(), "stop was not confirmed") {
		t.Fatal("unconfirmed stop was acknowledged", err)
	}
	if status := readLifecycleStatus(t, options.statusPath); status.State != "failed" {
		t.Fatal("unconfirmed stop published success", status.State)
	}
}

func TestChildFailureStopsSibling(t *testing.T) {
	game, gameProcess := syntheticChild("game", false, false)
	adminProcess := &syntheticProcess{finished: make(chan struct{}), signaled: make(chan struct{})}
	admin := observeChild("admin", adminProcess, func() error {
		adminProcess.waits.Add(1)
		<-adminProcess.finished
		return errors.New("synthetic child failure")
	})
	defer gameProcess.finish()
	defer adminProcess.finish()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/admin" {
			adminProcess.finish()
			<-admin.done
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	options := lifecycleOptions(t, server.URL+"/game", server.URL+"/admin")
	err := supervise(context.Background(), options, func(name string, _ *exec.Cmd) (*managedChild, error) {
		if name == "game" {
			return game, nil
		}
		return admin, nil
	})
	if err == nil || !strings.Contains(err.Error(), "synthetic child failure") {
		t.Fatal("child failure was lost", err)
	}
	select {
	case <-game.done:
	default:
		t.Fatal("child failure left sibling running")
	}
}

func TestWaitForPostgresTCP(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := waitForPostgres(listener.Addr().String(), time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestWaitForPostgresUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket execution is verified on Linux/Android")
	}
	socket := filepath.Join(t.TempDir(), ".s.PGSQL.15432")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := waitForPostgres("unix:"+socket, time.Second); err != nil {
		t.Fatal(err)
	}
}
