// Command dbselect is dbSelect's server: started by the desktop app, which reaches it through a pipe, and the
// stdio bridge an AI client starts.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/approval"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/folder"
	"github.com/MicahParks/dbselect/internal/hostcmd"
	"github.com/MicahParks/dbselect/internal/license"
	"github.com/MicahParks/dbselect/internal/mcpserver"
	"github.com/MicahParks/dbselect/internal/report"
	"github.com/MicahParks/dbselect/internal/secret"
	"github.com/MicahParks/dbselect/internal/server"
	"github.com/MicahParks/dbselect/internal/service"
	"github.com/MicahParks/dbselect/internal/session"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
	"github.com/MicahParks/dbselect/internal/update"
	"github.com/MicahParks/dbselect/internal/webui"
)

func main() {
	// The log goes to stderr unchanged, and a scrubbed copy of it to the reports folder, for a crash report.
	tail := report.Tail(slog.NewTextHandler(os.Stderr, nil))
	l := slog.New(tail)
	var err error
	switch {
	case len(os.Args) > 1 && slices.Contains(versionArgs, os.Args[1]):
		err = printVersion()
	case len(os.Args) > 1 && os.Args[1] == bridgeArg:
		err = bridge(l, os.Args[2:])
	case len(os.Args) > 1 && os.Args[1] == desktopArg:
		err = desktop(l, tail, os.Args[2:])
	default:
		err = standalone(l, tail, os.Args[1:])
	}
	if err != nil {
		l.ErrorContext(context.Background(), "dbselect exited",
			"error", err,
		)
		os.Exit(1)
	}
}

const (
	bridgeArg  = "mcp"
	desktopArg = "desktop"
	configFlag = "config"
)

var versionArgs = []string{"version", "-version", "--version"}

// printVersion is `dbselect version`: the version and release day the build carries, as Settings shows them.
func printVersion() error {
	released, err := license.ReleaseTime()
	if err != nil {
		return err
	}
	_, err = fmt.Println(versionLine(license.Version(), released))
	return err
}

func versionLine(version string, released time.Time) string {
	line := "dbSelect " + cmp.Or(version, "(no version)")
	if !released.IsZero() {
		line += ", released " + released.UTC().Format(time.DateOnly)
	}
	return line
}

func configHelp() string {
	return "path to a JSON config file, overriding " + config.EnvPath + " and " + config.DefaultPath()
}

// bridge is `dbselect mcp`: an MCP server on stdio, for an AI client that starts a command and cannot call a
// URL. It carries the client's calls to the app, found by the config file the app reads.
func bridge(l *slog.Logger, args []string) error {
	flags := flag.NewFlagSet(os.Args[0]+" "+bridgeArg, flag.ContinueOnError)
	configPath := flags.String(configFlag, "", configHelp())
	if err := flags.Parse(args); err != nil {
		return err
	}
	target := func() (mcpserver.Target, error) {
		store, err := config.Open(*configPath, license.Version())
		if err != nil {
			return mcpserver.Target{}, err
		}
		return mcpserver.TargetOf(store.Config())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	b, err := mcpserver.NewBridge(ctx, target, l)
	if err != nil {
		return err
	}
	return b.Run(ctx, os.Stdin, os.Stdout)
}

// bridgeCommand is what an AI client on this machine starts to reach the app on store: this binary as the
// bridge, told the config file when a command started elsewhere would not find it. Inside the Flatpak flatpakID the
// binary's path is the sandbox's, so the command is flatpak run's, which starts the bridge in a sandbox of its own.
func bridgeCommand(flatpakID string, store *config.Store) []string {
	var command []string
	if flatpakID != "" {
		command = []string{"flatpak", "run", "--command=dbselect", flatpakID, bridgeArg}
	} else {
		program, err := os.Executable()
		if err != nil {
			program = "dbselect"
		}
		command = []string{program, bridgeArg}
	}
	if path := store.Path(); path != "" && path != config.DefaultPath() {
		if absolute, err := filepath.Abs(path); err == nil {
			path = absolute
		}
		command = append(command, "-"+configFlag, path)
	}
	return command
}

// desktop is `dbselect desktop`, as the desktop shell starts it: the app served through the shell's pipe, its stdin
// and stdout, until the shell closes it.
func desktop(l *slog.Logger, tail *report.Tailer, args []string) error {
	flags := flag.NewFlagSet(os.Args[0]+" "+desktopArg, flag.ContinueOnError)
	configPath := flags.String(configFlag, "", configHelp())
	if err := flags.Parse(args); err != nil {
		return err
	}
	// The shell's leaving closes stdout and stderr, and the next write to either would end the process where it stands,
	// with a tool still running and its files, a password in one, still on the disk. Taken, the signal is a failed write.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	return run(l, tail, *configPath, report.Site(), secret.Keyring(), func(ctx context.Context, stop func(), app http.Handler, grace func() time.Duration) error {
		l.InfoContext(ctx, "serving the desktop shell")
		return server.ServePipe(ctx, app, os.Stdin, os.Stdout, stop, grace)
	})
}

// endWithin is how long a stopped app waits for its databases to let go: nobody is left to end one that hangs, and it
// would keep the MCP server's port from the next start.
const endWithin = 7 * time.Second

// serveFunc serves app until ctx ends, and its calls have had grace to finish, or until its client is gone, when it
// calls stop, which ends ctx.
type serveFunc func(ctx context.Context, stop func(), app http.Handler, grace func() time.Duration) error

// run starts the app on the config file at configPath, with secrets for what the file does not keep and site for
// where reports go, and hands its handler to serve.
func run(l *slog.Logger, tail *report.Tailer, configPath, site string, secrets secret.Store, serve serveFunc) error {
	if err := report.CheckSite(site); err != nil {
		return err
	}
	store, err := config.Open(configPath, license.Version())
	if err != nil {
		return err
	}
	if err := store.Stamp(); err != nil {
		l.WarnContext(context.Background(), "the config file does not yet name this version, so an earlier one still opens it",
			"error", err,
		)
	}
	reports, err := report.Open(store, tail, l)
	if err != nil {
		return err
	}
	crash.Tell(func(p *crash.Panic) {
		l.ErrorContext(context.Background(), "a goroutine panicked",
			"panic", fmt.Sprint(p.Value),
			"stack", string(p.Stack),
		)
		reports.Recovered(p, "")
	})
	if err := reports.Capture(); err != nil {
		l.WarnContext(context.Background(), "a crash will leave no report: its output cannot be kept",
			"error", err,
		)
	}
	cfg := store.Started()
	// A terminal that closes hangs up on the binary as on the shell.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	if (cfg.FilePasswords() > 0 || cfg.MCPToken != "") && store.GroupOrWorldReadable() {
		l.WarnContext(ctx, "config file stores secrets but is readable by other users",
			"path", store.Path(),
			"fix", "chmod 600 "+store.Path(),
		)
	}
	if cfg.MCPEnabled && cfg.MCPToken == "" {
		if cfg, err = store.Update(func(*config.Config) error { return nil }); err != nil {
			return err
		}
	}

	licenses, err := license.Open(ctx, l, cfg.License)
	if err != nil {
		return err
	}
	logLicense(ctx, l, licenses.Status())

	sender := report.NewSender(reports, site, licenses.Key)
	usage := report.NewUsage(reports, licenses.Status)
	updates, err := update.Open(store, site, licenses.Covers, l)
	if err != nil {
		return err
	}
	reportsDone := make(chan struct{})
	crash.Go(func() {
		defer close(reportsDone)
		crash.Go(func() { sender.Run(ctx) })
		crash.Go(func() { updates.Run(ctx) })
		usage.Run(ctx)
	})

	sessions := session.NewManager(session.IdleOf(store))
	janitorDone := make(chan struct{})
	crash.Go(func() {
		defer close(janitorDone)
		sessions.Run(ctx, cfg.SessionSweepInterval.Std())
	})

	tunnels := sshtunnel.NewTunnels(l)
	drivers := drivers.All(tunnels)
	files := folder.New(store)
	charts := chart.New(store, files)
	approvals := approval.New()
	mcp := mcpserver.New(store, secrets, drivers, charts, files, approvals, reporter{reports, usage}, l)
	mcpDone := make(chan struct{})
	crash.Go(func() {
		defer close(mcpDone)
		mcp.Run(ctx, cfg.SessionSweepInterval.Std())
	})
	listener := server.NewMCP(mcp.Handler(), l)
	store.Watch(listener.Apply)
	listener.Apply(cfg)
	// A quit refuses what waits for a person before the calls that wait are cut off, and gives the port up at once: the
	// next start may come before the last call has ended.
	context.AfterFunc(ctx, func() {
		approvals.Close()
		listener.Close()
	})

	app := server.App(sessions, server.Services{
		DbSelect:     service.New(store, secrets, drivers, l),
		License:      service.NewLicense(licenses, store, l),
		Config:       service.NewConfig(store, secrets, mcp.Reopen, licenses, charts, drivers, bridgeCommand(hostcmd.Detect().AppID, store), listener.Status, l),
		Chart:        service.NewChart(store, charts, mcp, l),
		Dashboard:    service.NewDashboard(store, charts, l),
		SavedQuery:   service.NewSavedQuery(store, files, l),
		Folder:       service.NewFolder(store, files, charts, l),
		Snippet:      service.NewSnippet(store, l),
		DatabaseList: service.NewDatabaseList(store, l),
		Reporting:    service.NewReporting(store, reports, usage, sender, updates, licenses.Key, l),
		Update:       service.NewUpdate(updates),
		Approval:     service.NewApproval(approvals),
		Debug:        service.NewDebug(store, l),
	}, webui.FS(), reports.Recover, usage.Intercept)
	err = serve(ctx, stop, app, func() time.Duration { return store.Config().ShutdownTimeout.Std() })
	stop()
	l.InfoContext(ctx, "shutting down")
	approvals.Close()
	listener.Close()
	ended := make(chan struct{})
	crash.Go(func() {
		<-janitorDone
		<-mcpDone
		<-reportsDone
		close(ended)
	})
	select {
	case <-ended:
	case <-time.After(endWithin):
		l.WarnContext(ctx, "a database did not let go of its connection: dbSelect ends without it")
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// reporter is what the MCP server tells the reports: a panic to the folder, a use to the day's counts.
type reporter struct {
	*report.Reports
	*report.Usage
}

// logLicense says at start what dbSelect runs under. Nothing is held back in any state: the browser shows the rest.
func logLicense(ctx context.Context, l *slog.Logger, status *dbselectv1.LicenseStatus) {
	day := func(t *timestamppb.Timestamp) string {
		return t.AsTime().UTC().Format(time.DateOnly)
	}
	licensed := status.GetLicense()
	switch status.GetState() {
	case dbselectv1.LicenseState_LICENSE_STATE_KEY:
		l.InfoContext(ctx, "licensed",
			"licensee", licensed.GetLicensee(),
			"kind", licensed.GetKind().String(),
			"seats", licensed.GetSeats(),
			"updateEnd", day(licensed.GetUpdateEndTime()),
		)
	case dbselectv1.LicenseState_LICENSE_STATE_UPDATES_ENDED:
		l.WarnContext(ctx, "the license key's updates ended before this version: renew it at dbselect.app, or run an earlier version",
			"licensee", licensed.GetLicensee(),
			"updateEnd", day(licensed.GetUpdateEndTime()),
			"released", day(status.GetReleaseTime()),
		)
	case dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL:
		l.InfoContext(ctx, "license: Noncommercial")
	case dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL:
		l.InfoContext(ctx, "license: Free Trial",
			"end", day(status.GetTrialEndTime()),
		)
	case dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL_ENDED:
		l.WarnContext(ctx, "the Free Trial has ended: choose another license in dbSelect",
			"end", day(status.GetTrialEndTime()),
		)
	default:
		l.InfoContext(ctx, "no license chosen yet: dbSelect asks in its window")
	}
}
