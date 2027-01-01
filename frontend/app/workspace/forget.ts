import { manyRuns } from "./many-runs";
import { forgetConnectionParameters } from "./parameters";
import { forgetPlans } from "./plans";
import { runs } from "./runs";

/** forgetRuns drops what the tabs of a closed connection ran and were given: rows, plans, and values. */
export function forgetRuns(connectionId: string): void {
  runs.forget(connectionId);
  manyRuns.forgetConnection(connectionId);
  forgetPlans(connectionId);
  forgetConnectionParameters(connectionId);
}
