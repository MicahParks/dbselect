import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import type { ReactNode } from "react";

import { typed } from "~/lib/events";
import { SettingReset, SettingRow } from "./row";

/**
 * ApplyRow is a setting that is a line of text saved by itself: its field, Apply, which Enter is too, the refusal
 * that names it under the field, and the way back to its default. `children` sit between the field and Apply:
 * the way to the OS's own dialog.
 */
export function ApplyRow({
  name,
  hint,
  value,
  saved,
  standard,
  placeholder,
  empty = false,
  refusal,
  busy,
  blocked,
  flash,
  marks,
  applies,
  children,
  onChange,
  onApply,
}: {
  name: string;
  hint: ReactNode;
  /** value is what the field holds, saved what the setting is, and standard its default. */
  value: string;
  saved: string;
  standard: string;
  placeholder: string;
  /** empty is a setting that may be saved empty. */
  empty?: boolean;
  /** refusal is the server's refusal of what was applied, where it names this setting. */
  refusal?: string;
  /** busy is true while this setting is saved, blocked while another of its page is. */
  busy: boolean;
  blocked: boolean;
  flash: number;
  /** marks follow the name, after the chip that says the field is unsaved. */
  marks?: ReactNode;
  /** applies names what Apply applies, for assistive technology, on a page with another Apply. */
  applies?: string;
  children?: ReactNode;
  onChange: (value: string) => void;
  onApply: (value: string) => void;
}) {
  const trimmed = value.trim();
  const edited = trimmed !== saved;
  const moved = trimmed !== standard;
  const able = edited && (empty || trimmed !== "");
  const apply = () => {
    if (able) {
      onApply(trimmed);
    }
  };
  return (
    <SettingRow
      control="wide"
      name={name}
      hint={hint}
      mark={refusal !== undefined ? "problem" : edited ? "unsaved" : moved ? "custom" : undefined}
      marks={
        <>
          {edited && <span className="chip chip-highlight pop">unsaved</span>}
          {marks}
        </>
      }
      busy={busy}
      flash={flash}
      below={
        moved && (
          <SettingReset disabled={busy || blocked} onClick={() => onChange(standard)}>
            Reset <span className="wa-visually-hidden">{name} </span>to {standard || "none"}
          </SettingReset>
        )
      }
    >
      <form
        className="setting-apply"
        noValidate
        onSubmit={(event) => {
          event.preventDefault();
          apply();
        }}
        onKeyDown={(event) => {
          if (event.key === "Enter" && (event.target as HTMLElement).localName === "wa-input") {
            event.preventDefault();
            apply();
          }
        }}
      >
        <wa-input
          className="label-hidden mono-value"
          label={name}
          placeholder={placeholder}
          autocomplete="off"
          spellcheck={false}
          value={value}
          onInput={(e) => onChange(typed(e))}
        >
          {refusal !== undefined && (
            <span slot="hint" className="field-error">
              {refusal}
            </span>
          )}
        </wa-input>
        {children}
        <wa-button appearance="outlined" disabled={!able || blocked} loading={busy} onClick={apply}>
          Apply
          {applies && <span className="wa-visually-hidden"> {applies}</span>}
        </wa-button>
      </form>
    </SettingRow>
  );
}
