import { useEffect, useState } from "react";

/** SAID_AFTER is how long a wait lasts, in milliseconds, before it is drawn: a shorter one would only flicker. */
const SAID_AFTER = 150;

/** useLasting is on once it has been on long enough to say so: after milliseconds, where a wait's own is too short. */
export function useLasting(on: boolean, after = SAID_AFTER): boolean {
  const [lasting, setLasting] = useState(false);
  useEffect(() => {
    if (!on) {
      setLasting(false);
      return;
    }
    const timer = window.setTimeout(() => setLasting(true), after);
    return () => window.clearTimeout(timer);
  }, [on, after]);
  return on && lasting;
}
