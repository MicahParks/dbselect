import "@fontsource-variable/inter";
import "@fontsource-variable/jetbrains-mono";
import "@fontsource/cascadia-code/latin-700.css";
import "@fontsource/playwrite-us-trad/latin-400.css";
import "@awesome.me/webawesome-pro/dist/styles/themes/brutalist.css";
import "@awesome.me/webawesome-pro/dist/styles/utilities.css";
import "@fortawesome/fontawesome-svg-core/styles.css";
import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "./styles/tokens.css";
import "./styles/base.css";
import "./styles/motion.css";
import "./styles/shell.css";
import "./styles/screens.css";
import "./styles/grid.css";
import "./styles/editor.css";
import "./styles/query.css";
import "./styles/many.css";
import "./styles/across.css";
import "./styles/table.css";
import "./styles/files.css";
import "./styles/dump.css";
import "./styles/structure.css";
import "./styles/dependencies.css";
import "./styles/impact.css";
import "./styles/charts.css";
import "./styles/diagram.css";
import "./styles/jobs.css";
import "./styles/routine.css";
import "./styles/debug.css";
import "./styles/compare.css";
import "./styles/convert.css";
import "./styles/test-data.css";
import "./styles/report.css";
import "./styles/tools.css";
import "./styles/settings.css";
import "./styles/ai-writes.css";

import { config } from "@fortawesome/fontawesome-svg-core";
import { QueryClientProvider } from "@tanstack/react-query";
import { type ReactNode, useEffect } from "react";
import {
  isRouteErrorResponse,
  Links,
  Meta,
  Outlet,
  Scripts,
  ScrollRestoration,
} from "react-router";

import type { Route } from "./+types/root";
import { AiWrites } from "./components/ai-writes";
import { useAppCommands } from "./components/app-menu";
import { Wordmark } from "./components/brand";
import { LicenseDialog } from "./components/license";
import { Palette } from "./components/palette";
import { ReportingDialog } from "./components/reporting";
import { RouteProgress } from "./components/route-progress";
import { ShortcutsDialog } from "./components/shortcuts";
import { SupportDialog } from "./components/support-dialog";
import { Toaster } from "./components/toast";
import { UpdateDialog } from "./components/update";
import { FileOpener } from "./files/open";
import { queryClient } from "./lib/api";
import { holdFoldMotion } from "./lib/folds";
import { schemeScript } from "./lib/scheme";
import { applyThemeFromLocation, themeClasses } from "./lib/theme";
import { askBeforeLeaving } from "./workspace/unsaved";

// The stylesheet import above carries Font Awesome's CSS; the runtime copy would duplicate it.
config.autoAddCss = false;

export function Layout({ children }: { children: ReactNode }) {
  return (
    <html lang="en" className={themeClasses().join(" ")} suppressHydrationWarning>
      <head>
        <meta charSet="utf-8" />
        <meta name="viewport" content="width=device-width, initial-scale=1" />
        <title>dbSelect</title>
        <link rel="icon" href="/favicon.svg" type="image/svg+xml" />
        <script dangerouslySetInnerHTML={{ __html: schemeScript }} />
        <Meta />
        <Links />
      </head>
      <body>
        {children}
        <ScrollRestoration />
        <Scripts />
      </body>
    </html>
  );
}

export default function App() {
  useEffect(() => {
    void applyThemeFromLocation();
  }, []);
  useEffect(holdFoldMotion, []);
  useEffect(askBeforeLeaving, []);
  return (
    <QueryClientProvider client={queryClient}>
      <RouteProgress />
      <Outlet />
      <AppCommands />
      <Palette />
      <FileOpener />
      <ShortcutsDialog />
      <Toaster />
      <LicenseDialog />
      <UpdateDialog />
      <AiWrites />
      <ReportingDialog />
      <SupportDialog />
    </QueryClientProvider>
  );
}

/** AppCommands offers the command palette what every screen has. */
function AppCommands() {
  useAppCommands();
  return null;
}

/** HydrateFallback is the window before the app has drawn: the wordmark under the busy bar, never a blank. */
export function HydrateFallback() {
  return (
    <div className="app-hydrating">
      <div className="busy-bar route-progress" />
      <Wordmark />
    </div>
  );
}

/**
 * ErrorBoundary is the screen for a failure no screen caught: what happened in plain words, the error's own
 * text where there is one, and the two ways on, since a blank window leaves none.
 */
export function ErrorBoundary({ error }: Route.ErrorBoundaryProps) {
  const missing = isRouteErrorResponse(error) && error.status === 404;
  const detail = isRouteErrorResponse(error)
    ? error.statusText
    : error instanceof Error
      ? error.message
      : "";
  const stack = import.meta.env.DEV && error instanceof Error ? error.stack : undefined;
  return (
    <main className="error-screen">
      <Wordmark />
      <div className="panel error-screen-panel">
        <p className="eyebrow">{missing ? "Not found" : "Unexpected error"}</p>
        <h1>{missing ? "There is no such screen" : "Something went wrong"}</h1>
        <p>
          {missing
            ? "The address names nothing in dbSelect. A tab or a connection it pointed to may be gone."
            : "This screen failed to draw. Your databases are untouched: nothing is written without a commit. Reload to carry on."}
        </p>
        {detail && <pre className="error-screen-detail">{detail}</pre>}
        {stack && <pre className="error-screen-detail">{stack}</pre>}
        <div className="form-actions">
          <wa-button variant="brand" className="cta" onClick={() => window.location.reload()}>
            Reload
          </wa-button>
          <wa-button appearance="outlined" href="/connect">
            Go to the connections
          </wa-button>
        </div>
      </div>
    </main>
  );
}
