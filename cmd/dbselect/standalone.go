//go:build !devui

package main

import (
	"errors"
	"log/slog"

	"github.com/MicahParks/dbselect/internal/report"
)

// standalone is dbselect run by hand. A release build serves only the desktop shell, which starts it.
func standalone(*slog.Logger, *report.Tailer, []string) error {
	return errors.New("dbselect is started by the dbSelect desktop app: open the app instead. `dbselect " + bridgeArg + "` is the bridge an AI client starts, and `dbselect version` names this build")
}
