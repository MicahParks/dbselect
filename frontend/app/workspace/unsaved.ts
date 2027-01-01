import { anyDebugging } from "~/debug/store";
import { anyPending } from "~/table/stores";
import { anyTransaction } from "./consoles";
import { leftOut } from "./kept-tabs";

/** askBeforeLeaving has the browser ask once before the window closes or reloads with work that goes with it. */
export function askBeforeLeaving(): () => void {
  const ask = (event: BeforeUnloadEvent) => {
    if (anyPending() || anyTransaction() || anyDebugging() || leftOut()) {
      event.preventDefault();
    }
  };
  window.addEventListener("beforeunload", ask);
  return () => window.removeEventListener("beforeunload", ask);
}
