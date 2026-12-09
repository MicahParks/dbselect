import { useEffect, useState } from "react";
import { useNavigation } from "react-router";

/** How long a screen may take before the wait is shown: a fetch answered sooner never flashes the bar. */
const PATIENCE_MS = 120;

/** RouteProgress is the busy bar along the window's top edge while the next screen is being fetched. */
export function RouteProgress() {
  const busy = useNavigation().state !== "idle";
  const [shown, setShown] = useState(false);
  useEffect(() => {
    if (!busy) {
      setShown(false);
      return;
    }
    const timer = setTimeout(() => setShown(true), PATIENCE_MS);
    return () => clearTimeout(timer);
  }, [busy]);
  if (!shown) {
    return null;
  }
  return <div className="busy-bar route-progress" role="progressbar" aria-label="Loading" />;
}
