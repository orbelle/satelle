package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/bobmcallan/satelle/internal/buildinfo"
	"github.com/bobmcallan/satelle/internal/config"
	"github.com/bobmcallan/satelle/internal/localanswer"
	"github.com/bobmcallan/satelle/internal/serve"
)

func main() {
	if buildinfo.Name == buildinfo.CLIName || buildinfo.Name == "" {
		buildinfo.Name = buildinfo.DaemonName
	}
	addr := flag.String("addr", "", "bind address (default from global [service] addr)")
	port := flag.Int("port", 0, "listen port (default from global service config or 8787)")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(buildinfo.Resolve().String())
		os.Exit(0)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	home := config.GlobalDir()
	key, err := config.AnswerKey(home)
	if err != nil {
		fmt.Fprintln(os.Stderr, "satelled: the answer key:", err)
		os.Exit(1)
	}
	if err := serve.Run(ctx, serve.Options{Addr: *addr, Port: *port, Answer: localanswer.New(home, key)}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
