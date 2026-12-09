import { useSyncExternalStore } from "react";

/** COMPACT is a window too narrow or too short to keep the sidebar beside what it lists: a phone either way up. */
export const COMPACT = "(width < 56rem), (height < 30rem)";

/** useMedia follows a media query. */
export function useMedia(query: string): boolean {
  return useSyncExternalStore(
    (listener) => {
      const media = matchMedia(query);
      media.addEventListener("change", listener);
      return () => media.removeEventListener("change", listener);
    },
    () => matchMedia(query).matches,
    () => false,
  );
}
