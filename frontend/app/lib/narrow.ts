import { type RefObject, useEffect, useState } from "react";

/** remSize is a rem in pixels: the page's root font size. */
export function remSize(): number {
  return parseFloat(getComputedStyle(document.documentElement).fontSize) || 16;
}

/**
 * useNarrow reports whether an element is narrower than rem, as a container query does for a style: what a
 * screen draws, not only how, can follow the width it is given. An element not drawn keeps its last answer.
 */
export function useNarrow(ref: RefObject<HTMLElement | null>, rem: number): boolean {
  const [narrow, setNarrow] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el) {
      return;
    }
    const observer = new ResizeObserver(([entry]) => {
      const width = entry?.contentRect.width ?? 0;
      if (width > 0) {
        setNarrow(width < rem * remSize());
      }
    });
    observer.observe(el);
    return () => observer.disconnect();
  }, [ref, rem]);
  return narrow;
}
