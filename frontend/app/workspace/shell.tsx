import {
  type CSSProperties,
  type KeyboardEvent,
  type PointerEvent,
  type ReactNode,
  useEffect,
  useRef,
  useState,
} from "react";
import { useLocation } from "react-router";

import { AccessNotice } from "~/access/about";
import { useWritten } from "~/across/written";
import { CrashCallout } from "~/components/crash-callout";
import { COMPACT, useMedia } from "~/lib/media";
import { usePersistedNumber } from "~/lib/persist";
import { OverCut } from "~/dump/over-cut";
import { DumpWatch } from "~/dump/status";
import { useWorkspace } from "./context";
import { Sidebar } from "./sidebar";
import { StatusBar } from "./statusbar";
import { TabStrip } from "./tabstrip";
import { TopBar } from "./topbar";

/** The sidebar's width in pixels: what it starts at, and how far a drag takes it. */
const WIDTH = { start: 272, min: 184, max: 576, step: 16 };

/**
 * Shell lays the workspace out: the top bar, the sidebar beside the open tabs, and the status bar. In a wide
 * window the sidebar is a column that can be dragged wider and hidden; in a compact one, a phone either way up,
 * it is a drawer over the tabs that a pick closes.
 */
export function Shell({ children }: { children: ReactNode }) {
  const { connection } = useWorkspace();
  const compact = useMedia(COMPACT);
  const [pinned, setPinned] = usePersistedNumber("dbselect.sidebar", 1);
  const [drawer, setDrawer] = useState(false);
  const open = compact ? drawer : pinned === 1;
  const [width, setWidth] = usePersistedNumber("dbselect.sidebarWidth", WIDTH.start);
  const shell = useRef<HTMLDivElement>(null);

  // A pick in the drawer is a visit: the drawer closes on it, and on Escape.
  const { pathname } = useLocation();
  useEffect(() => setDrawer(false), [pathname]);
  // So is a table picked for the statement in view, which visits nothing.
  useWritten(() => setDrawer(false));
  useEffect(() => {
    if (!compact || !drawer) {
      return;
    }
    const onKey = (event: globalThis.KeyboardEvent) => {
      if (event.key === "Escape") setDrawer(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [compact, drawer]);

  const toggle = () => (compact ? setDrawer(!drawer) : setPinned(pinned === 1 ? 0 : 1));
  const clamp = (value: number) => Math.min(Math.max(value, WIDTH.min), WIDTH.max);
  // A drag moves the column itself, with no render until it ends.
  const drag = useRef<{ x: number; width: number; now: number } | null>(null);
  const onPointerDown = (event: PointerEvent<HTMLDivElement>) => {
    event.currentTarget.setPointerCapture(event.pointerId);
    drag.current = { x: event.clientX, width, now: width };
  };
  const onPointerMove = (event: PointerEvent<HTMLDivElement>) => {
    if (!drag.current) {
      return;
    }
    drag.current.now = clamp(drag.current.width + event.clientX - drag.current.x);
    shell.current?.style.setProperty("--db-sidebar-width", `${drag.current.now}px`);
  };
  const onPointerUp = () => {
    if (drag.current) {
      setWidth(drag.current.now);
      drag.current = null;
    }
  };
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
      event.preventDefault();
      setWidth(clamp(width + (event.key === "ArrowRight" ? WIDTH.step : -WIDTH.step)));
    }
  };

  return (
    <div
      ref={shell}
      className="shell"
      data-sidebar={open ? "open" : "closed"}
      style={{ "--db-sidebar-width": `${clamp(width)}px` } as CSSProperties}
    >
      {/* What the two ask, and what they have under way, is of one connection: another's starts with neither. */}
      <TopBar key={connection.id} sidebarOpen={open} onToggleSidebar={toggle} />
      <aside id="sidebar" className="sidebar" aria-label="Sidebar" inert={!open}>
        <Sidebar />
      </aside>
      <div
        className="sidebar-resizer"
        role="separator"
        aria-orientation="vertical"
        aria-label="Resize the sidebar"
        aria-valuenow={clamp(width)}
        aria-valuemin={WIDTH.min}
        aria-valuemax={WIDTH.max}
        tabIndex={open && !compact ? 0 : -1}
        onPointerDown={onPointerDown}
        onPointerMove={onPointerMove}
        onPointerUp={onPointerUp}
        onPointerCancel={onPointerUp}
        onKeyDown={onKeyDown}
      />
      <div className="sidebar-scrim" onClick={() => setDrawer(false)} />
      <main className="shell-main" inert={compact && drawer}>
        <CrashCallout />
        <TabStrip key={connection.id} />
        <AccessNotice />
        <div className="shell-content">{children}</div>
      </main>
      <StatusBar />
      <DumpWatch />
      <OverCut />
    </div>
  );
}
