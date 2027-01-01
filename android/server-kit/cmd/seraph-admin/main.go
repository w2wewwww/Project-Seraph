package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"seraph.local/android/server-kit/internal/adminbridge"
	"seraph.local/android/server-kit/internal/sdkgateway"
	"seraph.local/android/server-kit/web"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	config := flag.String("config", "config.android-test.yaml", "isolated Lilypad configuration")
	listen := flag.String("listen", "127.0.0.1:18767", "loopback admin listen address")
	enableSDK := flag.Bool("enable-android-sdk", false, "explicitly enable the isolated clone SDK gateway")
	sdkConfig := flag.String("sdk-config", "", "isolated instance private/sdk-gateway.json (also requires -enable-android-sdk)")
	validateOnly := flag.Bool("validate-only", false, "validate configuration and exit without starting listeners")
	flag.Parse()
	if *enableSDK != (*sdkConfig != "") {
		return fmt.Errorf("Android SDK mode requires both -enable-android-sdk and -sdk-config")
	}
	if *validateOnly && !*enableSDK {
		return fmt.Errorf("configuration validation requires explicit Android SDK settings")
	}
	if err := adminbridge.ValidateLoopbackListen(*listen); err != nil {
		return err
	}
	settings, err := adminbridge.LoadSettings(*config)
	if err != nil {
		return err
	}
	var gateway *sdkgateway.Gateway
	if *enableSDK {
		sdkSettings, err := sdkgateway.LoadSettings(*sdkConfig, *config, *listen, settings.BaseURL())
		if err != nil {
			return err
		}
		if *validateOnly {
			return nil
		}
		// Record only fixed migration outcome metadata; never credentials or keys.
		observer := func(event sdkgateway.Event) {
			if os.Getenv("SERAPH_SDK_ACCESS_LOG") == "1" || event.Path == "/v1.0/migration/code/verify" || event.Path == "/v1.0/migration" {
				fmt.Printf("Android SDK: method=%s path=%s algorithm=%s accepted=%t reason=%s\n", event.Method, event.Path, event.Algorithm, event.Accepted, event.Reason)
			}
		}
		gateway, err = sdkgateway.New(sdkSettings, sdkgateway.Options{Observer: observer})
		if err != nil {
			return err
		}
		defer gateway.Close()
	}
	options := adminbridge.Options{AdminToken: settings.Constants.AdminToken, LilypadBase: settings.BaseURL(), HTML: web.Panel}
	if gateway != nil {
		options.SDKHandler = gateway
		configPath, err := filepath.Abs(*config)
		if err != nil {
			return fmt.Errorf("cannot resolve isolated save editor configuration")
		}
		configDir := filepath.Dir(configPath)
		if filepath.Base(configDir) == "lilypad" {
			masterDir := settings.DataDir
			if !filepath.IsAbs(masterDir) {
				masterDir = filepath.Join(configDir, masterDir)
			}
			options.SaveEditor = &adminbridge.SaveEditorOptions{HTML: web.SavePanel, InstanceDir: filepath.Dir(configDir), MasterDir: masterDir}
		}
	}
	bridge, err := adminbridge.New(options)
	if err != nil {
		return err
	}
	server := &http.Server{Addr: *listen, Handler: bridge, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 30 * time.Second}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	fmt.Printf("Seraph Android test administration: http://%s/\n", *listen)
	select {
	case err := <-done:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
