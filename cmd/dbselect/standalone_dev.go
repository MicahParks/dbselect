//go:build devui

package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/report"
	"github.com/MicahParks/dbselect/internal/secret"
	"github.com/MicahParks/dbselect/internal/server"
)

// standalone is a dev build run by hand: the app served to a browser at -ui, for development and the e2e specs.
// A release build has no such listener.
func standalone(l *slog.Logger, tail *report.Tailer, args []string) error {
	flags := flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	configPath := flags.String(configFlag, "", configHelp())
	ui := flags.String("ui", "localhost:7431", "the address a browser reaches the app at: this machine's own")
	keyring := flags.String("keyring", "", "a JSON file that stands in for the system keyring, for the e2e specs")
	site := flags.String("site", report.Site(), "the site's API that crash reports, usage counts, and support messages go to, for the e2e specs' stand-in; empty sends nothing")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if !config.IsLoopback(*ui) {
		return errors.New("-ui is not this machine's own: dbSelect serves localhost alone")
	}
	secrets := secret.Keyring()
	if *keyring != "" {
		secrets = secret.File(*keyring)
	}
	return run(l, tail, *configPath, *site, secrets, func(ctx context.Context, _ func(), app http.Handler, grace func() time.Duration) error {
		listener, err := net.Listen("tcp", *ui)
		if err != nil {
			return err
		}
		protocols := new(http.Protocols)
		protocols.SetHTTP1(true)
		protocols.SetUnencryptedHTTP2(true)
		srv := &http.Server{Handler: server.LoopbackOnly(app), Protocols: protocols, ReadHeaderTimeout: 10 * time.Second}
		served := make(chan error, 1)
		go func() { served <- srv.Serve(listener) }()
		l.InfoContext(ctx, "listening",
			"url", "http://"+*ui,
		)
		select {
		case err := <-served:
			return err
		case <-ctx.Done():
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), grace())
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	})
}
