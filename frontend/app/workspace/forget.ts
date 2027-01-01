import { debugs } from "~/debug/store";
import { manyRuns } from "./many-runs";
import { forgetConnectionParameters } from "./parameters";
import { forgetPlans } from "./plans";
import { runs } from "./runs";

/** forgetRuns drops what the tabs of a closed connection ran and were given: rows, plans, values, and debuggers. */
export function forgetRuns(connectionId: string): void {
  debugs.forget(connectionId);
  runs.forget(connectionId);
  manyRuns.forgetConnection(connectionId);
  forgetPlans(connectionId);
  forgetConnectionParameters(connectionId);
}
