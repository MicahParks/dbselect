import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCombobox from "@awesome.me/webawesome-pro/dist/components/combobox/combobox.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCode } from "@fortawesome/sharp-solid-svg-icons/faCode";
import { faLayerGroup } from "@fortawesome/sharp-solid-svg-icons/faLayerGroup";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faToggleOn } from "@fortawesome/sharp-solid-svg-icons/faToggleOn";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query";
import { Fragment, useEffect, useRef, useState, type RefObject } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import type { MongoCatalog } from "~/editor/mongodb";
import type { SqlEditorHandle } from "~/editor/sql-editor";
import type { StageEditorHandle, TypedStage } from "~/editor/stage-editor";
import {
  PipelineRefusal,
  type PipelineEditSchema,
  type PipelineOperator,
  type PipelinePlace,
  type PipelinePreview,
} from "~/gen/dbselect/v1/pipeline_pb";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { CellViewer, movedCell, type ViewerCell } from "~/grid/cell-viewer";
import { field } from "~/grid/cells";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { client, errorMessage } from "~/lib/api";
import { useNarrow } from "~/lib/narrow";
import { codePointIndex, formatCount, utf16Index } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import type { QueryTab } from "~/workspace/store";
import { AddStage } from "./add-stage";
import {
  adopted,
  blockedBy,
  carried,
  collectionCall,
  drawsAgain,
  headNote,
  liveOf,
  nameOf,
  previewKey,
  SAMPLES,
  sampleLabel,
  sampleOf,
  shownAt,
  statesOf,
  throughStage,
  typed,
  without,
  type Live,
  type SampleChoice,
} from "./model";
import { StageCard, type Drop, type StageAct } from "./stage-card";
import { StageDocuments, type Counting } from "./stage-documents";

/** READ_AFTER and PREVIEW_AFTER are how long the keys rest before the text is read, and before a preview. */
const READ_AFTER = 300;
const PREVIEW_AFTER = 500;
/** BESIDE is the width, in rem, at which a card holds its documents beside its text. */
const BESIDE = 44;

const documentColumn = [{ name: "document", dataType: "document", category: TypeCategory.JSON }];

/** After is where the focus goes once an edit's stages are drawn: a card's grip, or a new stage's first place. */
interface After {
  grip?: number;
  fill?: { index: number; template: string };
}

/** filled is a template with its places, written ${name}, holding their names until they are typed over. */
const filled = (template: string) => template.replace(/\$\{([^{}]*)\}/g, "$1");

/**
 * PipelineView draws the aggregate at the cursor as its stages. The query's text stays the one there is: a card's
 * editor is a part of it, and each other change is the server's own edit of it.
 */
export function PipelineView({
  tab,
  editor,
  catalog,
  explains,
  inTransaction,
  onRun,
  onRunTo,
  onSave,
  onLeave,
}: {
  tab: QueryTab;
  editor: RefObject<SqlEditorHandle | null>;
  catalog: MongoCatalog;
  explains: boolean;
  inTransaction: boolean;
  onRun: (all: boolean) => void;
  /** onRunTo runs a statement cut after a stage, or explains it. */
  onRunTo: (statement: { text: string; offset: number }, explain: boolean) => void;
  onSave: () => void;
  /** onLeave goes back to the text, at a place in it where one is given. */
  onLeave: (at?: number) => void;
}) {
  const { connection, store } = useWorkspace();
  const queries = useQueryClient();
  const text = tab.sql;
  const choice: SampleChoice = tab.previews ?? "first";
  const auto = !tab.previewsWait;
  const set = (patch: Partial<QueryTab>) => store.updateQuery(tab.id, patch);

  // The text runs ahead of its reading, and of React: what a card's key changed is here before it is drawn.
  const latest = useRef<Live>(null);
  latest.current ??= liveOf(text);
  if (latest.current.text !== text) {
    latest.current = carried(latest.current, text);
  }
  const live = latest.current;
  const [, redraw] = useState(0);
  const setLive = (next: Live) => {
    latest.current = next;
    redraw((n) => n + 1);
  };

  const [places, setPlaces] = useState<PipelinePlace[]>([]);
  const [lost, setLost] = useState<unknown>(null);
  const [turn, setTurn] = useState(0);
  const [typing, setTyping] = useState(false);
  const [adding, setAdding] = useState<number | null>(null);
  const [said, setSaid] = useState("");
  const [removed, setRemoved] = useState<{ name: string; text: string } | null>(null);
  const [drag, setDrag] = useState<{ over?: number; side?: Drop }>({});
  const dragged = useRef<number>(null);
  const [round, setRound] = useState(0);
  const [asked, setAsked] = useState<ReadonlySet<string>>(new Set());
  const [stopped, setStopped] = useState<ReadonlySet<string>>(new Set());
  const [counts, setCounts] = useState<ReadonlyMap<string, Counting>>(new Map());
  const [viewer, setViewer] = useState<ViewerCell | null>(null);
  const editors = useRef(new Map<number, StageEditorHandle>());
  const list = useRef<HTMLDivElement>(null);
  const beside = !useNarrow(list, BESIDE);

  const operators = useQuery({
    queryKey: ["pipeline-operators", connection.id],
    queryFn: ({ signal }) =>
      client.listPipelineOperators({ connectionId: connection.id }, { signal }),
    staleTime: Infinity,
  }).data;
  const size = operators?.sampleSize ?? 1000;
  const seconds = operators?.timeLimitSeconds ?? 10;

  // Once the first reading is there, the focus goes to the card that holds the text's cursor.
  const entered = useRef(false);
  const readNow = async (sql: string, signal?: AbortSignal) => {
    const last = shownAt.get(tab.id);
    if (!entered.current && last !== undefined && editor.current?.cursor() === 0) {
      editor.current.setCursor(last);
    }
    const cursor = codePointIndex(sql, editor.current?.cursor() ?? 0);
    const got = await client.readPipeline({ connectionId: connection.id, sql, cursor }, { signal });
    if (got.pipeline && latest.current!.text === sql) {
      setLive(adopted(latest.current!, got.pipeline));
      setPlaces(got.pipelines);
      setLost(null);
    }
  };

  useEffect(() => {
    const now = latest.current!;
    if (now.pipeline && now.read === text && !now.broken) {
      return;
    }
    const abort = new AbortController();
    const timer = window.setTimeout(
      () =>
        void readNow(text, abort.signal).catch((err: unknown) => {
          if (!abort.signal.aborted) {
            setLost(err);
          }
        }),
      now.touched === undefined ? 0 : READ_AFTER,
    );
    return () => {
      window.clearTimeout(timer);
      abort.abort();
    };
    // The editor's cursor is read as the text is: a move of it alone draws no other pipeline.
  }, [text, turn, connection.id]);

  const next = useRef<After>({});
  useEffect(() => {
    if (!entered.current && live.pipeline) {
      entered.current = true;
      const at = editor.current?.cursor() ?? 0;
      const card = live.cards.find((c) => at >= c.from && at <= c.to) ?? live.cards[0];
      if (card && matchMedia("(pointer: fine)").matches) {
        editors.current.get(card.id)?.focus(Math.max(0, at - card.from));
      }
    }
    const { grip, fill } = next.current;
    next.current = {};
    if (grip !== undefined) {
      list.current?.querySelector<HTMLElement>(`[data-stage="${grip}"] .stage-grip`)?.focus();
    }
    const card = fill && live.cards[fill.index];
    if (card) {
      editors.current
        .get(card.id)
        ?.fill(fill.template, card.braces.from - card.from, card.braces.to - card.from);
    }
  });

  useEffect(() => {
    if (live.pipeline) {
      shownAt.set(tab.id, live.statement.from);
    }
  });

  const rest = useRef(0);
  useEffect(() => () => window.clearTimeout(rest.current), []);
  const stopPreviews = () =>
    void queries.cancelQueries({ queryKey: ["pipeline-preview", connection.id, tab.id] });

  const change = (id: number, stage: TypedStage) => {
    const done = typed(latest.current!, id, stage.text, stage.endsInLineComment);
    if (!done) {
      return;
    }
    setLive(done.live);
    setTyping(true);
    setRemoved(null);
    stopPreviews();
    window.clearTimeout(rest.current);
    rest.current = window.setTimeout(() => setTyping(false), PREVIEW_AFTER);
    const from = done.live.cards.find((c) => c.id === id)!.from;
    editor.current?.splice(done.change, from + stage.cursor, stage.event);
  };

  const rewrite = (now: Live, after: After) => {
    next.current = after;
    setLive(now);
    setSaid("");
    setRemoved(null);
    editor.current?.rewrite(now.text);
  };

  /** edit asks the server for the text with one change made, and answers whether it was made. */
  const edit = async (
    of: number | undefined,
    changed: (index: number) => MessageInitShape<typeof PipelineEditSchema>,
    after: After = {},
  ): Promise<boolean> => {
    try {
      if (latest.current!.read !== latest.current!.text) {
        await readNow(latest.current!.text);
      }
      const from = latest.current!;
      const index = of === undefined ? 0 : from.cards.findIndex((c) => c.id === of);
      if (index < 0) {
        return false;
      }
      const cursor = codePointIndex(from.text, editor.current?.cursor() ?? 0);
      const got = await client.editPipeline({
        connectionId: connection.id,
        sql: from.text,
        cursor,
        edit: changed(index),
      });
      if (!got.pipeline || latest.current!.text !== from.text) {
        notify("The text changed meanwhile, so nothing was done.", "warning", 6000);
        return false;
      }
      rewrite(adopted(from, got.pipeline, got.sql), after);
      return true;
    } catch (err) {
      notify(errorMessage(err), "warning", 8000);
      return false;
    }
  };

  const act = async (id: number, what: StageAct) => {
    const index = live.cards.findIndex((c) => c.id === id);
    const card = live.cards[index];
    if (!card) {
      return;
    }
    const name = nameOf(card);
    const count = live.cards.length;
    switch (what.is) {
      case "off":
        await edit(id, (stage) => ({ stage, change: { case: "off", value: what.off } }));
        return;
      case "move": {
        const to = what.to;
        if (
          await edit(id, (stage) => ({ stage, change: { case: "moveTo", value: to } }), {
            grip: id,
          })
        ) {
          setSaid(`${name} is now stage ${to + 1} of ${count}.`);
        }
        return;
      }
      case "duplicate":
        await edit(id, (stage) => ({ stage, change: { case: "duplicate", value: true } }));
        return;
      case "remove": {
        const words = `Removed stage ${index + 1}, ${name}`;
        const after = { grip: (live.cards[index + 1] ?? live.cards[index - 1])?.id };
        if (live.broken?.id === id) {
          rewrite(
            { ...carried(live, without(live, id)), broken: undefined, touched: undefined },
            after,
          );
        } else if (
          !(await edit(id, (stage) => ({ stage, change: { case: "remove", value: true } }), after))
        ) {
          return;
        }
        setRemoved({ name: words, text: latest.current!.text });
        return;
      }
      case "add":
        setAdding(what.at);
        return;
      default: {
        // What was typed a moment ago is read first: the statement is cut where its stage ends now.
        if (live.read !== live.text) {
          await readNow(live.text).catch(setLost);
        }
        const now = latest.current!;
        const at = now.cards.findIndex((c) => c.id === id);
        if (at >= 0 && now.read === now.text && !blockedBy(now)) {
          onRunTo(throughStage(now, at), what.is === "explain");
        }
      }
    }
  };

  const add = async (operator: PipelineOperator, at: number) => {
    const template = operator.template;
    const insert = { stage: at, change: { case: "insert" as const, value: filled(template) } };
    if (await edit(undefined, () => insert, { fill: { index: at, template } })) {
      setAdding(null);
    }
  };

  const allOn = () =>
    void edit(undefined, () => ({ stage: 0, change: { case: "allOn", value: true } }));

  const keys = live.cards.map((_, i) => [
    "pipeline-preview",
    connection.id,
    tab.id,
    choice,
    round,
    previewKey(live, i),
  ]);
  const hashes = keys.map((k) => JSON.stringify(k));
  const { states, next: due } = statesOf(
    live,
    keys.map((key, i) => {
      const state = queries.getQueryState<PipelinePreview>(key);
      return {
        preview: state?.data,
        error: state?.error ?? undefined,
        reading: state?.fetchStatus === "fetching",
        stopped: stopped.has(hashes[i]!),
        asked: asked.has(hashes[i]!),
      };
    }),
    auto,
  );
  const settled = live.read === live.text && !typing && operators !== undefined;
  const shares = new Set<string>();
  useQueries({
    queries: live.cards.flatMap((_, i) => {
      // Two stages with the same key are the same stage: one that is off and what stands before it.
      if (shares.has(hashes[i]!)) {
        return [];
      }
      shares.add(hashes[i]!);
      return [
        {
          queryKey: keys[i]!,
          queryFn: async ({ signal }: { signal: AbortSignal }) => {
            const { preview } = await client.previewPipeline(
              {
                connectionId: connection.id,
                consoleId: tab.id,
                sql: live.read,
                cursor: live.pipeline?.offset ?? 0,
                stage: i,
                sample: sampleOf(choice),
                drawAgain: round > 0 && drawsAgain(live.cards, i),
              },
              { signal },
            );
            return preview!;
          },
          enabled: settled && i === due,
          staleTime: Infinity,
          retry: false,
          refetchOnWindowFocus: false,
          refetchOnReconnect: false,
        },
      ];
    }),
  });

  // The documents a card last had stay in sight, marked, while the text has moved on.
  const kept = useRef(new Map<number, PipelinePreview>());
  useEffect(() => {
    states.forEach((state, i) => {
      if (state.is === "done") {
        kept.current.set(live.cards[i]!.id, state.preview);
      }
    });
  });

  const ask = (i: number) => {
    const hash = hashes[i]!;
    setStopped((now) => new Set([...now].filter((h) => h !== hash)));
    setAsked((now) => new Set(now).add(hash));
    queries.removeQueries({ queryKey: keys[i]! });
  };
  const count = async (i: number) => {
    const hash = hashes[i]!;
    const put = (to: Counting) => setCounts((now) => new Map(now).set(hash, to));
    put({ busy: true });
    try {
      const { preview } = await client.previewPipeline({
        connectionId: connection.id,
        consoleId: tab.id,
        sql: live.read,
        cursor: live.pipeline?.offset ?? 0,
        stage: i,
        sample: sampleOf("whole"),
        count: true,
      });
      if (preview?.timedOut || preview?.error) {
        put({ busy: false });
        notify(
          preview.error?.message ?? `The count was stopped after ${seconds} seconds.`,
          "warning",
          6000,
        );
        return;
      }
      put({ busy: false, total: preview?.out });
    } catch (err) {
      put({ busy: false });
      notify(errorMessage(err), "warning", 6000);
    }
  };
  const again = () => {
    stopPreviews();
    setStopped(new Set());
    setCounts(new Map());
    setRound(round + 1);
  };

  const blocked = blockedBy(live);
  const held = blocked ? `Stage ${blocked.index + 1} can’t be read. Fix or remove it first.` : "";
  const collection = live.pipeline?.collection ?? "";
  const refused = live.refused;
  const shown = live.pipeline !== undefined && !refused;
  const writing = live.cards.findIndex((c) => c.writes && !c.off);

  useCommands(() =>
    shown
      ? [
          {
            id: "pipeline:add",
            group: "This query",
            label: "Add a stage",
            icon: faPlus,
            keywords: "pipeline aggregate operator",
            run: () => setAdding(live.cards.length),
          },
          {
            id: "pipeline:again",
            group: "This query",
            label: "Preview every stage again",
            icon: faArrowsRotate,
            keywords: "pipeline documents sample refresh",
            run: again,
          },
          {
            id: "pipeline:on",
            group: "This query",
            label: "Turn every stage on",
            icon: faToggleOn,
            keywords: "pipeline comment enable",
            run: allOn,
          },
        ]
      : [],
  );

  const pick = (at: number) => {
    shownAt.set(tab.id, at);
    editor.current?.setCursor(at);
    latest.current = liveOf(text);
    entered.current = false;
    setTurn(turn + 1);
  };
  const pickPipeline = (label: string) => (
    <wa-select
      size="s"
      label={label}
      className="inline-label stages-pick"
      value={shown ? String(live.pipeline!.offset) : ""}
      placeholder="Pick one"
      onInput={(e) => {
        const value = String((e.target as WaSelect).value ?? "");
        if (value !== "") {
          pick(utf16Index(text, Number(value)));
        }
      }}
    >
      {places.map((place) => (
        <wa-option key={place.offset} value={String(place.offset)}>
          line {formatCount(place.line)} · {place.collection || "db"}.aggregate
        </wa-option>
      ))}
    </wa-select>
  );
  const elsewhere = places.length > (shown ? 1 : 0);

  const items: ToolbarItem[] = [
    ...(shown && elsewhere && beside ? [{ id: "pipeline", slot: pickPipeline("Pipeline") }] : []),
    ...(shown
      ? [
          {
            id: "sample",
            grow: true,
            basis: 16,
            slot: (
              <wa-select
                size="s"
                label="Previews read"
                className="inline-label stages-sample"
                value={choice}
                onInput={(e) =>
                  set({ previews: String((e.target as WaSelect).value) as SampleChoice })
                }
              >
                {SAMPLES.map(({ value }) => (
                  <wa-option key={value} value={value}>
                    {sampleLabel(value, size)}
                  </wa-option>
                ))}
              </wa-select>
            ),
          },
          ...(auto
            ? []
            : [
                {
                  id: "all",
                  label: "Preview all",
                  keep: 2,
                  why: "Each stage, in order",
                  onSelect: () => {
                    setStopped(new Set());
                    setAsked(new Set(hashes));
                  },
                },
              ]),
          {
            id: "again",
            label: "Preview again",
            icon: faArrowsRotate,
            keep: 1,
            why: "Reads every stage again, and draws another sample",
            onSelect: again,
          },
        ]
      : []),
    {
      id: "text",
      label: "Back to the text",
      icon: faCode,
      keep: 3,
      onSelect: () => onLeave(),
    },
    ...(shown
      ? [
          {
            id: "auto",
            label: "Preview as I type",
            place: "more" as const,
            checked: auto,
            why: "Off, a stage is read when it is asked for",
            onSelect: () => set({ previewsWait: auto }),
          },
          {
            id: "documents",
            label: "Documents beside the stages",
            place: "more" as const,
            checked: !tab.previewsHidden,
            onSelect: () => set({ previewsHidden: !tab.previewsHidden }),
          },
          {
            id: "all-on",
            label: "Turn every stage on",
            icon: faToggleOn,
            place: "more" as const,
            disabled: held !== "" || !live.cards.some((c) => c.off),
            why: held,
            onSelect: allOn,
          },
        ]
      : []),
  ];

  const drop = (over: number, side: "before" | "after") => {
    const from = live.cards.findIndex((c) => c.id === dragged.current);
    if (from < 0) {
      return false;
    }
    const slot = over + (side === "after" ? 1 : 0);
    const to = slot > from ? slot - 1 : slot;
    if (to !== from) {
      void act(live.cards[from]!.id, { is: "move", to });
    }
    return true;
  };
  const addRow = (at: number, last: boolean) => (
    <AddStage
      label={last ? "Add a stage" : `Add a stage at ${at + 1}`}
      operators={operators?.operators ?? []}
      disabled={held}
      autoFocus={adding === at}
      onAdd={(operator) => void add(operator, at)}
      onCancel={last ? undefined : () => setAdding(null)}
    />
  );

  return (
    <div className="stages">
      <Toolbar label="Stages" className="stages-toolbar" items={items} />
      <div ref={list} className="stages-body" data-beside={beside && !tab.previewsHidden}>
        <p className="wa-visually-hidden" role="status">
          {said}
        </p>
        {lost !== null && (
          <ErrorCallout
            title="The pipeline was not read"
            error={lost}
            onRetry={() => setTurn(turn + 1)}
          />
        )}
        {refused?.kind === PipelineRefusal.EMPTY && (
          <StartPipeline
            catalog={catalog}
            onStart={(name) => {
              editor.current?.rewrite(`${collectionCall(name)}.aggregate([])`);
              editor.current?.setCursor(0);
            }}
          />
        )}
        {refused?.kind === PipelineRefusal.OTHER && (
          <EmptyState
            icon={faLayerGroup}
            title="No pipeline at the cursor"
            actions={
              <>
                {elsewhere && pickPipeline("Pipeline")}
                <wa-button appearance="outlined" onClick={() => onLeave()}>
                  Back to the text
                </wa-button>
              </>
            }
          >
            Stages show an aggregate([…]). {sentence(refused.message)}
          </EmptyState>
        )}
        {refused?.kind === PipelineRefusal.UNREADABLE && (
          <ErrorCallout title="This pipeline can’t be read" error={new Error(refused.message)}>
            <wa-button size="s" appearance="outlined" onClick={() => onLeave(refused.at)}>
              Show it in the text
            </wa-button>
          </ErrorCallout>
        )}
        {shown && (
          <>
            {elsewhere && !beside && pickPipeline("Pipeline")}
            <div className="stages-note text-quiet">
              <span>{headNote(live, choice, size, seconds)}</span>
              {writing >= 0 && (
                <span>
                  <span className="chip chip-warning">writes</span> Stage {writing + 1} is{" "}
                  <span className="mono">{live.cards[writing]!.operator}</span>. Previews stop
                  before it.
                </span>
              )}
              {inTransaction && (
                <span>
                  Previews run outside this tab’s transaction and don’t see what it has not
                  committed.
                </span>
              )}
              {live.pipeline!.rest.map((part) => (
                <button
                  key={part.offset}
                  type="button"
                  className="chip chip-quiet chip-menu"
                  aria-label={`Show ${part.name} in the text`}
                  onClick={() => onLeave(utf16Index(live.read, part.offset))}
                >
                  {part.name}
                </button>
              ))}
            </div>
            {removed && removed.text === text && (
              <p className="stage-note stages-removed" role="status">
                {removed.name}.
                <wa-button size="s" appearance="plain" onClick={() => editor.current?.undo()}>
                  Undo
                </wa-button>
              </p>
            )}
            {live.cards.length === 0 && (
              <p className="stage-note">
                No stage yet: every document{collection && ` of ${collection}`} comes out.
              </p>
            )}
            <ol className="stage-list">
              {live.cards.map((card, i) => {
                const state = states[i]!;
                const behind =
                  live.read !== live.text &&
                  live.touched !== undefined &&
                  i >= live.cards.findIndex((c) => c.id === live.touched);
                const now = behind && state.is === "done" ? { is: "reading" as const } : state;
                return (
                  <Fragment key={card.id}>
                    {adding === i && <li className="stage-add-row">{addRow(i, false)}</li>}
                    <StageCard
                      ref={(handle) => {
                        if (handle) {
                          editors.current.set(card.id, handle);
                        } else {
                          editors.current.delete(card.id);
                        }
                      }}
                      card={card}
                      index={i}
                      count={live.cards.length}
                      text={text.slice(card.from, card.to)}
                      before={live.read.slice(live.statement.from, live.array.from)}
                      catalog={catalog}
                      message={
                        live.broken
                          ? live.broken.id === card.id
                            ? live.broken.message
                            : ""
                          : (card.fault ?? "")
                      }
                      held={held}
                      explains={explains}
                      dragging={drag.over !== undefined && dragged.current === card.id}
                      drop={drag.over === i ? drag.side : undefined}
                      documents={
                        tab.previewsHidden ? undefined : (
                          <StageDocuments
                            card={card}
                            index={i}
                            state={now}
                            earlier={kept.current.get(card.id)}
                            collection={collection}
                            seconds={seconds}
                            folded={!beside}
                            counting={counts.get(hashes[i]!)}
                            runToHere={
                              <wa-button
                                size="s"
                                appearance="plain"
                                disabled={held !== ""}
                                onClick={() => void act(card.id, { is: "run" })}
                              >
                                Run to here
                                <span className="wa-visually-hidden">, stage {i + 1}</span>
                              </wa-button>
                            }
                            onPreview={() => ask(i)}
                            onStop={() => {
                              setStopped((was) => new Set(was).add(hashes[i]!));
                              void queries.cancelQueries({ queryKey: keys[i]! });
                            }}
                            onCount={() => void count(i)}
                            onWhole={() => set({ previews: "whole" })}
                            onOpen={(preview, row) =>
                              setViewer({
                                columns: documentColumn,
                                rows: preview.documents.map((doc, n) => ({
                                  __i: n,
                                  [field(0)]: doc,
                                })),
                                rowIndex: row,
                                col: 0,
                              })
                            }
                          />
                        )
                      }
                      onAct={(what) => void act(card.id, what)}
                      onDrag={(on) => {
                        dragged.current = on ? card.id : null;
                        setDrag({});
                      }}
                      onOver={(side) => {
                        if (dragged.current === null) {
                          return false;
                        }
                        if (drag.over !== i || drag.side !== side) {
                          setDrag({ over: i, side });
                        }
                        return true;
                      }}
                      onDrop={(side) => drop(i, side)}
                      onChange={(stage) => change(card.id, stage)}
                      onCursor={(at) => {
                        const place = latest.current!.cards.find((c) => c.id === card.id);
                        if (place) {
                          editor.current?.setCursor(place.from + at);
                        }
                      }}
                      onUndo={() => editor.current?.undo()}
                      onRedo={() => editor.current?.redo()}
                      onRun={onRun}
                      onSave={onSave}
                    />
                  </Fragment>
                );
              })}
            </ol>
            {addRow(live.cards.length, true)}
          </>
        )}
      </div>
      <CellViewer
        cell={viewer}
        onClose={() => setViewer(null)}
        onMove={(dr, dc) => setViewer((v) => (v ? movedCell(v, dr, dc) : v))}
      />
    </div>
  );
}

/** sentence is the server's words as one: a capital and a stop. */
const sentence = (words: string) => `${words.slice(0, 1).toUpperCase()}${words.slice(1)}.`;

function StartPipeline({
  catalog,
  onStart,
}: {
  catalog: MongoCatalog;
  onStart: (collection: string) => void;
}) {
  const [name, setName] = useState("");
  const names =
    catalog.schemas.find((s) => s.name === catalog.defaultSchema)?.relations.map((r) => r.name) ??
    [];
  return (
    <EmptyState
      icon={faLayerGroup}
      title="No pipeline yet"
      actions={
        <>
          <wa-combobox
            size="s"
            label="Collection"
            className="mono-value"
            allow-custom-value
            inputValue={name}
            onInput={(e) => setName((e.target as WaCombobox).inputValue)}
          >
            {names.map((collection, i) => (
              <wa-option key={collection} value={`s${i}`}>
                {collection}
              </wa-option>
            ))}
          </wa-combobox>
          <wa-button
            size="s"
            appearance="outlined"
            disabled={name.trim() === ""}
            onClick={() => onStart(name.trim())}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPlus} />
            </span>
            Start a pipeline
          </wa-button>
        </>
      }
    >
      A pipeline is a list of stages, each working on the documents of the one before it.
    </EmptyState>
  );
}
