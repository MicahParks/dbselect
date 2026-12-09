import "@awesome.me/webawesome-pro/dist/components/toast/toast.js";
import type WaToast from "@awesome.me/webawesome-pro/dist/components/toast/toast.js";

type Variant = "brand" | "success" | "warning" | "danger" | "neutral";

/** Toaster hosts the single wa-toast element notify() dispatches to; it renders once in the root. */
export function Toaster() {
  return <wa-toast id="app-toast"></wa-toast>;
}

export function notify(message: string, variant: Variant = "success", duration = 3000): void {
  const toast = document.getElementById("app-toast") as WaToast | null;
  toast?.create(message, { variant, duration });
}
