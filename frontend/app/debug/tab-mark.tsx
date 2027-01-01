import { tabPlace } from "~/workspace/tab-place";
import { useDebug } from "./store";

/** DebugMark says in the tab strip that a tab's routine is being debugged: in the highlight while it waits on the customer. */
export function DebugMark({ connectionId, tabId }: { connectionId: string; tabId: string }) {
  const live = useDebug(tabPlace(connectionId, tabId));
  if (!live || live.phase === "ended") {
    return null;
  }
  const waits = live.phase === "paused" || live.phase === "returned";
  return (
    <span className={waits ? "tab-pending" : "tab-pending tab-running"}>
      <span className="wa-visually-hidden">
        {live.phase === "paused"
          ? "Debugging: paused"
          : live.phase === "returned"
            ? "Debugging: returned, and asks what to keep"
            : "Debugging: running"}
      </span>
    </span>
  );
}
