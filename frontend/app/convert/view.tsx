import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { faListCheck } from "@fortawesome/sharp-solid-svg-icons/faListCheck";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faScaleBalanced } from "@fortawesome/sharp-solid-svg-icons/faScaleBalanced";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useEffect, useId, useMemo } from "react";

import { type Picked, Sides } from "~/compare/sides";
import { EmptyState } from "~/components/feedback";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { kindOf } from "~/dump/model";
import { engineName } from "~/lib/engine";
import { catalogQuery, label } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import { convertTabId, type Conversion as Asked } from "~/workspace/store";
import { verdictOf } from "./model";
import { convertsInto } from "./source";
import { PlanView } from "./plan-view";
import { ProofView } from "./proof-view";
import { RunView } from "./run-view";
import {
  conversion,
  converting,
  decisionsOf,
  madeIn,
  placeOf,
  useConvertState,
  type ConvertState,
  type Sides as Refs,
  type View,
} from "./store";

/** Names are how a conversion's sentences call its two sides. */
export interface Names {
  source: string;
  target: string;
  /** sourceEngine and targetEngine are each side's engine as it is written: "PostgreSQL". */
  sourceEngine: string;
  targetEngine: string;
}

/** named is a schema as a conversion names it: by its connection too, where the other side's is another. */
function named(connection: Connection | undefined, schema: string, other: Connection | undefined) {
  return connection && other && connection.id !== other.id
    ? `${label(connection)}.${schema}`
    : schema;
}

/** differing counts the proved tables whose two sides are not the same. */
function differing(state: ConvertState): number {
  return Object.values(state.proof.proofs).filter((p) => !p.same).length;
}

interface Choice {
  view: View;
  label: string;
  icon: typeof faPlay;
  chip?: ReactNode;
  why?: string;
}

/** Views switches between a conversion's plan, its run, and its proof, each with what it has to say in a chip. */
function Views({
  view,
  choices,
  onChange,
}: {
  view: View;
  choices: Choice[];
  onChange: (view: View) => void;
}) {
  const id = useId();
  return (
    <>
      <wa-radio-group
        className="view-switch label-hidden"
        label="What is shown of the conversion"
        orientation="horizontal"
        size="s"
        value={view}
        onInput={(e) => onChange((e.target as WaRadioGroup).value as View)}
      >
        {choices.map((choice) => (
          <wa-radio
            key={choice.view}
            id={`${id}${choice.view}`}
            appearance="button"
            value={choice.view}
            disabled={choice.why !== undefined}
          >
            <FontAwesomeIcon icon={choice.icon} />{" "}
            <span className="view-switch-label">{choice.label}</span>
            {choice.chip}
          </wa-radio>
        ))}
      </wa-radio-group>
      {choices.map(
        (choice) =>
          choice.why !== undefined && (
            <wa-tooltip key={choice.view} for={`${id}${choice.view}`}>
              {choice.why}
            </wa-tooltip>
          ),
      )}
    </>
  );
}

/**
 * ConvertView is a conversion's tab: its two sides, and under them its plan, its run, or its proof. What it
 * holds lives outside it, so a run goes on while another tab is shown.
 */
export function ConvertView({
  conversion: asked,
  source,
  peers,
  sources,
  targetSchemas,
  only,
  onPick,
}: {
  conversion: Asked;
  /** source is the source's connection, or nothing once it has closed. */
  source: Connection | undefined;
  peers: Connection[];
  /** sources are the connections converted from, the peers and the dumps. */
  sources: Connection[];
  targetSchemas: string[] | undefined;
  /** only are the source's tables to check alone, where the conversion was opened from some. */
  only: readonly string[] | undefined;
  onPick: (next: Picked) => void;
}) {
  const { connection } = useWorkspace();
  const { sourceSchema, targetSchema } = asked;
  const store = conversion(placeOf(connection.id, convertTabId(asked)));
  const state = useConvertState(store);
  const { run, proof, view } = state;
  const sourceCatalog = useQuery({
    ...catalogQuery(source?.id ?? "", false),
    enabled: source !== undefined,
  });
  const sourceId = source?.id ?? "";
  const picked = source !== undefined && sourceSchema !== "" && targetSchema !== "";
  const same = picked && source.id === connection.id && sourceSchema === targetSchema;
  const sides = useMemo<Refs>(
    () => ({
      source: { connectionId: sourceId, schema: sourceSchema },
      target: { connectionId: connection.id, schema: targetSchema },
    }),
    [sourceId, sourceSchema, connection.id, targetSchema],
  );
  useEffect(() => {
    if (picked && !same) {
      store.open(sides, only);
    }
  }, [store, sides, picked, same, only]);

  const names: Names = {
    source: named(source, sourceSchema, connection),
    target: named(connection, targetSchema, source),
    sourceEngine: source ? kindOf(source) : "the source",
    targetEngine: engineName(connection.engine),
  };
  const going = converting(run);
  const ran = run.phase !== "idle";
  const locked = ran && (going || view !== "plan");
  const swappable = picked && !same && !locked && convertsInto(source);
  const decisions = decisionsOf(state);
  const total = run.plan?.tables.length ?? 0;
  const finished = Object.values(run.tables).length;
  const differ = differing(state);
  const proved =
    proof.phase === "done" &&
    verdictOf(
      total,
      Array.from({ length: total }, (_, place) => run.tables[place]),
      Object.values(proof.proofs),
    ).good;
  const none = "Nothing has been converted yet";
  const choices: Choice[] = [
    {
      view: "plan",
      label: "Plan",
      icon: faListCheck,
      chip: decisions > 0 && <span className="chip chip-highlight">{decisions} to decide</span>,
    },
    {
      view: "run",
      label: "Run",
      icon: faPlay,
      chip: ran && (
        <span className="chip convert-count">
          {going && <span className="live-dot" aria-hidden="true"></span>}
          {finished} of {total}
        </span>
      ),
      why: ran ? undefined : none,
    },
    {
      view: "proof",
      label: "Proof",
      icon: faScaleBalanced,
      chip:
        differ > 0 ? (
          <span className="chip chip-danger">{differ} differ</span>
        ) : (
          proved && <span className="chip chip-success">equal</span>
        ),
      why: run.phase === "done" && madeIn(run).length > 0 ? undefined : none,
    },
  ];
  const readTime = proof.done?.readTime;

  return (
    <div
      className="tab-pane compare-pane convert-pane"
      data-busy={going || state.planning || state.checking.going ? "true" : undefined}
      aria-busy={going || state.planning || state.checking.going}
    >
      <header className="pane-head compare-head">
        <FontAwesomeIcon icon={faRightLongToLine} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">Convert</h1>
        <Views view={view} choices={choices} onChange={(next) => store.set({ view: next })} />
        <div className="pane-facts">
          {proof.phase === "done" && readTime && (
            <span>proved {new Date(Number(readTime.seconds) * 1000).toLocaleTimeString()}</span>
          )}
        </div>
      </header>
      <Sides
        comparison={asked}
        target={connection}
        source={source}
        peers={peers}
        sources={sources}
        sourceSchemas={sourceCatalog.data?.schemas.map((s) => s.name)}
        targetSchemas={targetSchemas}
        swappable={swappable}
        locked={locked}
        engines
        moving="The conversion moves to its workspace, since converting writes to the target."
        onPick={onPick}
        onSwap={() =>
          source &&
          onPick({
            source: connection.id,
            sourceSchema: targetSchema,
            target: source.id,
            targetSchema: sourceSchema,
          })
        }
      />
      {!picked ? (
        <div className="pane-state">
          <EmptyState icon={faRightLongToLine} title="Pick a source">
            Choose the connection and schema to convert from. It is only read.
          </EmptyState>
        </div>
      ) : same ? (
        <p className="pane-note">The source and the target are one schema. Pick another target.</p>
      ) : (
        <>
          <p className="pane-note">
            <b>{names.source}</b> is only read. Tables are made and filled in <b>{names.target}</b>.
          </p>
          {view === "plan" ? (
            <PlanView store={store} state={state} names={names} />
          ) : view === "run" ? (
            <RunView store={store} state={state} names={names} />
          ) : (
            <ProofView store={store} state={state} names={names} source={source} asked={asked} />
          )}
        </>
      )}
    </div>
  );
}
