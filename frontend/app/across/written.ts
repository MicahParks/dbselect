import { useEffect, useRef } from "react";

const WRITTEN = "dbselect:across-written";

/** writeName asks the query tab in view to write a name at its cursor: a table's, picked in the sidebar. */
export function writeName(text: string): void {
  window.dispatchEvent(new CustomEvent(WRITTEN, { detail: text }));
}

/** useWritten hears each name a pick in the sidebar writes. */
export function useWritten(hear: (text: string) => void): void {
  const latest = useRef(hear);
  latest.current = hear;
  useEffect(() => {
    const on = (event: Event) => latest.current((event as CustomEvent<string>).detail);
    window.addEventListener(WRITTEN, on);
    return () => window.removeEventListener(WRITTEN, on);
  }, []);
}
