import { useSyncExternalStore } from "react";

type Scheme = "light" | "dark";

const DEVICE_DARK = "(prefers-color-scheme: dark)";

function subscribe(change: () => void) {
  const observer = new MutationObserver(change);
  observer.observe(document.documentElement, { attributeFilter: ["class"] });
  const device = matchMedia(DEVICE_DARK);
  device.addEventListener("change", change);
  return () => {
    observer.disconnect();
    device.removeEventListener("change", change);
  };
}

function pageScheme(): Scheme {
  return document.documentElement.classList.contains("wa-dark") ? "dark" : "light";
}

function deviceScheme(): Scheme {
  return matchMedia(DEVICE_DARK).matches ? "dark" : "light";
}

/**
 * useScheme is the scheme the page is drawn in, which each program puts on <html> as `wa-dark` or `wa-light`
 * before the first paint, and `darkMedia`, the media query a picture's dark <source> answers to: the device's
 * scheme while the page follows it, and all or nothing while the page's differs. Where the page is rendered
 * ahead of the browser its scheme is not known, `scheme` is null, and the device's decides.
 */
export function useScheme(): { scheme: Scheme | null; darkMedia: string } {
  const scheme = useSyncExternalStore(subscribe, pageScheme, () => null);
  const device = useSyncExternalStore(subscribe, deviceScheme, () => null);
  const darkMedia =
    scheme === null || scheme === device ? DEVICE_DARK : scheme === "dark" ? "all" : "not all";
  return { scheme, darkMedia };
}
