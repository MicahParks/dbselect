import { conversion, converting, decisionsOf, placeOf, useConvertState } from "./store";

/** ConvertMark is what a conversion's tab says of it: that it runs, or that a choice waits. */
export function ConvertMark({ connectionId, tabId }: { connectionId: string; tabId: string }) {
  const state = useConvertState(conversion(placeOf(connectionId, tabId)));
  if (converting(state.run)) {
    return (
      <span className="live-dot">
        <span className="wa-visually-hidden">Converting</span>
      </span>
    );
  }
  return decisionsOf(state) > 0 && state.run.phase === "idle" ? (
    <span className="tab-pending">
      <span className="wa-visually-hidden">A choice waits</span>
    </span>
  ) : null;
}
