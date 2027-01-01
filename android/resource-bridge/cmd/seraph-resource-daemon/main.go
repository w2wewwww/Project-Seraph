package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"seraph.local/resourcebridge/internal/bridge"
)

func main() {
	configPath := flag.String("config", "", "root-owned resource bridge JSON configuration")
	check := flag.Bool("check", false, "validate configuration and source roots without creating a listener")
	version := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *version {
		fmt.Println(bridge.Version)
		return
	}
	if *configPath == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := bridge.CheckRuntime(*configPath); err != nil {
		log.Fatal(err)
	}
	config, err := bridge.LoadRuntimeConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	server, err := bridge.NewServer(config)
	if err != nil {
		log.Fatal(err)
	}
	defer server.Close()
	if *check {
		fmt.Printf("resource bridge %s: config and immutable source roots ready; no listener started\n", bridge.Version)
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("resource bridge %s: socket=%s allowed_uid=%d", bridge.Version, config.SocketName, config.AllowedUID)
	if err := server.Serve(ctx); err != nil {
		log.Fatal(err)
	}
}
