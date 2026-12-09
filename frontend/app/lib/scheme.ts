import { useSyncExternalStore } from "react";

import { listenerSet } from "./listeners";
import { persist, persisted } from "./persist";

export type Scheme = "light" | "dark" | "system";

const STORAGE_KEY = "dbselect.scheme";
const SYSTEM_DARK = "(prefers-color-scheme: dark)";

// schemeScript runs inline before first paint, so the page never flashes the wrong scheme, and follows the system's on every screen.
export const schemeScript = `(function(){var q=matchMedia(${JSON.stringify(SYSTEM_DARK)});function a(){var s=null;try{s=localStorage.getItem(${JSON.stringify(STORAGE_KEY)})}catch(e){}var d=s==="dark"||(s!=="light"&&q.matches),c=document.documentElement.classList;c.toggle("wa-dark",d);c.toggle("wa-light",!d)}a();q.addEventListener("change",a)})();`;

const listeners = listenerSet();

function readScheme(): Scheme {
  const stored = persisted(STORAGE_KEY);
  return stored === "light" || stored === "dark" ? stored : "system";
}

function isDark(scheme: Scheme): boolean {
  return scheme === "dark" || (scheme === "system" && matchMedia(SYSTEM_DARK).matches);
}

function applyScheme(scheme: Scheme): void {
  const dark = isDark(scheme);
  document.documentElement.classList.toggle("wa-dark", dark);
  document.documentElement.classList.toggle("wa-light", !dark);
}

/** chooseScheme keeps a scheme, or follows the system's again. */
export function chooseScheme(scheme: Scheme): void {
  persist(STORAGE_KEY, scheme === "system" ? null : scheme);
  applyScheme(scheme);
  listeners.notify();
}

function subscribe(listener: () => void): () => void {
  const unsubscribe = listeners.subscribe(listener);
  const media = matchMedia(SYSTEM_DARK);
  media.addEventListener("change", listener);
  return () => {
    unsubscribe();
    media.removeEventListener("change", listener);
  };
}

export function useScheme(): { scheme: Scheme; dark: boolean } {
  const scheme = useSyncExternalStore(subscribe, readScheme, () => "system" as const);
  const dark = useSyncExternalStore(
    subscribe,
    () => isDark(readScheme()),
    () => false,
  );
  return { scheme, dark };
}
