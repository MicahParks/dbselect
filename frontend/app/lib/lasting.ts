import { useEffect, useState } from "react";

/** SAID_AFTER is how long a wait lasts, in milliseconds, before it is drawn: a shorter one would only flicker. */
const SAID_AFTER = 150;

/** useLasting is on once it has been on long enough to say so. */
export function useLasting(on: boolean): boolean {
  const [lasting, setLasting] = useState(false);
  useEffect(() => {
    if (!on) {
      setLasting(false);
      return;
    }
    const timer = window.setTimeout(() => setLasting(true), SAID_AFTER);
    return () => window.clearTimeout(timer);
  }, [on]);
  return on && lasting;
}
