import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faMicrochipAi } from "@fortawesome/sharp-solid-svg-icons/faMicrochipAi";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useEffect, useMemo, useState, useSyncExternalStore } from "react";

import { type Approval, ApprovalState } from "~/gen/dbselect/v1/approval_service_pb";
import { McpAccess } from "~/gen/dbselect/v1/connection_pb";
import {
  clientOf,
  clockOf,
  firstLines,
  leftText,
  secondsLeft,
  useApprovals,
  useWatchApprovals,
  waitingOf,
} from "~/lib/approvals";
import { useNow } from "~/lib/now";
import { desktop } from "~/lib/desktop";
import { listenerSet } from "~/lib/listeners";
import { useSavedConnections } from "~/lib/session";
import { countOf } from "~/lib/text";
import { AiWritesDialog, type View } from "./ai-writes-dialog";
import { ConnectionName } from "./connection-name";
import { type Command, useCommands } from "./palette";

/** LISTED is how many requests the notice names; the rest are counted. */
const LISTED = 3;

// The dialog is the root's; the notice, the badge, a menu, and the command palette open it from anywhere.
let view: (View & { open: boolean }) | undefined;
// The expired requests the customer has been shown in Decided.
let known = new Set<string>();
const listeners = listenerSet();

function show(tab: View["tab"], id?: string) {
  view = { tab, id, round: (view?.round ?? 0) + 1, open: true };
  listeners.notify();
}

/** openAiWrites opens the dialog on what waits, or on what was decided where nothing does. */
export function openAiWrites() {
  show("waiting");
}

export function openDecidedAiWrites() {
  show("decided");
}

function close() {
  if (view) {
    view = { ...view, open: false };
    listeners.notify();
  }
}

/** knowExpired says that the customer has seen the record as it is now. */
function knowExpired(all: Approval[]) {
  const expired = all.filter((a) => a.state === ApprovalState.EXPIRED).map((a) => a.id);
  if (expired.some((id) => !known.has(id))) {
    known = new Set([...known, ...expired]);
    listeners.notify();
  }
}

/** unseenOf are the requests that expired and that the customer has not been shown since. */
function unseenOf(all: Approval[], seen: Set<string>): Approval[] {
  return all.filter((a) => a.state === ApprovalState.EXPIRED && !seen.has(a.id));
}

function useKnown() {
  return useSyncExternalStore(listeners.subscribe, () => known);
}

const writesWaiting = (n: number) => `${countOf(n, "AI write")} waiting`;

/** AiWritesBadge is drawn at the top of every screen while a write an AI client asks for waits, or one expired. */
export function AiWritesBadge() {
  const all = useApprovals();
  const waiting = waitingOf(all).length;
  const expired = unseenOf(all, useKnown()).length;
  if (waiting === 0 && expired === 0) {
    return null;
  }
  return waiting > 0 ? (
    <button
      type="button"
      className="chip chip-highlight chip-menu ai-writes-badge"
      onClick={openAiWrites}
    >
      <FontAwesomeIcon icon={faMicrochipAi} /> {waiting}
      <span className="ai-writes-badge-words">
        {waiting === 1 ? "AI write" : "AI writes"} waiting
      </span>
    </button>
  ) : (
    <button type="button" className="chip chip-menu ai-writes-badge" onClick={openDecidedAiWrites}>
      <FontAwesomeIcon icon={faMicrochipAi} /> {expired}
      <span className="ai-writes-badge-words">
        {expired === 1 ? "AI write" : "AI writes"} expired
      </span>
    </button>
  );
}

/**
 * AiWrites tells of the writes AI clients ask for and takes the customer's answers, mounted at the root: a request
 * comes for a saved connection whether or not a workspace is open. An arrival moves no focus and opens nothing.
 */
export function AiWrites() {
  const shown = useSyncExternalStore(listeners.subscribe, () => view);
  const open = shown?.open === true;
  // Few connections are at this level, and a window with none holds no call open for it.
  const asks = useSavedConnections().data?.connections.some(
    (c) => c.mcpAccess === McpAccess.APPROVE_WRITES,
  );
  const all = useApprovals();
  useWatchApprovals(asks === true || open || waitingOf(all).length > 0);
  const waiting = useMemo(() => waitingOf(all), [all]);
  useTitleCount(waiting.length);
  useAttention(waiting);
  useEffect(() => {
    if (open && shown.tab === "decided") {
      knowExpired(all);
    }
  }, [open, shown, all]);
  useCommands((): Command[] => [
    ...(waiting.length > 0
      ? [
          {
            id: "ai:review",
            group: "AI clients",
            label: `AI writes: review ${waiting.length} waiting`,
            icon: faMicrochipAi,
            keywords: "mcp approve refuse write request",
            run: openAiWrites,
          },
        ]
      : []),
    {
      id: "ai:decided",
      group: "AI clients",
      label: "AI writes: what was decided",
      icon: faMicrochipAi,
      keywords: "mcp approve refuse history record log",
      run: openDecidedAiWrites,
    },
  ]);
  const newest = waiting.at(-1);
  return (
    <>
      <p role="status" className="wa-visually-hidden">
        {newest &&
          `${clientOf(newest)} asks to write on ${newest.connection}. Open AI writes to review.`}
      </p>
      {!open && <Notice all={all} waiting={waiting} />}
      <AiWritesDialog
        all={all}
        open={open}
        view={shown}
        onTab={(tab) => show(tab)}
        onClose={close}
      />
    </>
  );
}

/** Notice says what waits, or what expired, at the foot of the window, and stays until it is hidden or opened. */
function Notice({ all, waiting }: { all: Approval[]; waiting: Approval[] }) {
  const [hidden, setHidden] = useState(() => new Set<string>());
  const seen = useKnown();
  const expired = unseenOf(all, seen).filter((a) => !hidden.has(a.id));
  const hide = () => setHidden(new Set(all.map((a) => a.id)));
  const now = useNow(waiting.length > 0);
  if (waiting.some((a) => !hidden.has(a.id))) {
    const [first] = waiting;
    const single = waiting.length === 1 && first !== undefined;
    return (
      <aside className="ai-write-notice panel enter" aria-label="AI writes">
        <p className="eyebrow">{single ? "AI write waiting" : writesWaiting(waiting.length)}</p>
        {single ? (
          <>
            <p className="ai-write-who">
              <span className="mono">{clientOf(first)}</span> asks to write on{" "}
              <ConnectionName name={first.connection} />
            </p>
            <p className="mono ai-write-excerpt">{firstLines(first.text, 2)}</p>
          </>
        ) : (
          <ul className="ai-write-notice-list">
            {waiting.slice(0, LISTED).map((a) => (
              <li key={a.id}>
                <span className="mono truncate">{clientOf(a)}</span>
                <ConnectionName name={a.connection} />
              </li>
            ))}
            {waiting.length > LISTED && (
              <li className="text-quiet">and {waiting.length - LISTED} more</li>
            )}
          </ul>
        )}
        <div className="ai-write-notice-foot">
          <span className="text-quiet">
            {single ? "expires" : "the first expires"} in{" "}
            {leftText(first ? secondsLeft(first, now) : 0)}
          </span>
          <wa-button size="s" appearance="outlined" onClick={() => show("waiting", first?.id)}>
            Review
          </wa-button>
          <HideButton label="Hide. The request keeps waiting" onHide={hide} />
        </div>
      </aside>
    );
  }
  const [last] = expired;
  if (waiting.length > 0 || !last) {
    return null;
  }
  return (
    <aside className="ai-write-notice panel enter" aria-label="AI writes">
      <p>
        {countOf(expired.length, "AI write")} expired at {clockOf(last.decideTime)}. Nothing ran.
      </p>
      <div className="ai-write-notice-foot">
        <wa-button size="s" appearance="outlined" onClick={openDecidedAiWrites}>
          See it
        </wa-button>
        <HideButton label="Hide" onHide={hide} />
      </div>
    </aside>
  );
}

function HideButton({ label, onHide }: { label: string; onHide: () => void }) {
  return (
    <>
      <wa-button id="ai-write-hide" size="s" appearance="plain" onClick={onHide}>
        <FontAwesomeIcon icon={faXmark} />
        <span className="wa-visually-hidden">{label}</span>
      </wa-button>
      <wa-tooltip for="ai-write-hide">{label}</wa-tooltip>
    </>
  );
}

/** useTitleCount writes how many requests wait before the window's title, whichever screen sets it. */
function useTitleCount(count: number) {
  useEffect(() => {
    const draw = () => {
      const bare = document.title.replace(/^\(\d+\) /, "");
      const title = count > 0 ? `(${count}) ${bare}` : bare;
      if (document.title !== title) {
        document.title = title;
      }
    };
    draw();
    const observer = new MutationObserver(draw);
    observer.observe(document.head, { childList: true, subtree: true, characterData: true });
    return () => observer.disconnect();
  }, [count]);
}

/**
 * useAttention has the desktop shell tell of what waits while its window is behind others: how many, and the
 * connection the newest is for. Never the SQL, which would show on a locked screen.
 */
function useAttention(waiting: Approval[]) {
  const newest = waiting.at(-1);
  const count = waiting.length;
  const id = newest?.id;
  const connection = newest?.connection ?? "";
  useEffect(() => {
    desktop()?.aiWritesWait(count, id ?? "", connection);
  }, [count, id, connection]);
  useEffect(() => desktop()?.onReviewAiWrites((asked) => show("waiting", asked)), []);
}
