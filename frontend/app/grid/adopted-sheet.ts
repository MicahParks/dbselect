import type WaDataGrid from "@awesome.me/webawesome-pro/dist/components/data-grid/data-grid.js";
import { type RefObject, useEffect } from "react";

/** gridDrawn resolves once a data grid is defined and has drawn itself. */
export function gridDrawn(grid: WaDataGrid): Promise<unknown> {
  return customElements.whenDefined("wa-data-grid").then(() => grid.updateComplete);
}

/**
 * useAdoptedSheet adds css to a data grid's shadow root once the grid has drawn: what its formatters draw lives
 * there, where the page's stylesheets do not reach.
 */
export function useAdoptedSheet(grid: RefObject<WaDataGrid | null>, css: string): void {
  useEffect(() => {
    const g = grid.current;
    if (!g) {
      return;
    }
    const sheet = new CSSStyleSheet();
    sheet.replaceSync(css);
    void gridDrawn(g).then(() => {
      if (g.shadowRoot && !g.shadowRoot.adoptedStyleSheets.includes(sheet)) {
        g.shadowRoot.adoptedStyleSheets = [...g.shadowRoot.adoptedStyleSheets, sheet];
      }
    });
  }, []);
}
