import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaCombobox from "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { faFileArrowDown } from "@fortawesome/sharp-solid-svg-icons/faFileArrowDown";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";

import type { DumpTraits } from "~/gen/dbselect/v1/connection_pb";
import { DumpContent } from "~/gen/dbselect/v1/database_tools_pb";
import { client } from "~/lib/api";
import { desktop } from "~/lib/desktop";
import { catalogQuery } from "~/lib/session";
import { formatBytes } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { fileName, nameOf, offered, reformatted, startsOn, type Scope, type Table } from "./model";
import {
  ExtraArguments,
  PartlyNote,
  PathField,
  Switches,
  ToolsNote,
  dumpDirectory,
  useTools,
} from "./parts";
import { useToolRun, type ToolRun } from "./run";
import { RunView } from "./run-view";
import { FormatField, RunFooter, ToolDialog } from "./tool-dialog";

const scopes: Record<Scope, string> = {
  database: "Whole database",
  schemas: "Schemas",
  tables: "Tables",
};

const contents: [DumpContent, string][] = [
  [DumpContent.SCHEMA_AND_DATA, "Schema and data"],
  [DumpContent.SCHEMA_ONLY, "Schema only"],
  [DumpContent.DATA_ONLY, "Data only"],
];

/**
 * PickMany picks several of many names by typing: a schema's or a table's. An option is named by its place, since
 * a name may hold a space, which a value cannot.
 */
function PickMany({
  label,
  placeholder,
  names,
  picked,
  onPick,
}: {
  label: string;
  placeholder: string;
  names: string[];
  /** picked are the places of the names picked, in the order they were. */
  picked: number[];
  onPick: (places: number[]) => void;
}) {
  return (
    <wa-combobox
      label={label}
      placeholder={placeholder}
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

/**
 * DumpDialog writes a dump of the connection's database with the database's own tool: what to dump, its content
 * and format, the tool's common options, and the file. While the tool runs it shows the command, the tool's
 * messages, and how much is written, and Cancel stops it.
 */
export function DumpDialog({
  open,
  round,
  tables,
}: {
  open: boolean;
  /** round counts the openings: each starts the form afresh. */
  round: number;
  /** tables are what the dump starts on, or none for the whole database. */
  tables: Table[];
}) {
  const { connection, traits } = useWorkspace();
  const tool = useToolRun(connection.id, round);
  return (
    <ToolDialog
      kind="dump"
      open={open}
      label={`Dump ${nameOf(connection.database)}`}
      run={tool.run}
    >
      {round > 0 && traits?.dump && (
        <Form key={round} open={open} dump={traits.dump} preset={tables} tool={tool} />
      )}
    </ToolDialog>
  );
}

function Form({
  open,
  dump,
  preset,
  tool,
}: {
  open: boolean;
  dump: DumpTraits;
  preset: Table[];
  tool: ToolRun;
}) {
  const { connection } = useWorkspace();
  const { run } = tool;
  const found = useTools(connection.id, open);
  const catalog = useQuery({ ...catalogQuery(connection.id, false), enabled: open });
  const formats = dump.formats;
  const database = nameOf(connection.database);
  const named = (extension: string) => fileName(connection.database, extension);

  const [scope, setScope] = useState<Scope>(
    preset.length > 0 && dump.tables ? "tables" : "database",
  );
  const [schemas, setSchemas] = useState<string[]>([]);
  const [tables, setTables] = useState<Table[]>(preset);
  const [content, setContent] = useState(DumpContent.SCHEMA_AND_DATA);
  const [formatId, setFormatId] = useState(formats[0]?.id ?? "");
  const [on, setOn] = useState(() => startsOn(dump.switches, false));
  const [extra, setExtra] = useState("");
  // A dump the server keeps is only named: the tool writes it in a directory of the server's.
  const [path, setPath] = useState(dump.serverFile ? named(formats[0]?.extension ?? "") : "");
  // chosen is the path the OS save dialog gave, which asked before replacing a file there.
  const [chosen, setChosen] = useState("");
  const format = formats.find((f) => f.id === formatId);
  const directory = dumpDirectory(connection.engine);

  const schemaNames = useMemo(() => catalog.data?.schemas.map((s) => s.name) ?? [], [catalog.data]);
  // Every table and view the catalog lists, and what the dialog was opened on, should the catalog lack it.
  const every = useMemo(() => {
    const listed =
      catalog.data?.schemas.flatMap((s) =>
        s.relations.map((r): Table => ({ schema: s.name, name: r.name })),
      ) ?? [];
    const has = (t: Table) => listed.some((l) => l.schema === t.schema && l.name === t.name);
    return [...preset.filter((t) => !has(t)), ...listed];
  }, [catalog.data, preset]);
  const placeOf = (t: Table) => every.findIndex((e) => e.schema === t.schema && e.name === t.name);

  const offeredScopes = (["database", "schemas", "tables"] as const).filter(
    (s) => s === "database" || dump[s],
  );
  const pick = desktop()?.pickSaveFile;
  const choose = async () => {
    const picked = await pick?.("dump", named(format?.extension ?? ""), format?.extension ?? "");
    if (picked) {
      setPath(picked);
      setChosen(picked);
    }
  };
  const file = path.trim();
  const why = found.none
    ? "None of this database's tools can run."
    : scope === "schemas" && schemas.length === 0
      ? "Pick the schemas to dump."
      : scope === "tables" && tables.length === 0
        ? "Pick the tables to dump."
        : file === ""
          ? dump.serverFile
            ? "Name the file."
            : pick
              ? "Choose the file to dump to."
              : "Name the file to dump to."
          : "";
  const start = () =>
    tool.start((runId, signal) =>
      client.dumpDatabase(
        {
          connectionId: connection.id,
          runId,
          path: file,
          overwrite: chosen !== "" && file === chosen,
          schemas: scope === "schemas" ? schemas : [],
          tables: scope === "tables" ? tables : [],
          content,
          format: formatId,
          switches: on,
          extraArguments: extra,
        },
        { signal },
      ),
    );

  return (
    <>
      {run.phase === "idle" ? (
        <div className="tool-form">
          <ToolsNote query={found.query} tools={found.tools} />
          <PartlyNote />
          {offeredScopes.length > 1 && (
            <wa-radio-group
              className="tool-choice"
              label="What to dump"
              orientation="horizontal"
              value={scope}
              onInput={(e) => setScope((e.target as WaRadioGroup).value as Scope)}
            >
              {offeredScopes.map((s) => (
                <wa-radio key={s} appearance="button" value={s}>
                  {scopes[s]}
                </wa-radio>
              ))}
            </wa-radio-group>
          )}
          {scope === "schemas" && (
            <PickMany
              label="Schemas to dump"
              placeholder={catalog.isPending ? "Reading the schemas…" : "Type to find a schema"}
              names={schemaNames}
              picked={schemas.map((s) => schemaNames.indexOf(s))}
              onPick={(places) => setSchemas(places.flatMap((i) => schemaNames[i] ?? []))}
            />
          )}
          {scope === "tables" && (
            <PickMany
              label="Tables to dump"
              placeholder={catalog.isPending ? "Reading the tables…" : "Type to find a table"}
              names={every.map((t) => `${t.schema}.${t.name}`)}
              picked={tables.map(placeOf)}
              onPick={(places) => setTables(places.flatMap((i) => every[i] ?? []))}
            />
          )}
          {!dump.wholeContent && (
            <wa-radio-group
              className="tool-choice"
              label="Content"
              orientation="horizontal"
              value={String(content)}
              onInput={(e) => setContent(Number((e.target as WaRadioGroup).value) as DumpContent)}
            >
              {contents.map(([value, label]) => (
                <wa-radio key={value} appearance="button" value={String(value)}>
                  {label}
                </wa-radio>
              ))}
            </wa-radio-group>
          )}
          {formats.length > 1 && (
            <FormatField
              formats={formats}
              value={formatId}
              onChange={(id) => {
                const next = formats.find((f) => f.id === id);
                if (next) {
                  setFormatId(id);
                  setPath(reformatted(path, format, next));
                }
              }}
            />
          )}
          <Switches switches={offered(dump.switches, false)} on={on} onChange={setOn} />
          <ExtraArguments value={extra} onChange={setExtra} />
          {dump.serverFile ? (
            <PathField
              label="File name on the server"
              placeholder={named(format?.extension ?? "")}
              value={path}
              hint={`A file name alone, of letters, digits, _, -, and .: the tool writes it in the server's ${directory}, not on this machine, and refuses a name a file there already has.`}
              onChange={setPath}
            />
          ) : (
            <PathField
              label="File"
              placeholder={
                pick
                  ? "Choose a file, or type its path"
                  : `/path/to/${named(format?.extension ?? "")}`
              }
              value={path}
              hint={
                pick
                  ? "A path on this machine. A path typed never replaces a file: only the one chosen here does, once you have agreed to it."
                  : "A path on the machine dbSelect runs on. A file that is already there is never replaced."
              }
              onChange={setPath}
              onChoose={pick ? () => void choose() : undefined}
            />
          )}
        </div>
      ) : (
        <RunView
          run={run}
          words={{
            doing: `Dumping ${database}`,
            counted: "written",
            refused: "The dump did not start",
            failed: "The dump did not finish",
            kept: dump.serverFile
              ? `What the tool had written stays in the server's ${directory}, the server's to clear.`
              : "Nothing was kept: a dump that stops deletes the file it was writing.",
          }}
          done={
            run.ended?.serverFile ? (
              <span>
                <strong>Dumped {database} on its server.</strong> The file is{" "}
                <span className="mono tool-file">{run.ended.serverFile}</span>, on the server: it is
                not on this machine.
              </span>
            ) : (
              <span>
                <strong>
                  Dumped {database}
                  {run.bytes > 0n && `, ${formatBytes(run.bytes)}`}.
                </strong>{" "}
                The file is <span className="mono tool-file">{file}</span>.
              </span>
            )
          }
          onRetry={start}
        />
      )}
      <RunFooter
        kind="dump"
        tool={tool}
        action="Dump"
        icon={faFileArrowDown}
        why={why}
        onStart={start}
      />
    </>
  );
}
