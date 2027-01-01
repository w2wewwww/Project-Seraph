// Command seraph-supervisor is the small process supervisor used by an
// Android manager APK.  It deliberately does not install packages or invoke
// a shell: the manager extracts fingerprinted binaries into its private
// files directory and starts this executable directly.  PostgreSQL remains a
// separately provisioned dependency; refusing to start when it is absent is
// safer than exposing a non-persistent Lilypad instance.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type statusFile struct {
	SchemaVersion int                 `json:"schemaVersion"`
	State         string              `json:"state"`
	Pid           int                 `json:"pid"`
	StartedAt     string              `json:"startedAt"`
	Commands      map[string][]string `json:"commands"`
	Error         string              `json:"error,omitempty"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	game := flag.String("game", "", "absolute path to lilypad-android-arm64")
	admin := flag.String("admin", "", "absolute path to seraph-admin-android-arm64")
	config := flag.String("config", "", "absolute path to isolated Lilypad YAML")
	listen := flag.String("listen", "127.0.0.1:18767", "admin/SDK loopback address")
	gameURL := flag.String("game-url", "http://127.0.0.1:18443", "Lilypad health URL")
	sdkConfig := flag.String("sdk-config", "", "absolute path to private SDK gateway JSON")
	enableSDK := flag.Bool("enable-android-sdk", false, "enable the isolated Android SDK gateway")
	postgres := flag.String("postgres", "127.0.0.1:15432", "PostgreSQL host:port or unix:/absolute/socket; empty disables the preflight")
	status := flag.String("status", "", "private status JSON path")
	flag.Parse()
	if err := requiredAbsolute("game", *game); err != nil {
		return err
	}
	if err := requiredAbsolute("admin", *admin); err != nil {
		return err
	}
	if err := requiredAbsolute("config", *config); err != nil {
		return err
	}
	if *enableSDK {
		if err := requiredAbsolute("sdk-config", *sdkConfig); err != nil {
			return err
		}
	} else if *sdkConfig != "" {
		return errors.New("sdk-config requires enable-android-sdk")
	}
	if *status != "" {
		if err := requiredAbsolute("status", *status); err != nil {
			return err
		}
	}
	for _, item := range []struct{ name, path string }{
		{"game", *game}, {"admin", *admin}, {"config", *config},
	} {
		if err := regularFile(item.name, item.path); err != nil {
			return err
		}
	}
	if *enableSDK {
		if err := regularFile("sdk-config", *sdkConfig); err != nil {
			return err
		}
	}
	if *postgres != "" {
		if err := waitForPostgres(*postgres, 2*time.Second); err != nil {
			return fmt.Errorf("postgresql preflight failed: %w", err)
		}
	}

	gameArgs := []string{"-config", *config}
	adminArgs := []string{"-config", *config, "-listen", *listen}
	if *enableSDK {
		adminArgs = append(adminArgs, "-enable-android-sdk", "-sdk-config", *sdkConfig)
	}
	commands := map[string][]string{"game": append([]string{*game}, gameArgs...), "admin": append([]string{*admin}, adminArgs...)}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	gameCmd := exec.Command(*game, gameArgs...)
	gameCmd.Dir = filepath.Dir(*config)
	gameCmd.Env = cleanEnvironment()
	gameCmd.Stdout, gameCmd.Stderr = os.Stdout, os.Stderr
	adminCmd := exec.Command(*admin, adminArgs...)
	adminCmd.Dir = filepath.Dir(*config)
	adminCmd.Env = cleanEnvironment()
	adminCmd.Stdout, adminCmd.Stderr = os.Stdout, os.Stderr
	return supervise(ctx, supervisorOptions{
		game: gameCmd, admin: adminCmd, commands: commands, statusPath: *status,
		gameHealth:  strings.TrimSuffix(*gameURL, "/") + "/readyz",
		adminHealth: "http://" + *listen + "/api/health",
		// A full master snapshot includes exact type validation before readiness.
		readyTimeout: 30 * time.Second, stopGrace: 5 * time.Second, killWait: 2 * time.Second,
	}, startChild)
}

type childProcess interface {
	Signal(os.Signal) error
	Kill() error
}

type managedChild struct {
	name    string
	process childProcess
	done    chan struct{}
	waitErr error // Published by closing done; only read after done closes.
}

// Each successful Start gets exactly one Cmd.Wait for its entire lifetime.
func observeChild(name string, process childProcess, wait func() error) *managedChild {
	child := &managedChild{name: name, process: process, done: make(chan struct{})}
	go func() { child.waitErr = wait(); close(child.done) }()
	return child
}

func startChild(name string, command *exec.Cmd) (*managedChild, error) {
	if err := command.Start(); err != nil {
		return nil, err
	}
	return observeChild(name, command.Process, command.Wait), nil
}

type supervisorOptions struct {
	game, admin                         *exec.Cmd
	commands                            map[string][]string
	statusPath, gameHealth, adminHealth string
	readyTimeout, stopGrace, killWait   time.Duration
	// Optional observer runs only after the status file has been published.
	statusPublished func(statusFile)
}

func supervise(ctx context.Context, options supervisorOptions,
	start func(string, *exec.Cmd) (*managedChild, error)) (result error) {
	state := statusFile{SchemaVersion: 1, Pid: os.Getpid(), StartedAt: time.Now().UTC().Format(time.RFC3339Nano), Commands: options.commands}
	publish := func() error {
		if err := writeStatus(options.statusPath, state); err != nil {
			return err
		}
		if options.statusPublished != nil {
			options.statusPublished(state)
		}
		return nil
	}
	var children []*managedChild
	defer func() {
		state.State = "stopping"
		result = errors.Join(result, publish())
		// Cleanup does not inherit the cancelled startup context. Both HTTP
		// children receive their complete grace period concurrently.
		result = errors.Join(result, terminateChildren(children, options.stopGrace, options.killWait))
		state.State = "stopped"
		if result != nil {
			state.State, state.Error = "failed", result.Error()
		}
		result = errors.Join(result, publish())
	}()
	state.State = "starting"
	if err := publish(); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil
	}
	game, err := start("game", options.game)
	if err != nil {
		return fmt.Errorf("start game: %w", err)
	}
	children = append(children, game)
	if err := waitHTTP(ctx, options.gameHealth, options.readyTimeout, children); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("game did not become ready: %w", err)
	}
	if ctx.Err() != nil {
		return nil
	}
	admin, err := start("admin", options.admin)
	if err != nil {
		return fmt.Errorf("start admin: %w", err)
	}
	children = append(children, admin)
	if err := waitHTTP(ctx, options.adminHealth, options.readyTimeout, children); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("admin did not become ready: %w", err)
	}
	if ctx.Err() != nil {
		return nil
	}
	state.State = "ready"
	if err := publish(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case <-admin.done:
		if ctx.Err() != nil {
			return nil
		}
		return childExit(admin)
	case <-game.done:
		if ctx.Err() != nil {
			return nil
		}
		return childExit(game)
	}
}

func childExit(child *managedChild) error {
	if child.waitErr != nil {
		return fmt.Errorf("%s exited: %w", child.name, child.waitErr)
	}
	return fmt.Errorf("%s exited unexpectedly", child.name)
}

func requiredAbsolute(name, path string) error {
	if path == "" || !filepath.IsAbs(path) {
		return fmt.Errorf("%s must be an absolute path", name)
	}
	return nil
}

func cleanEnvironment() []string {
	result := make([]string, 0, len(os.Environ()))
	for _, value := range os.Environ() {
		name, _, ok := strings.Cut(value, "=")
		if ok && (strings.HasPrefix(name, "LILYPAD_") || strings.HasPrefix(name, "PG") || name == "GOMEMLIMIT") {
			continue
		}
		result = append(result, value)
	}
	return result
}

func regularFile(name, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%s is unavailable: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s must be a regular file", name)
	}
	return nil
}

func postgresDialTarget(address string) (network, target string, err error) {
	if strings.HasPrefix(address, "unix:") {
		path := strings.TrimPrefix(address, "unix:")
		if !filepath.IsAbs(path) {
			return "", "", errors.New("PostgreSQL Unix socket path must be absolute")
		}
		return "unix", path, nil
	}
	return "tcp", address, nil
}

func waitForPostgres(address string, timeout time.Duration) error {
	network, target, err := postgresDialTarget(address)
	if err != nil {
		return err
	}
	conn, err := net.DialTimeout(network, target, timeout)
	if err != nil {
		return err
	}
	return conn.Close()
}

func waitHTTP(parent context.Context, endpoint string, timeout time.Duration, children []*managedChild) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	client := &http.Client{Timeout: 750 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for {
		if err := childrenRunning(children); err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		response, err := client.Do(request)
		if err == nil {
			_, readErr := io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK && readErr == nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return childrenRunning(children)
			}
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func childrenRunning(children []*managedChild) error {
	for _, child := range children {
		select {
		case <-child.done:
			return childExit(child)
		default:
		}
	}
	return nil
}

func terminateChild(child *managedChild, grace, confirmation time.Duration) error {
	select {
	case <-child.done:
		return nil
	default:
	}
	_ = child.process.Signal(syscall.SIGTERM)
	timer := time.NewTimer(grace)
	select {
	case <-child.done:
		timer.Stop()
		return nil
	case <-timer.C:
	}
	killErr := child.process.Kill()
	timer = time.NewTimer(confirmation)
	defer timer.Stop()
	select {
	case <-child.done:
		return nil
	case <-timer.C:
		return errors.Join(fmt.Errorf("%s stop was not confirmed", child.name), killErr)
	}
}

func terminateChildren(children []*managedChild, grace, confirmation time.Duration) error {
	done := make(chan error, len(children))
	for _, child := range children {
		go func() { done <- terminateChild(child, grace, confirmation) }()
	}
	var result error
	for range children {
		result = errors.Join(result, <-done)
	}
	return result
}

func writeStatus(path string, value statusFile) error {
	if path == "" {
		return nil
	}
	value.Error = strings.TrimSpace(value.Error)
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(body, '\n'), 0600); err != nil {
		return fmt.Errorf("write supervisor status: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("publish supervisor status: %w", err)
	}
	return nil
}
