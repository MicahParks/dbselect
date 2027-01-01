import type { ReactNode } from "react";
import { Link } from "react-router";

import { AiWritesBadge } from "./ai-writes";
import { AppMenu, PaletteButton } from "./app-menu";
import { Copyright, Wordmark } from "./brand";
import { CrashCallout } from "./crash-callout";
import { LicenseBadge, LicenseLine } from "./license";
import { UpdateBadge } from "./update";

/**
 * Screen is a screen outside the workspace: the app's bar, then one column that scrolls, and the license and
 * copyright lines at its foot. `bar` is drawn in the bar after the wordmark: where the screen is, a way back.
 */
export function Screen({
  bar,
  wide,
  fill,
  children,
}: {
  bar?: ReactNode;
  /** wide gives the column the room a list of cards or a two-pane page wants. */
  wide?: boolean;
  /** fill gives the screen's whole height and width to a pane that scrolls in itself, with no foot under it. */
  fill?: boolean;
  children: ReactNode;
}) {
  return (
    <div className="screen">
      <header className="appbar">
        <Link to="/" className="appbar-brand" aria-label="dbSelect" viewTransition>
          <Wordmark />
        </Link>
        {bar}
        <div className="appbar-end">
          <AiWritesBadge />
          <UpdateBadge />
          <LicenseBadge />
          <PaletteButton />
          <AppMenu />
        </div>
      </header>
      {fill ? (
        <div className="screen-fill">
          <CrashCallout />
          <main className="screen-pane">{children}</main>
        </div>
      ) : (
        <div className="screen-scroll">
          <CrashCallout />
          <main className={wide ? "screen-main screen-wide" : "screen-main"}>{children}</main>
          <footer className="screen-foot">
            <LicenseLine />
            <Copyright />
          </footer>
        </div>
      )}
    </div>
  );
}
