import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCombobox from "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faCircleInfo } from "@fortawesome/sharp-solid-svg-icons/faCircleInfo";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { Link } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { Capability, type DumpSwitch, type Engine } from "~/gen/dbselect/v1/connection_pb";
import type { DatabaseTool } from "~/gen/dbselect/v1/database_tools_pb";
import { engineText, partly } from "~/lib/engine";
import { autofocus } from "~/lib/autofocus";
import { desktop, type Extension, type SaveKind } from "~/lib/desktop";
import { typed } from "~/lib/events";
import { toolsQuery, TOOLS_SETTINGS } from "~/lib/tools";
import { useWorkspace } from "~/workspace/context";
import { closeToolDialog } from "./open";

/**
 * useTools finds the connection's tools while a dialog is open. `none` is a connection with no tool that can run:
 * a dump or a restore of it cannot start.
 */
export function useTools(connectionId: string, open: boolean) {
  const query = useQuery({ ...toolsQuery(connectionId), enabled: open });
  const tools = query.data?.tools ?? [];
  return { query, tools, none: tools.length > 0 && tools.every((t) => t.problem !== "") };
}

/**
 * ToolsNote says which of the database's own tools were found, each with its version, and what is wrong with
 * one that cannot run, with the way to the settings that name a tool's path.
 */
export function ToolsNote({ query, tools }: Pick<ReturnType<typeof useTools>, "query" | "tools">) {
  if (query.isPending) {
    return <Busy timed={false}>Looking for the database's tools…</Busy>;
  }
  if (query.error) {
    return (
      <ErrorCallout
        title="The database's tools could not be looked for"
        error={query.error}
        onRetry={() => void query.refetch()}
        retrying={query.isFetching}
      />
    );
  }
  const wrong = tools.filter((t) => t.problem !== "");
  return (
    <div className="tool-found">
      <ul className="tool-chips" aria-label="The database's tools">
        {tools.map((tool) => (
          <li key={tool.name}>
            <ToolChip tool={tool} />
          </li>
        ))}
      </ul>
      {wrong.length > 0 && (
        <wa-callout variant="warning">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          <ul className="tool-problems">
            {wrong.map((tool) => (
              <li key={tool.name}>
                {!tool.problem.includes(tool.name) && (
                  <strong className="mono">{tool.name}: </strong>
                )}
                {tool.problem}
              </li>
            ))}
          </ul>
          <Link to={TOOLS_SETTINGS} viewTransition onClick={() => closeToolDialog()}>
            Database tools in the settings
          </Link>{" "}
          lists every tool and takes the path of one dbSelect did not find.
        </wa-callout>
      )}
    </div>
  );
}

/** dumpDirectory names the server's directory a dump that stays on the server is in. */
export function dumpDirectory(engine: Engine): string {
  return engineText(engine).dumpDirectory ?? "own directory for dumps";
}

/**
 * PartlyNote says what the connection's engine does its own way in a dump or a restore, where its support is in
 * part: a file that stays on the server, a restore that makes a new database.
 */
export function PartlyNote() {
  const { traits } = useWorkspace();
  const note = partly(traits, Capability.DUMP_RESTORE);
  return note === "" ? null : (
    <wa-callout variant="neutral">
      <span slot="icon">
        <FontAwesomeIcon icon={faCircleInfo} />
      </span>
      {note}
    </wa-callout>
  );
}

/** ToolChip is one tool as it was found: its name and version, or that it cannot run. */
function ToolChip({ tool }: { tool: DatabaseTool }) {
  const ok = tool.problem === "";
  return (
    <span className={`chip chip-name ${ok ? "chip-success" : "chip-danger"}`}>
      <FontAwesomeIcon icon={ok ? faCheck : faXmark} />
      {tool.name}
      {tool.version !== "" && <span className="tool-chip-version">{tool.version}</span>}
      <span className="wa-visually-hidden">{ok ? " found" : " cannot run"}</span>
    </span>
  );
}

/** Switches are a tool's common options, each a box with what it does in plain words. */
export function Switches({
  switches,
  on,
  onChange,
}: {
  switches: DumpSwitch[];
  /** on are the ids of the switches turned on. */
  on: string[];
  onChange: (on: string[]) => void;
}) {
  if (switches.length === 0) {
    return null;
  }
  return (
    <fieldset className="tool-switches">
      <legend className="field-label">Options</legend>
      {switches.map((s) => (
        <wa-checkbox
          key={s.id}
          checked={on.includes(s.id)}
          hint={s.description}
          onInput={(e) =>
            onChange(
              (e.target as WaCheckbox).checked
                ? switches.map((x) => x.id).filter((id) => id === s.id || on.includes(id))
                : on.filter((id) => id !== s.id),
            )
          }
        >
          {s.label}
        </wa-checkbox>
      ))}
    </fieldset>
  );
}

/** ExtraArguments are what else the tool is given, typed as a shell takes them. */
export function ExtraArguments({
  value,
  onChange,
}: {
  value: string;
  onChange: (value: string) => void;
}) {
  return (
    <wa-input
      label="Extra arguments"
      className="mono-value"
      placeholder={'--name=value "two words"'}
      autocomplete="off"
      spellcheck={false}
      value={value}
      onInput={(e) => onChange(typed(e))}
    >
      <span slot="hint">
        Given to the tool after dbSelect's own, split into words as a shell splits them, quotes
        kept. No shell runs them.
      </span>
    </wa-input>
  );
}

/**
 * PathField is the file a dump writes or a restore reads: a path on the machine dbSelect runs on, typed, or
 * chosen through the OS's own dialog where the desktop app offers one.
 */
export function PathField({
  label,
  placeholder,
  value,
  hint,
  onChange,
  onChoose,
  first = false,
}: {
  label: string;
  placeholder: string;
  value: string;
  hint: ReactNode;
  onChange: (value: string) => void;
  /** onChoose opens the OS's dialog; a browser has none, and the button is not drawn. */
  onChoose?: () => void;
  /** first takes the focus as the dialog opens. */
  first?: boolean;
}) {
  return (
    <div className="tool-path">
      <wa-input
        ref={first ? autofocus : undefined}
        label={label}
        className="mono-value"
        placeholder={placeholder}
        autocomplete="off"
        spellcheck={false}
        value={value}
        onInput={(e) => onChange(typed(e))}
      >
        <span slot="hint">{hint}</span>
      </wa-input>
      {onChoose && (
        <wa-button appearance="outlined" onClick={onChoose}>
          <span slot="start">
            <FontAwesomeIcon icon={faFolderOpen} />
          </span>
          Choose file…
        </wa-button>
      )}
    </div>
  );
}

/** SavePath is the file an export writes: typed, or named through the OS's save dialog where the shell has one. */
export function SavePath({
  label = "File",
  kind = "export",
  named,
  extension,
  value,
  onChange,
  first,
  hint,
}: {
  /** label names the field, where a form saves more than one file. */
  label?: string;
  /** kind titles the OS's dialog. */
  kind?: SaveKind;
  /** named is the name the file is offered. */
  named: string;
  extension: Extension;
  value: string;
  /** onChange takes the path, and chosen too where the save dialog gave it, which asked before replacing a file. */
  onChange: (change: { path: string; chosen?: string }) => void;
  /** first takes the focus as the dialog opens. */
  first?: boolean;
  /** hint is said in place of when a file is replaced, for a second field of a form. */
  hint?: string;
}) {
  const pick = desktop()?.pickSaveFile;
  const choose = async () => {
    const picked = await pick?.(kind, named, extension);
    if (picked) {
      onChange({ path: picked, chosen: picked });
    }
  };
  return (
    <PathField
      label={label}
      placeholder={pick ? "Choose a file, or type its path" : `/path/to/${named}`}
      value={value}
      hint={
        hint ??
        (pick
          ? "A path on this machine. A path typed never replaces a file: only the one chosen here does, once you have agreed to it."
          : "A path on the machine dbSelect runs on. A file that is already there is never replaced.")
      }
      onChange={(path) => onChange({ path })}
      first={first}
      onChoose={pick ? () => void choose() : undefined}
    />
  );
}

/**
 * PickMany picks several of many names by typing: a schema's, a table's, or a column's. An option is named by
 * its place, since a name may hold a space, which a value cannot.
 */
export function PickMany({
  label,
  placeholder,
  hint,
  size,
  names,
  picked,
  onPick,
}: {
  label: string;
  placeholder: string;
  hint?: string;
  size?: "s" | "m";
  names: string[];
  /** picked are the places of the names picked, in the order they were. */
  picked: number[];
  onPick: (places: number[]) => void;
}) {
  return (
    <wa-combobox
      label={label}
      // The select draws its placeholder beside what is picked, where it reads as a second thing to do.
      placeholder={picked.length > 0 ? "" : placeholder}
      hint={hint}
      size={size}
      className="mono-value"
      multiple
      with-clear
      max-options-visible={0}
      value={picked.filter((place) => place >= 0).map(String)}
      onInput={(e) => {
        const value = (e.target as WaCombobox).value;
        onPick((Array.isArray(value) ? value : []).map(Number));
      }}
    >
      {names.map((name, place) => (
        <wa-option key={name} value={String(place)} className="mono">
          {name}
        </wa-option>
      ))}
    </wa-combobox>
  );
}
