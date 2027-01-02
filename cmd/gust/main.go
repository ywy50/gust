package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"gust/internal/app"
	"gust/internal/fleet"
	"gust/internal/kept"
)

var version = "dev"
var revision = "unknown"

func main() {
	if app.IsShim() {
		os.Exit(app.Shim(os.Args[1:]))
	}
	if app.IsRustShim() {
		os.Exit(app.RustShim(os.Args[1:]))
	}
	if app.IsCPPShim() {
		os.Exit(app.CPPShim(os.Args[1:]))
	}
	if app.IsCosmoShim() {
		os.Exit(app.CosmoShim(os.Args[1:]))
	}
	fleet.KeeperCommand, _ = os.Executable()
	kept.Command = fleet.KeeperCommand
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := app.Main(ctx, os.Args[1:], version, revision)
	stop()
	os.Exit(code)
}
