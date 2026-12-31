import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

import { desktop } from "~/lib/desktop";
import { typed } from "~/lib/events";
import { canonical, type Field, type PathField } from "./fields";
import { SettingReset, SettingRow } from "./row";

/** controlId is a setting's control: its key, with what an id cannot hold, a tool path's space, as a dash. */
export const controlId = (key: string) => `setting-${key.replace(/\W+/g, "-")}`;

/**
 * Found says of a database tool what the search came to: its version, that the path saved for it cannot run, or
 * that it is not there.
 */
function Found({ field }: { field: PathField }) {
  const { tool } = field;
  if (tool.problem === "") {
    return <span className="chip chip-success">{tool.version || "found"}</span>;
  }
  return tool.overridden ? (
    <span className="chip chip-danger">cannot run</span>
  ) : (
    <span className="chip chip-quiet">not found</span>
  );
}

/**
 * FieldRow is one field of a page of settings: its control, the marks of what is true of it, the refusal that names
 * it, and the way back to its default. A database tool's path has Browse… in the desktop app.
 */
export function FieldRow({
  field,
  value,
  saved,
  standard,
  problem,
  restart,
  flash,
  disabled,
  onChange,
}: {
  field: Field;
  value: string;
  saved: string;
  standard: string;
  problem: string | undefined;
  restart: boolean;
  flash: number;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  const shown = canonical(field, value);
  const unsaved = shown !== saved;
  const custom = shown !== standard;
  const path = field.kind === "path" ? field : undefined;
  const pick = desktop()?.pickFile;
  const browse = async () => {
    const chosen = await pick?.("tool");
    if (chosen) {
      onChange(chosen);
    }
  };
  const refusal = problem !== undefined && (
    <span slot="hint" className="field-error">
      {problem}
    </span>
  );
  return (
    <SettingRow
      control={path ? "path" : field.kind === "switch" ? "switch" : undefined}
      name={path ? <span className="mono">{field.label}</span> : field.label}
      hint={field.hint}
      mark={problem !== undefined ? "problem" : unsaved ? "unsaved" : custom ? "custom" : undefined}
      flash={flash}
      marks={
        <>
          {path && <Found field={path} />}
          {unsaved && <span className="chip chip-highlight pop">unsaved</span>}
          {custom && <span className="chip">custom</span>}
          {restart && <span className="chip chip-warning">restart to apply</span>}
        </>
      }
      below={
        custom && (
          <SettingReset disabled={disabled} onClick={() => onChange(standard)}>
            {path ? (
              <>
                Use the <span className="wa-visually-hidden">{field.label} </span>one dbSelect finds
              </>
            ) : (
              <>
                Reset <span className="wa-visually-hidden">{field.label} </span>to{" "}
                {field.kind === "switch" ? (standard === "true" ? "on" : "off") : standard}
              </>
            )}
          </SettingReset>
        )
      }
    >
      {path ? (
        <div className="setting-apply">
          <wa-input
            id={controlId(field.key)}
            className="label-hidden mono-value"
            label={`${field.label} path`}
            autocomplete="off"
            spellcheck={false}
            placeholder={path.tool.overridden ? "" : path.tool.path || "A full path to it"}
            value={value}
            onInput={(e) => onChange(typed(e))}
          >
            {refusal}
          </wa-input>
          {pick && (
            <wa-button appearance="outlined" disabled={disabled} onClick={() => void browse()}>
              <span slot="start">
                <FontAwesomeIcon icon={faFolderOpen} />
              </span>
              Browse…
              <span className="wa-visually-hidden"> for {field.label}</span>
            </wa-button>
          )}
        </div>
      ) : field.kind === "switch" ? (
        <wa-switch
          id={controlId(field.key)}
          checked={value === "true"}
          onInput={(e) => onChange(String((e.target as WaSwitch).checked))}
        >
          <span className="wa-visually-hidden">{field.label}</span>
          {refusal}
        </wa-switch>
      ) : (
        <wa-input
          id={controlId(field.key)}
          className="label-hidden mono-value setting-input"
          label={field.label}
          type={field.kind === "number" ? "number" : "text"}
          min={field.kind === "number" ? 0 : undefined}
          inputmode={field.kind === "number" ? "numeric" : undefined}
          without-spin-buttons
          autocomplete="off"
          spellcheck={false}
          placeholder={standard}
          value={value}
          onInput={(e) => onChange(typed(e))}
        >
          {refusal}
        </wa-input>
      )}
    </SettingRow>
  );
}
