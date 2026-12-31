import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

/** A ViewChoice is one way a thing is shown: what a switch calls it, and its icon. */
export interface ViewChoice<V extends string> {
  view: V;
  label: string;
  icon: IconDefinition;
  /** chip is what there is to say of it now: a count, how it ended. */
  chip?: ReactNode;
  /** why is the reason it cannot be chosen, where it cannot. */
  why?: string;
}

/**
 * ViewSwitch chooses how one thing is shown, of a few ways: a row of buttons in a bar, the way shown a block of
 * ink. view is "" while what is shown is none of them.
 */
export function ViewSwitch<V extends string>({
  label,
  view,
  views,
  onChange,
}: {
  /** label names the switch for assistive technology. */
  label: string;
  view: V | "";
  views: ViewChoice<V>[];
  onChange: (view: V) => void;
}) {
  return (
    <wa-radio-group
      className="view-switch label-hidden"
      label={label}
      orientation="horizontal"
      size="s"
      value={view}
      onInput={(e) => onChange((e.target as WaRadioGroup).value as V)}
    >
      {views.map((choice) => (
        <wa-radio
          key={choice.view}
          appearance="button"
          value={choice.view}
          disabled={choice.why !== undefined}
          title={choice.why}
        >
          <FontAwesomeIcon icon={choice.icon} />{" "}
          <span className="view-switch-label">{choice.label}</span>
          {choice.chip}
        </wa-radio>
      ))}
    </wa-radio-group>
  );
}
