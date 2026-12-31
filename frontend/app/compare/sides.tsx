import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faRightLeft } from "@fortawesome/sharp-solid-svg-icons/faRightLeft";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useId } from "react";

import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { label } from "~/lib/session";
import type { Comparison } from "~/workspace/store";

/** Picked is a compare as its pickers name it: each side's connection and its schema, empty where none is picked. */
export interface Picked {
  source: string;
  sourceSchema: string;
  target: string;
  targetSchema: string;
}

/**
 * Sides are a compare's two pickers and the way to swap them: the source, whose schema the target is brought to,
 * and the target, which is what Apply changes. Each is an open connection of the engine and one of its schemas.
 */
export function Sides({
  comparison,
  target,
  source,
  peers,
  sourceSchemas,
  targetSchemas,
  swappable,
  locked,
  onPick,
  onSwap,
}: {
  comparison: Comparison;
  target: Connection;
  /** source is the source's connection, or nothing once it has closed. */
  source: Connection | undefined;
  /** peers are the open connections of the target's engine, the target's own among them. */
  peers: Connection[];
  /** sourceSchemas and targetSchemas are each side's schemas, once its catalog is read. */
  sourceSchemas: string[] | undefined;
  targetSchemas: string[] | undefined;
  swappable: boolean;
  /** locked holds both sides as they are. */
  locked: boolean;
  onPick: (next: Picked) => void;
  onSwap: () => void;
}) {
  const swap = useId();
  const now: Picked = {
    source: source?.id ?? "",
    sourceSchema: comparison.sourceSchema,
    target: target.id,
    targetSchema: comparison.targetSchema,
  };
  const moves = source !== undefined && source.id !== target.id;
  return (
    <div className="pane-head compare-sides">
      <Side
        name="Source"
        connection={source}
        peers={peers}
        schema={comparison.sourceSchema}
        schemas={sourceSchemas}
        locked={locked}
        // Another connection's schemas are its own: the one picked here names none of them.
        onConnection={(id) => onPick({ ...now, source: id, sourceSchema: "" })}
        onSchema={(schema) => onPick({ ...now, sourceSchema: schema })}
      />
      <FontAwesomeIcon icon={faArrowRight} className="compare-into" aria-hidden="true" />
      <Side
        name="Target"
        connection={target}
        peers={peers}
        schema={comparison.targetSchema}
        schemas={targetSchemas}
        locked={locked}
        onConnection={(id) => onPick({ ...now, target: id, targetSchema: "" })}
        onSchema={(schema) => onPick({ ...now, targetSchema: schema })}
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
        {moves
          ? `Make ${label(source)} the target. The compare moves to its workspace, since Apply changes the target.`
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

function Side({
  name,
  connection,
  peers,
  schema,
  schemas,
  locked,
  onConnection,
  onSchema,
}: {
  name: "Source" | "Target";
  connection: Connection | undefined;
  peers: Connection[];
  schema: string;
  schemas: string[] | undefined;
  locked: boolean;
  onConnection: (id: string) => void;
  onSchema: (schema: string) => void;
}) {
  // A schema's name may hold a space, which a select's value cannot: an option is named by its place.
  const options = withCurrent(schemas, schema);
  return (
    <div className="compare-side" role="group" aria-label={name}>
      <wa-select
        size="s"
        className="inline-label compare-connection"
        placeholder="Closed: pick another"
        disabled={locked}
        value={connection?.id ?? ""}
        onInput={(e) => {
          const id = String((e.target as WaSelect).value ?? "");
          if (id !== "" && id !== connection?.id) {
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
              {c.database}
            </span>
          </wa-option>
        ))}
      </wa-select>
      <wa-select
        // The select keeps the label of the option it first showed: a side's schemas are another connection's.
        key={connection?.id ?? ""}
        size="s"
        className="inline-label compare-schema mono-value"
        placeholder={schemas === undefined && connection ? "Reading…" : "Pick a schema"}
        disabled={connection === undefined || locked}
        value={schema === "" ? "" : String(options.indexOf(schema))}
        onInput={(e) => {
          const place = String((e.target as WaSelect).value ?? "");
          const next = place === "" ? undefined : options[Number(place)];
          if (next !== undefined && next !== schema) {
            onSchema(next);
          }
        }}
      >
        <span slot="label">
          <span className="wa-visually-hidden">{name} </span>schema
        </span>
        {options.map((s, i) => (
          <wa-option key={s} value={String(i)}>
            {s}
          </wa-option>
        ))}
      </wa-select>
    </div>
  );
}
