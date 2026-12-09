import { useEffect, useRef } from "react";

/**
 * useSaveKey runs save on Ctrl+S, or ⌘S, for as long as its caller is drawn, and keeps the browser's own Save
 * from opening. A key pressed in a dialog or a drawer is that overlay's, not the screen's under it.
 */
export function useSaveKey(save: () => void) {
  const latest = useRef(save);
  latest.current = save;
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      const pressed = (event.ctrlKey || event.metaKey) && !event.shiftKey && !event.altKey;
      if (!pressed || event.key.toLowerCase() !== "s") {
        return;
      }
      const overlaid = event
        .composedPath()
        .some((el) => el instanceof Element && /^wa-(dialog|drawer)$/.test(el.localName));
      if (overlaid) {
        return;
      }
      event.preventDefault();
      latest.current();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);
}
