package main

import (
	"context"
	"embed"
	"encoding/json"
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
	if options.RestoredMail != "" {
		count, err := knovia.ResolveRestoredMail(context.Background(), options.Data, options.RestoredMail)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Held delivery decision %s for %d queued messages\n", options.RestoredMail, count)
		return
	}
	if options.VerifyBackup != "" || options.RestoreBackup != "" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		var report knovia.BackupReport
		var failure error
		if options.RestoreBackup != "" {
			report, failure = knovia.RestoreBackupContext(ctx, options.RestoreBackup, options.Into, buildVersion)
		} else if options.Drill {
			report, failure = knovia.DrillBackupContext(ctx, options.VerifyBackup, buildVersion)
		} else {
			report, failure = knovia.VerifyBackupContext(ctx, options.VerifyBackup)
		}
		stop()
		if failure != nil {
			report.Error = failure.Error()
		}
		if options.JSON {
			if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
				log.Fatal(err)
			}
		} else {
			fmt.Printf("%s (%s)  %d pages, %d versions, %d uploads, %d bytes\n", report.Status, report.Stage, report.Pages, report.Versions, report.Uploads, report.Bytes)
			if restored := report.Restore; restored != nil && failure == nil {
				fmt.Printf("Restored to data/ with %d expired sessions, %d paused shares and %d held messages. Review access before reopening.\n", restored.Sessions, restored.Shares, restored.HeldMail)
			}
			if drill := report.Drill; drill != nil {
				fmt.Printf("Restore drill %s, version %s, %d ms\n", drill.Status, drill.Version, drill.Milliseconds)
			}
			if report.MissingLinks > 0 {
				fmt.Fprintf(os.Stderr, "Warning: %d local links reference unknown uploads.\n", report.MissingLinks)
			}
			if failure != nil {
				fmt.Fprintln(os.Stderr, failure)
			} else if report.Status == "partial" {
				fmt.Fprintln(os.Stderr, "No manifest. Per-file SHA-256 verification was unavailable.")
			}
		}
		if failure != nil {
			os.Exit(1)
		}
		if report.Status == "partial" {
			os.Exit(2)
		}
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
		ExternalAnswers:    options.ExternalAnswers,
		LocalAnswers:       options.LocalAnswers,
		BackupDirectories:  options.BackupDirectories,
		GroupWebhooks:      options.GroupWebhooks,
		MattermostWebhooks: options.MattermostWebhooks,
		IdentitySite:       options.IdentitySite, IdentityProviders: options.IdentityProviders,
		BackupOnly:     options.Backup != "",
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
