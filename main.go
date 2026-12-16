package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"local/knovia/internal/knovia"
)

//go:embed all:dist
var frontend embed.FS

var buildVersion = "dev"

func main() {
	options, err := parseRuntimeOptions(flag.CommandLine, os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	if options.ShowVersion {
		fmt.Println(buildVersion)
		return
	}
	dir, err := filepath.Abs(options.Data)
	if err != nil {
		log.Fatal(err)
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		log.Fatal(err)
	}
	assets, err := fs.Sub(frontend, "dist")
	if err != nil {
		log.Fatal(err)
	}
	handler, err := knovia.OpenDataDirectory(dir, assets, knovia.Options{
		TrustedProxies: options.TrustedProxies, LocalSetupOnly: true, BasePath: options.BasePath, SecureCookie: options.SecureCookie, Version: buildVersion,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer handler.Close()
	if options.Backup != "" {
		if err := handler.Backup(options.Backup); err != nil {
			log.Fatal(err)
		}
		return
	}
	server := &http.Server{Addr: options.Listen, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := make(chan error, 1)
	go func() { log.Printf("Knovia listening at http://%s", options.Listen); failed <- server.ListenAndServe() }()
	select {
	case err = <-failed:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	case <-ctx.Done():
		timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err = server.Shutdown(timeout); err != nil {
			log.Print(err)
		}
	}
}
