import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faRightLeft } from "@fortawesome/sharp-solid-svg-icons/faRightLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { type RefObject, useId } from "react";

import { kindOf } from "~/dump/model";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { label } from "~/lib/session";
import type { ComparedFile, Comparison } from "~/workspace/store";
import { type SourceFile, sourceKind, type SourceKind, sourceKinds } from "./files";

/** Picked is a compare as its pickers name it: each side's connection and its schema, empty where none is picked. */
export interface Picked {
  source: string;
  sourceSchema: string;
  target: string;
  targetSchema: string;
  /** table is the target's one table, where the pick names it. */
  table?: string;
  /** sourceTable is the source's table it is paired with, where the pick names that too. */
  sourceTable?: string;
  /** file is the source where it is a file: source and sourceSchema are then empty. */
  file?: ComparedFile;
  /** targetFile is the path of the snapshot the target is: target and targetSchema are then empty. */
  targetFile?: string;
}

/** FilePick picks the file of a side whose connection is of files, in place of its schema. */
export interface FilePick {
  files: string[];
  /** file is the one picked, or empty for every file. */
  file: string;
  /** every is what stands in the field while no file is picked. */
  every: string;
  onFile: (name: string) => void;
}

/**
 * Sides are a compare's two pickers and the way to swap them: the source, whose schema the target is brought to,
 * and the target, which is what Apply changes. Each is an open connection of the engine and one of its schemas, or
 * a file.
 */
export function Sides({
  comparison,
  target,
  into,
  source,
  file,
  fileSchemas,
  sourceSelect,
  peers,
  sources = peers,
  sourceSchemas,
  targetSchemas,
  swappable,
  locked,
  sourceFile,
  targetFile,
  moving,
  unopened = false,
  engines = false,
  onPick,
  onFile,
  onTargetFile,
  onSwap,
}: {
  comparison: Pick<Comparison, "sourceSchema" | "targetSchema">;
  /** target is the target's connection, or nothing where into, a file, is the target. */
  target: Connection | undefined;
  into?: SourceFile;
  /** source is the source's connection, or nothing once it has closed. */
  source: Connection | undefined;
  /** file is the source where it is one, and fileSchemas the schemas it names once it is read. */
  file?: SourceFile;
  fileSchemas?: { schemas: string[]; schema: string };
  /** sourceSelect takes the focus back from the dialog that chose a file. */
  sourceSelect?: RefObject<WaSelect | null>;
  /** peers are the open connections of the target's engine, the target's own among them. */
  peers: Connection[];
  /** sources are those the source is picked from, where they are more than the peers. */
  sources?: Connection[];
  /** sourceSchemas and targetSchemas are each side's schemas, once its catalog is read. */
  sourceSchemas: string[] | undefined;
  targetSchemas: string[] | undefined;
  swappable: boolean;
  /** locked holds both sides as they are. */
  locked: boolean;
  sourceFile?: FilePick;
  targetFile?: FilePick;
  /** moving says what a swap of two connections does, where it is not a compare that moves. */
  moving?: string;
  /** unopened is a source that names a connection which is no longer open. */
  unopened?: boolean;
  /** engines names each connection's engine beside its database, where the peers are of several. */
  engines?: boolean;
  onPick: (next: Picked) => void;
  /** onFile asks for a file as the source, or is missing where the view reads none. */
  onFile?: (kind: SourceKind) => void;
  /** onTargetFile asks for a file as the target, as onFile does for the source. */
  onTargetFile?: (kind: SourceKind) => void;
  onSwap: () => void;
}) {
  const swap = useId();
  const now: Picked = {
    source: source?.id ?? "",
    sourceSchema: comparison.sourceSchema,
    target: target?.id ?? "",
    targetSchema: comparison.targetSchema,
    ...(into ? { targetFile: into.path } : {}),
  };
  const kept = file && { format: file.kind.format, path: file.path, schema: file.schema };
  const moves = source !== undefined && source.id !== target?.id;
  return (
    <div className="pane-head compare-sides">
      <Side
        name="Source"
        connection={source}
        file={file}
        fileSchemas={fileSchemas}
        select={(select) => {
          if (sourceSelect) {
            sourceSelect.current = select;
          }
        }}
        onFile={onFile}
        // A DBML file says less than a schema holds: beside a file there is no database to ask for the rest.
        sources={into ? sourceKinds.filter((k) => k.target) : sourceKinds}
        closed={target !== undefined || unopened}
        onFileSchema={(schema) =>
          file && onPick({ ...now, file: { format: file.kind.format, path: file.path, schema } })
        }
        peers={sources}
        schema={comparison.sourceSchema}
        schemas={sourceSchemas}
        pick={sourceFile}
        locked={locked}
        engines={engines}
        // Another connection's schemas are its own: the one picked here names none of them.
        onConnection={(id) => onPick({ ...now, source: id, sourceSchema: "" })}
        onSchema={(schema) => onPick({ ...now, sourceSchema: schema })}
      />
      <FontAwesomeIcon icon={faArrowRight} className="compare-into" aria-hidden="true" />
      <Side
        name="Target"
        closed={false}
        connection={target}
        file={into}
        onFile={onTargetFile}
        peers={peers}
        schema={comparison.targetSchema}
        schemas={targetSchemas}
        pick={targetFile}
        locked={locked}
        engines={engines}
        onConnection={(id) =>
          onPick({ ...now, target: id, targetSchema: "", targetFile: undefined, file: kept })
        }
        onSchema={(schema) => onPick({ ...now, targetSchema: schema, file: kept })}
      />
      <wa-button
        id={swap}
        size="s"
        appearance="outlined"
        className="compare-swap"
        disabled={!swappable}
        onClick={onSwap}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faRightLeft} />
        </span>
        Swap
      </wa-button>
      <wa-tooltip for={swap}>
        {file && !file.kind.target
          ? `A ${file.kind.noun} is only ever the source.`
          : file || into
            ? "Make the source the target, and the target the source. Nothing is applied to a file."
            : moves
              ? `Make ${label(source)} the target. ${moving ?? "The compare moves to its workspace, since Apply changes the target."}`
              : "Make the source the target, and the target the source"}
      </wa-tooltip>
    </div>
  );
}

/** withCurrent is a side's schemas with the one picked among them, though its catalog lacks it or is not read yet. */
function withCurrent(schemas: string[] | undefined, schema: string): string[] {
  const list = schemas ?? [];
  return schema === "" || list.includes(schema) ? list : [schema, ...list];
}

/** FILE marks an option of the source's select that is a kind of file, before the kind. */
const FILE = "file:";

function Side({
  name,
  connection,
  file,
  fileSchemas,
  select,
  onFile,
  sources = sourceKinds,
  onFileSchema,
  peers,
  schema,
  schemas,
  pick,
  locked,
  engines,
  closed = true,
  onConnection,
  onSchema,
}: {
  name: "Source" | "Target";
  connection: Connection | undefined;
  file?: SourceFile;
  fileSchemas?: { schemas: string[]; schema: string };
  select?: (select: WaSelect | null) => void;
  onFile?: (kind: SourceKind) => void;
  /** sources are the kinds of file the source may be. */
  sources?: SourceKind[];
  onFileSchema?: (schema: string) => void;
  peers: Connection[];
  schema: string;
  schemas: string[] | undefined;
  /** pick is of the side's files, where its connection is of files. */
  pick?: FilePick;
  locked: boolean;
  engines: boolean;
  /** closed is a side with no connection because its own has closed, and not because none is picked yet. */
  closed?: boolean;
  onConnection: (id: string) => void;
  onSchema: (schema: string) => void;
}) {
  // A schema's name may hold a space, which a select's value cannot: an option is named by its place.
  const options = pick ? withCurrent(pick.files, pick.file) : withCurrent(schemas, schema);
  const value = pick ? pick.file : schema;
  const what = pick ? "file" : "schema";
  const current = file ? FILE + file.kind.format : (connection?.id ?? "");
  const several = fileSchemas !== undefined && fileSchemas.schemas.length > 1;
  const kinds = name === "Source" ? sources : sourceKinds.filter((k) => k.target);
  return (
    <div className="compare-side" role="group" aria-label={name}>
      <wa-select
        ref={select}
        size="s"
        className="inline-label compare-connection"
        placeholder={closed ? "Closed: pick another" : "Pick one"}
        disabled={locked}
        value={current}
        onInput={(e) => {
          const id = String((e.target as WaSelect).value ?? "");
          if (id.startsWith(FILE)) {
            // The file is asked for first: the select goes back to what it was until there is one.
            (e.target as WaSelect).value = current;
            onFile?.(sourceKind(id.slice(FILE.length) as SourceKind["format"]));
          } else if (id !== "" && id !== connection?.id) {
            onConnection(id);
          }
        }}
      >
        <span slot="label">
          {name}
          <span className="wa-visually-hidden"> connection</span>
        </span>
        {peers.map((c) => (
          <wa-option key={c.id} value={c.id} label={label(c)}>
            {label(c)}
            <span slot="end" className="text-quiet mono compare-database">
              {engines ? `${kindOf(c)} · ${c.database}` : c.database}
            </span>
          </wa-option>
        ))}
        {(onFile || file) && (
          <>
            {peers.length > 0 && <wa-divider></wa-divider>}
            <small className="compare-from-file">From a file</small>
            {kinds.map((kind) => (
              <wa-option key={kind.format} value={FILE + kind.format} label={kind.noun}>
                {kind.item}
              </wa-option>
            ))}
          </>
        )}
      </wa-select>
      {file && (
        <span className="compare-file">
          <span className="chip chip-name mono compare-file-name" title={file.path}>
            {file.name}
          </span>
          <wa-button
            size="s"
            appearance="plain"
            disabled={locked}
            onClick={() => onFile?.(file.kind)}
          >
            Change…
          </wa-button>
        </span>
      )}
      {file && several && (
        <wa-select
          size="s"
          className="inline-label compare-schema mono-value"
          disabled={locked}
          value={String(fileSchemas.schemas.indexOf(fileSchemas.schema))}
          onInput={(e) => {
            const next = fileSchemas.schemas[Number((e.target as WaSelect).value)];
            if (next !== undefined && next !== fileSchemas.schema) {
              onFileSchema?.(next);
            }
          }}
        >
          <span slot="label">
            <span className="wa-visually-hidden">{name} </span>schema
          </span>
          {fileSchemas.schemas.map((s, i) => (
            <wa-option key={s} value={String(i)}>
              {s === "" ? "No schema named" : s}
            </wa-option>
          ))}
        </wa-select>
      )}
      {!file && (
        <wa-select
          // The select keeps the label of the option it first showed: a side's schemas are another connection's.
          key={`${connection?.id ?? ""} ${what} ${pick ? value : ""}`}
          size="s"
          className="inline-label compare-schema mono-value"
          placeholder={
            pick ? pick.every : schemas === undefined && connection ? "Reading…" : "Pick a schema"
          }
          disabled={connection === undefined || locked}
          value={value === "" ? "" : String(options.indexOf(value))}
          onInput={(e) => {
            const place = String((e.target as WaSelect).value ?? "");
            const next = place === "" ? undefined : options[Number(place)];
            if (next !== undefined && next !== value) {
              (pick?.onFile ?? onSchema)(next);
            }
          }}
        >
          <span slot="label">
            <span className="wa-visually-hidden">{name} </span>
            {what}
          </span>
          {options.map((s, i) => (
            <wa-option key={s} value={String(i)}>
              {s}
            </wa-option>
          ))}
        </wa-select>
      )}
    </div>
  );
}
