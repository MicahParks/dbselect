import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import type { ReactNode } from "react";

import { Busy } from "~/components/feedback";

/** Reading is a pane whose list is still read: what is read, over the shape its rows will have. */
export function Reading({ children }: { children: ReactNode }) {
  return (
    <div className="pane-state compare-reading">
      <Busy>{children}</Busy>
      <div className="compare-skeleton" aria-hidden="true">
        {Array.from({ length: 6 }, (_, i) => (
          <wa-skeleton key={i} effect="sheen"></wa-skeleton>
        ))}
      </div>
    </div>
  );
}
