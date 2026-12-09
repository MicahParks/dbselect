import { useCallback, useEffect, useRef } from "react";

/**
 * autofocus, as a ref, marks the field a dialog or a drawer focuses when it opens. Web Awesome looks for the
 * attribute, and React sets a custom element's autofocus as a property, which no attribute follows.
 */
export function autofocus(element: Element | null): void {
  element?.setAttribute("autofocus", "");
}

/**
 * useFocusOnMount is the callback ref of the field a dialog mounted already open focuses: such a dialog looked for its
 * autofocus before React gave the field the attribute, so the field is focused once it is drawn.
 */
export function useFocusOnMount<T extends HTMLElement & { updateComplete: Promise<unknown> }>(): (
  element: T | null,
) => void {
  const field = useRef<T | null>(null);
  useEffect(() => {
    let mounted = true;
    void field.current?.updateComplete.then(() =>
      requestAnimationFrame(() => {
        if (mounted) {
          field.current?.focus();
        }
      }),
    );
    return () => {
      mounted = false;
    };
  }, []);
  return useCallback((element) => {
    field.current = element;
  }, []);
}
