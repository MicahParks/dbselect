import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faArrowRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import type { ReactNode } from "react";

/** SettingsHead opens a settings page: its name, what it holds, and at its far side what is true of it now. */
export function SettingsHead({
  title,
  children,
  status,
}: {
  title: string;
  children: ReactNode;
  status?: ReactNode;
}) {
  return (
    <header className="settings-head">
      <div className="settings-head-text">
        <h2>{title}</h2>
        <p className="text-quiet">{children}</p>
      </div>
      {status}
    </header>
  );
}

/** SectionHead names a part of a settings page in the app's small capitals, with what is true of it and what is done to it. */
export function SectionHead({
  id,
  title,
  status,
  children,
}: {
  id?: string;
  title: string;
  status?: ReactNode;
  children?: ReactNode;
}) {
  return (
    <div className="section-head settings-section-head">
      <h3 id={id} className="eyebrow">
        {title}
      </h3>
      {status}
      {children && <div className="section-head-actions">{children}</div>}
    </div>
  );
}

/** Mark is what a row's edge says of its setting: it waits to be saved, it is off its default, or it cannot be saved. */
type Mark = "unsaved" | "custom" | "problem";

/**
 * SettingRow is one setting of a settings page: its name and what it does at one side, its control at the other,
 * so a page of them reads down as a list of names and a list of values. `marks` follow the name, and `below` is
 * drawn under the control: the way back to a default, a problem.
 */
export function SettingRow({
  name,
  hint,
  marks,
  mark,
  busy,
  flash,
  control,
  children,
  below,
}: {
  name: ReactNode;
  hint?: ReactNode;
  marks?: ReactNode;
  mark?: Mark;
  busy?: boolean;
  /** flash changes each time the row's setting is saved, and marks the row for a moment. */
  flash?: number;
  /** control is what kind the row holds, where it is not a short value: a line of text, a path, a switch, or what can be done to it. */
  control?: "wide" | "path" | "switch" | "actions";
  children: ReactNode;
  below?: ReactNode;
}) {
  return (
    <div
      className={control ? `setting setting-${control}` : "setting"}
      data-mark={mark}
      data-busy={busy ? "true" : undefined}
    >
      {flash !== undefined && flash > 0 && <span key={flash} className="setting-flash" />}
      <div className="setting-text">
        <div className="setting-name">
          <span>{name}</span>
          {marks}
        </div>
        {hint && <p className="setting-hint">{hint}</p>}
      </div>
      <div className="setting-control">
        {children}
        {below}
      </div>
    </div>
  );
}

/** SettingReset is the way back to a setting's default, under its control: its words say what it puts back. */
export function SettingReset({
  disabled,
  onClick,
  children,
}: {
  disabled: boolean;
  onClick: () => void;
  children: ReactNode;
}) {
  return (
    <wa-button
      size="s"
      appearance="plain"
      className="setting-reset"
      disabled={disabled}
      onClick={onClick}
    >
      <span slot="start">
        <FontAwesomeIcon icon={faArrowRotateLeft} />
      </span>
      {children}
    </wa-button>
  );
}
