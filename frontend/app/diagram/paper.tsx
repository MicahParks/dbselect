import type { ReactNode } from "react";

import type { View } from "./pan-zoom";

/** GRID is the paper's dots, a drawing's unit apart. */
const GRID = 24;

/** Paper is a canvas's dotted paper, and on it what the view pans and zooms, both moved as the view says. */
export function Paper({
  uid,
  view,
  gliding,
  children,
}: {
  /** uid names the paper's pattern among the page's. */
  uid: string;
  view: View;
  gliding: boolean;
  children: ReactNode;
}) {
  return (
    <>
      <defs>
        <pattern
          id={`${uid}-dots`}
          width={GRID}
          height={GRID}
          patternUnits="userSpaceOnUse"
          patternTransform={`translate(${view.x},${view.y}) scale(${view.k})`}
        >
          <circle className="er-dot" cx="1" cy="1" r="1" />
        </pattern>
      </defs>
      <rect
        width="100%"
        height="100%"
        fill={`url(#${uid}-dots)`}
        opacity={Math.min(1, view.k * 1.4)}
      />
      <g
        className={gliding ? "er-view er-glide" : "er-view"}
        style={{ transform: `translate(${view.x}px, ${view.y}px) scale(${view.k})` }}
      >
        {children}
      </g>
    </>
  );
}
