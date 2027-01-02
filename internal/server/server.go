package server

import (
	"context"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"

	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/session"
)

// SessionCookieName names a browser's session: the shell's window, through the cookie the shell keeps for it, or a
// dev build's browser. The site's is dbselect_session; both run on localhost in development, where cookies ignore
// the port.
const SessionCookieName = "dbselect_app_session"

// maxRequest is the largest request the app reads, past any script run, cell committed, or file imported. The
// library's own limit, 4 MiB, is for a server that strangers reach.
const maxRequest = 256 << 20

// Services are the RPC handlers the app mounts.
type Services struct {
	DbSelect     dbselectv1connect.DbSelectServiceHandler
	License      dbselectv1connect.LicenseServiceHandler
	Config       dbselectv1connect.ConfigServiceHandler
	Chart        dbselectv1connect.ChartServiceHandler
	Dashboard    dbselectv1connect.DashboardServiceHandler
	SavedQuery   dbselectv1connect.SavedQueryServiceHandler
	Folder       dbselectv1connect.FolderServiceHandler
	Snippet      dbselectv1connect.SnippetServiceHandler
	DatabaseList dbselectv1connect.DatabaseListServiceHandler
	Reporting    dbselectv1connect.ReportingServiceHandler
	Update       dbselectv1connect.UpdateServiceHandler
	Approval     dbselectv1connect.ApprovalServiceHandler
	Debug        dbselectv1connect.DebugServiceHandler
}

// App is the SPA and the RPCs: what the desktop shell's window reaches through its pipe, and a dev build's browser
// through a listener of its own behind LoopbackOnly. interceptors wrap every RPC, the first outermost, around the
// session's: the crash reports' Recover, then usage counting.
func App(sessions *session.Manager, services Services, dist fs.FS, interceptors ...connect.ServerInterceptor) http.Handler {
	interceptor := &sessionInterceptor{sessions: sessions}
	rpc := connect.NewServer(append(slices.Clone(interceptors), interceptor.intercept)...)
	dbselectv1connect.RegisterDbSelectServiceHandler(rpc, services.DbSelect)
	dbselectv1connect.RegisterLicenseServiceHandler(rpc, services.License)
	dbselectv1connect.RegisterConfigServiceHandler(rpc, services.Config)
	dbselectv1connect.RegisterChartServiceHandler(rpc, services.Chart)
	dbselectv1connect.RegisterDashboardServiceHandler(rpc, services.Dashboard)
	dbselectv1connect.RegisterSavedQueryServiceHandler(rpc, services.SavedQuery)
	dbselectv1connect.RegisterDatabaseListServiceHandler(rpc, services.DatabaseList)
	dbselectv1connect.RegisterFolderServiceHandler(rpc, services.Folder)
	dbselectv1connect.RegisterSnippetServiceHandler(rpc, services.Snippet)
	dbselectv1connect.RegisterReportingServiceHandler(rpc, services.Reporting)
	dbselectv1connect.RegisterUpdateServiceHandler(rpc, services.Update)
	dbselectv1connect.RegisterApprovalServiceHandler(rpc, services.Approval)
	dbselectv1connect.RegisterDebugServiceHandler(rpc, services.Debug)

	api := http.NewServeMux()
	connecthttp.Mount(api, rpc, connecthttp.WithReadMaxBytes(maxRequest))
	mux := http.NewServeMux()
	for _, service := range []string{
		dbselectv1connect.DbSelectServiceName,
		dbselectv1connect.LicenseServiceName,
		dbselectv1connect.ConfigServiceName,
		dbselectv1connect.ChartServiceName,
		dbselectv1connect.DashboardServiceName,
		dbselectv1connect.SavedQueryServiceName,
		dbselectv1connect.DatabaseListServiceName,
		dbselectv1connect.FolderServiceName,
		dbselectv1connect.SnippetServiceName,
		dbselectv1connect.ReportingServiceName,
		dbselectv1connect.UpdateServiceName,
		dbselectv1connect.ApprovalServiceName,
		dbselectv1connect.DebugServiceName,
	} {
		mux.Handle("/"+service+"/", noStore(api))
	}
	mux.Handle("/", spaHandler(dist))
	return mux
}

// LoopbackOnly refuses what a page of another site can make a browser send to a listener on this machine: a request
// under a name that is not this machine's, which a page gets by pointing its own domain at 127.0.0.1, and a request
// that says it comes from a page elsewhere.
func LoopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !config.IsLoopback(r.Host) || !loopbackOrigin(r.Header.Get("Origin")) {
			http.Error(w, "dbSelect answers only this machine's own pages.", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loopbackOrigin reports an Origin header a page of another site did not send: none, or a page on this machine.
func loopbackOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && config.IsLoopback(u.Host)
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// polled are the procedures a screen polls, or watches for as long as it is open, which do not count as use of its
// session.
var polled = []string{
	dbselectv1connect.ApprovalServiceWatchApprovalsProcedure,
	dbselectv1connect.ChartServiceListChartsProcedure,
	dbselectv1connect.DashboardServiceListDashboardsProcedure,
	dbselectv1connect.SavedQueryServiceListSavedQueriesProcedure,
	dbselectv1connect.FolderServiceGetFolderProcedure,
	dbselectv1connect.ReportingServiceGetReportingProcedure,
	dbselectv1connect.UpdateServiceGetUpdateProcedure,
}

type sessionInterceptor struct {
	sessions *session.Manager
}

func (i *sessionInterceptor) intercept(next connect.ServerFunc) connect.ServerFunc {
	return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
		info, ok := connect.CallInfoForServerContext(ctx)
		if !ok {
			return connect.NewError(connect.CodeInternal, "the call carries no headers")
		}
		// A screen polls the lists of what is saved to show what an AI client just made or what changed in the
		// folder, and the reports to show what went. That is not a customer at work, and must not keep an idle session and its databases
		// open.
		used := !slices.Contains(polled, spec.Procedure)
		sess := i.lookup(info.RequestHeader(), used)
		created := false
		if sess == nil && spec.Procedure == dbselectv1connect.DbSelectServiceConnectProcedure {
			sess = i.sessions.Create()
			created = true
			stream = &cookieStream{ServerStream: stream, header: info.ResponseHeader(), cookie: i.cookie(sess.ID).String()}
		}
		if sess != nil {
			ctx = session.NewContext(ctx, sess)
			if used {
				defer i.sessions.Hold(sess.ID)()
			}
		}
		err := next(ctx, spec, stream)
		if created && err != nil {
			i.sessions.Delete(sess.ID)
		}
		return err
	}
}

// cookieStream sets the new session's cookie with the first response message, so a failed call sets none.
type cookieStream struct {
	connect.ServerStream
	header *connect.Header
	cookie string
}

func (s *cookieStream) Send(msg any) error {
	if s.cookie != "" {
		s.header.Add("Set-Cookie", s.cookie)
		s.cookie = ""
	}
	return s.ServerStream.Send(msg)
}

// lookup is the session the request's cookie names. used marks it as in use, which holds off its idle expiry.
func (i *sessionInterceptor) lookup(header *connect.Header, used bool) *session.Session {
	for _, line := range header.Values("Cookie") {
		cookies, err := http.ParseCookie(line)
		if err != nil {
			continue
		}
		for _, c := range cookies {
			if c.Name == SessionCookieName && c.Value != "" {
				if sess, ok := i.sessions.Get(c.Value, used); ok {
					return sess
				}
			}
		}
	}
	return nil
}

func (i *sessionInterceptor) cookie(id string) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

func spaHandler(dist fs.FS) http.Handler {
	fileServer := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path != "" && path != "index.html" {
			if f, err := dist.Open(path); err == nil {
				f.Close()
				if strings.HasPrefix(path, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, r)
				return
			}
		}
		index, err := fs.ReadFile(dist, "index.html")
		if err != nil {
			http.Error(w, "The web UI is not embedded in this binary. Build it with `just build`.", http.StatusNotImplemented)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}
