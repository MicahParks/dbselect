import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type WaTextarea from "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";

/**
 * own is a handler for an element's own event. Web Awesome's events bubble, and a component inside another sends
 * the same ones: a select whose menu hides would close the dialog it sits in.
 */
export function own(handler: (event: Event) => void) {
  return (event: Event) => {
    if (event.target === event.currentTarget) {
      handler(event);
    }
  };
}

/** selectedValue is the value of the item a dropdown's wa-select names. */
export function selectedValue(event: Event): string {
  return (event as CustomEvent<{ item: { value: string } }>).detail.item.value;
}

/** onCtrlEnter is a field's keydown handler that runs run on Ctrl+Enter, or ⌘Enter: its text is written, then sent. */
export function onCtrlEnter(run: () => void) {
  return (event: KeyboardEvent) => {
    if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
      event.preventDefault();
      run();
    }
  };
}

/** typed is the text of the field an input event came from, an input or a text area: "" where it holds none. */
export function typed(event: Event): string {
  return (event.target as WaInput | WaTextarea).value ?? "";
}
