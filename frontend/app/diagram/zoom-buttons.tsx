import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faExpand } from "@fortawesome/sharp-solid-svg-icons/faExpand";
import { faMinus } from "@fortawesome/sharp-solid-svg-icons/faMinus";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type Ref, useId } from "react";

import { ZOOM_STEP } from "./pan-zoom";

/** ZoomButtons are Zoom out, the zoom itself, Zoom in, and Fit, floating at the foot of a canvas. */
export function ZoomButtons({
  k,
  onZoom,
  onFit,
  ref,
}: {
  k: number;
  onZoom: (by: number) => void;
  onFit: () => void;
  ref?: Ref<HTMLDivElement>;
}) {
  const uid = useId().replace(/:/g, "");
  return (
    <div ref={ref} className="er-zoom" role="group" aria-label="Zoom">
      <wa-button
        id={`${uid}-out`}
        size="s"
        appearance="plain"
        onClick={() => onZoom(1 / ZOOM_STEP)}
      >
        <FontAwesomeIcon icon={faMinus} />
        <span className="wa-visually-hidden">Zoom out</span>
      </wa-button>
      <wa-tooltip for={`${uid}-out`}>Zoom out (-)</wa-tooltip>
      <span className="er-zoom-level mono">{Math.round(k * 100)}%</span>
      <wa-button id={`${uid}-in`} size="s" appearance="plain" onClick={() => onZoom(ZOOM_STEP)}>
        <FontAwesomeIcon icon={faPlus} />
        <span className="wa-visually-hidden">Zoom in</span>
      </wa-button>
      <wa-tooltip for={`${uid}-in`}>Zoom in (+)</wa-tooltip>
      <wa-button
        id={`${uid}-fit`}
        size="s"
        appearance="plain"
        className="er-zoom-fit"
        onClick={onFit}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faExpand} />
        </span>
        Fit
      </wa-button>
      <wa-tooltip for={`${uid}-fit`}>Fit to pane (0)</wa-tooltip>
    </div>
  );
}
