import { blocked } from "./model";
import { filling } from "./run";
import { testData, useTestData } from "./store";

/** TestDataMark is what a plan's tab says of it: that a fill runs, or that something in it cannot be filled. */
export function TestDataMark({ connectionId, tabId }: { connectionId: string; tabId: string }) {
  const { run, plan } = useTestData(testData(connectionId, tabId));
  if (filling(run)) {
    return (
      <span className="live-dot">
        <span className="wa-visually-hidden">Filling</span>
      </span>
    );
  }
  return blocked(plan).length > 0 ? (
    <span className="tab-pending">
      <span className="wa-visually-hidden">Something can't be filled</span>
    </span>
  ) : null;
}
