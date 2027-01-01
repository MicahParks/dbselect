import { useEffect, useState } from "react";

const SETTLE_MS = 1000;

/** useSettled reports a question that has been in view for a moment: a click meant for what was there before agrees to nothing. */
export function useSettled(): boolean {
  const [settled, setSettled] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(true), SETTLE_MS);
    return () => clearTimeout(timer);
  }, []);
  return settled;
}
