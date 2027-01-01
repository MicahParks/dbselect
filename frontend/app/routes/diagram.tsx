import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faArrowRotateLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateLeft";
import { faArrowRotateRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRotateRight";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faDiagramProject } from "@fortawesome/sharp-solid-svg-icons/faDiagramProject";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { faExpand } from "@fortawesome/sharp-solid-svg-icons/faExpand";
import { faFileArrowDown } from "@fortawesome/sharp-solid-svg-icons/faFileArrowDown";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faMagnifyingGlassMinus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassMinus";
import { faMagnifyingGlassPlus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassPlus";
import { faPenRuler } from "@fortawesome/sharp-solid-svg-icons/faPenRuler";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useIsMutating, useQuery } from "@tanstack/react-query";
import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { drawingPictures } from "~/components/export-dropdown";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { idOf, stagedCount, unstaged } from "~/diagram/design";
import { blockedBy, DesignBar, designKey, saveSql } from "~/diagram/design-bar";
import { DesignPanel } from "~/diagram/design-panel";
import { type DesignMode, Diagram, type DiagramHandle } from "~/diagram/diagram";
import { DiagramExport, exportDiagram, type Exported } from "~/diagram/export";
import { designed } from "~/diagram/fit";
import {
  DRAW_ALL,
  type Layout,
  layout,
  listed,
  matches,
  neighbours,
  shown,
} from "~/diagram/layout";
import { placeOver } from "~/diagram/place";
import { designReason, useDesigner } from "~/diagram/use-designer";
import { RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { type ChangedTable, ChangedTableReason } from "~/gen/dbselect/v1/schema_compare_pb";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { own, typed } from "~/lib/events";
import { useNarrow } from "~/lib/narrow";
import { useScheme } from "~/lib/scheme";
import { catalogQuery } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { changesLabel } from "~/table/store";
import { openDbml, openDocument } from "~/tools/open";
import { useWorkspace } from "~/workspace/context";
import { diagramHref, tabHref } from "~/workspace/store";

/** STARTS is how many tables a schema too large to draw whole offers to start from. */
const STARTS = 6;
/**
 * A pane this wide, in rem, holds Design, Center on, the filter with its placeholder whole, Export, and the count
 * of matches in one row; a narrower one gives the filter a row of its own, as a table's rows give their condition.
 */
const ONE_ROW = 50;
/** BESIDE is a pane this wide, in rem, which holds the design panel beside the diagram; under it the panel is a drawer. */
const BESIDE = 52;

const nothing: Layout = { nodes: [], edges: [], width: 0, height: 0 };

export default function DiagramTab() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const schema = useParams<{ schema: string }>().schema ?? "";
  const [params] = useSearchParams();
  const focus = params.get("focus") ?? undefined;
  useEffect(() => {
    store.openDiagram(schema);
  }, [store, schema]);

  const catalog = useQuery(catalogQuery(connection.id, false));
  const diagram = useQuery({
    queryKey: ["diagram", connection.id, schema],
    queryFn: () => client.getSchemaDiagram({ connectionId: connection.id, schema }),
  });
  const [needle, setNeedle] = useState("");
  const [centre, setCentre] = useState<string | undefined>(focus);
  const [added, setAdded] = useState<ReadonlySet<string>>(new Set());
  useEffect(() => {
    setCentre(focus);
    setAdded(new Set());
  }, [focus, schema]);

  const d = diagram.data?.diagram;
  const tables = useMemo(() => d?.tables ?? [], [d]);
  const keys = useMemo(() => d?.foreignKeys ?? [], [d]);
  const large = tables.length > DRAW_ALL;
  const view = useRef<DiagramHandle>(null);
  const designer = useDesigner(schema, d, view);
  const { staged, on } = designer.design;
  const reason = designReason(connection);
  const designing = on && reason === "";
  const pending = stagedCount(staged);
  const drawn = useMemo(() => {
    const some = shown(tables, keys, centre, added);
    return designing
      ? designed({ tables: some, foreignKeys: keys, truncated: false }, unstaged, schema, []).tables
      : listed(some, keys);
  }, [tables, keys, centre, added, designing, schema]);
  // The schema read again as it was keeps its layout, and with it the view: only what differs is placed again.
  const shape = JSON.stringify([drawn, keys]);
  const base = useMemo(() => (drawn.length === 0 ? nothing : layout(drawn, keys)), [shape]);
  const staging = useMemo(() => {
    const over = designing ? designer.drawn : undefined;
    if (!over) {
      return base;
    }
    const known = new Set(base.nodes.map((n) => n.id));
    const at = new Map(staged.created.map((t) => [idOf(t), t.at]));
    const mine = over.tables.filter((t) => known.has(t.id ?? "") || at.has(t.id ?? ""));
    return placeOver(base, mine, over.keys, at);
  }, [base, designing, designer.drawn, staged.created]);
  const busy = useIsMutating({ mutationKey: designKey(connection.id, schema) }) > 0;
  // While an Apply works, and the schema is read again after it, the diagram stays as it was applied.
  const last = useRef({ schema, placed: staging, frame: base });
  if (!busy || last.current.schema !== schema) {
    last.current = { schema, placed: staging, frame: base };
  }
  const { placed, frame } = last.current;
  const exported = useMemo(
    (): Exported => ({ connectionId: connection.id, schema, layout: placed }),
    [connection.id, schema, placed],
  );
  // The palette's pictures are drawn on the scheme the page shows.
  const backdrop = useScheme().dark ? "dark" : "light";
  const hidden = useMemo(() => {
    const names = new Set(drawn.map((t) => t.name));
    const out = new Map<string, number>();
    for (const t of drawn) {
      const more = [...neighbours(t.name, keys)].filter((n) => !names.has(n)).length;
      if (more > 0) {
        out.set(t.name, more);
      }
    }
    return out;
  }, [drawn, keys]);
  const dimmed = useMemo(() => {
    const byName = new Map(
      placed.nodes.flatMap((n) =>
        n.table
          ? ([
              [n.id, n.table],
              [n.name, n.table],
            ] as const)
          : [],
      ),
    );
    return (name: string) => {
      const t = byName.get(name);
      return t !== undefined && !matches(t, needle);
    };
  }, [placed, needle]);
  const matched = useMemo(() => drawn.filter((t) => matches(t, needle)).length, [drawn, needle]);
  // The tables most keys reach: where a schema too large to draw whole is best entered.
  const starts = useMemo(
    () =>
      tables
        .map((t) => ({ name: t.name, reach: neighbours(t.name, keys).size }))
        .sort((a, b) => b.reach - a.reach || a.name.localeCompare(b.name))
        .slice(0, STARTS),
    [tables, keys],
  );
  const centreOn = (name: string | undefined) => {
    setCentre(name);
    setAdded(new Set());
  };

  const pane = useRef<HTMLDivElement>(null);
  const oneRow = !useNarrow(pane, ONE_ROW);
  const beside = !useNarrow(pane, BESIDE);
  const { undo, redo } = designer.design;
  const { actions, problems, selected } = designer;
  const blocked = blockedBy(designer);
  const turn = (next: boolean) => {
    designer.store.turn(schema, next);
    if (!next) {
      designer.select(undefined);
    }
  };
  const addTable = (at?: { x: number; y: number }) => {
    designer.store.turn(schema, true);
    actions.addTable(placed.nodes, at ?? view.current?.centre() ?? { x: 240, y: 160 });
  };
  const leave = () => {
    const from = selected;
    designer.select(undefined);
    view.current?.focus(from);
  };
  const mode: DesignMode | undefined = designing
    ? {
        selected,
        flash: designer.flash,
        busy,
        onSelect: designer.select,
        onEdit: designer.edit,
        onLeave: leave,
        onAddTable: addTable,
        onKey: actions.drawKey,
        onRemove: actions.remove,
      }
    : undefined;
  useUndoKeys(pane, designing && !busy, actions.undo, actions.redo);

  // since is when the schema was read that the changes waiting now were first staged against.
  const since = useRef(0);
  if (pending === 0 || since.current === 0) {
    since.current = diagram.dataUpdatedAt;
  }
  const [refused, setRefused] = useState<{ tables: ChangedTable[]; since: number }>();
  useEffect(() => setRefused(undefined), [schema, pending === 0]);
  const onChanged = useCallback((changed: ChangedTable[]) => {
    setRefused({ tables: changed, since: since.current });
    since.current = Date.now();
  }, []);

  const documents = can(connection, Capability.SCHEMA_DOCUMENT);
  useCommands((): Command[] => [
    {
      id: "diagram:fit",
      group: "ER diagram",
      label: "Fit to pane",
      detail: "0",
      icon: faExpand,
      run: () => view.current?.fit(),
    },
    {
      id: "diagram:in",
      group: "ER diagram",
      label: "Zoom in",
      detail: "+",
      icon: faMagnifyingGlassPlus,
      run: () => view.current?.zoom(1.25),
    },
    {
      id: "diagram:out",
      group: "ER diagram",
      label: "Zoom out",
      detail: "-",
      icon: faMagnifyingGlassMinus,
      run: () => view.current?.zoom(1 / 1.25),
    },
    ...(drawn.length > 0
      ? [
          {
            id: "diagram:mermaid",
            group: "ER diagram",
            label: "Copy as Mermaid",
            icon: faCopy,
            keywords: "export",
            run: () => void exportDiagram(exported, "mermaid"),
          },
          {
            id: "diagram:plantuml",
            group: "ER diagram",
            label: "Copy as PlantUML",
            icon: faCopy,
            keywords: "export",
            run: () => void exportDiagram(exported, "plantuml"),
          },
          {
            id: "diagram:dbml",
            group: "ER diagram",
            label: "Copy as DBML",
            icon: faCopy,
            keywords: "export dbdiagram",
            run: () => void exportDiagram(exported, "dbml"),
          },
          {
            id: "diagram:dbml-file",
            group: "ER diagram",
            label: "Download DBML",
            icon: faDownload,
            keywords: "export dbdiagram file save",
            run: () => void exportDiagram(exported, "dbml-file"),
          },
          ...(["png", "svg"] as const).map((picture) => ({
            id: `diagram:${picture}`,
            group: "ER diagram",
            label: drawingPictures[picture],
            detail: `${backdrop === "dark" ? "Dark" : "Light"} backdrop`,
            icon: faDownload,
            keywords: "export image picture",
            run: () => void exportDiagram(exported, `${picture}:${backdrop}`),
          })),
        ]
      : []),
    ...(reason === ""
      ? [
          {
            id: "diagram:design",
            group: "ER diagram",
            label: designing ? "Design: turn off" : "Design: turn on",
            detail: schema,
            icon: faPenRuler,
            keywords: "edit draw tables foreign keys model",
            run: () => turn(!designing),
          },
          {
            id: "diagram:add-table",
            group: "ER diagram",
            label: "Add table",
            detail: designing ? "N" : schema,
            icon: faPlus,
            keywords: "design draw new create",
            run: () => addTable(),
          },
        ]
      : []),
    ...(designing && undo && !busy
      ? [
          {
            id: "diagram:undo",
            group: "ER diagram",
            label: "Undo",
            detail: undo.label,
            icon: faArrowRotateLeft,
            keywords: "design step back",
            run: actions.undo,
          },
        ]
      : []),
    ...(designing && redo && !busy
      ? [
          {
            id: "diagram:redo",
            group: "ER diagram",
            label: "Redo",
            detail: redo.label,
            icon: faArrowRotateRight,
            keywords: "design step again",
            run: actions.redo,
          },
        ]
      : []),
    ...(pending > 0 && blocked === "" && !busy
      ? [
          {
            id: "diagram:save-sql",
            group: "ER diagram",
            label: "Save pending changes as SQL…",
            detail: changesLabel(pending),
            icon: faFileArrowDown,
            keywords: "design ddl script file download",
            run: () => void saveSql(connection.id, schema, staged, keys),
          },
        ]
      : []),
    {
      id: "diagram:dbml-schema",
      group: "ER diagram",
      label: "Export schema as DBML…",
      detail: schema,
      icon: faFileExport,
      keywords: "export dbdiagram whole save copy",
      run: () => openDbml(schema),
    },
    ...(documents
      ? [
          {
            id: "diagram:document",
            group: "ER diagram",
            label: "Document schema…",
            detail: schema,
            icon: faFileLines,
            keywords: "documentation data dictionary html markdown export",
            run: () => openDocument({ schema }),
          },
        ]
      : []),
    ...(centre !== undefined && !large
      ? [
          {
            id: "diagram:all",
            group: "ER diagram",
            label: `Draw all of ${schema}`,
            icon: faDiagramProject,
            run: () => centreOn(undefined),
          },
        ]
      : []),
    ...tables.map((t) => ({
      id: `diagram:centre:${t.name}`,
      group: "Center the diagram on",
      label: t.name,
      detail: schema,
      icon: faTable,
      run: () => centreOn(t.name),
    })),
  ]);

  const schemas = (catalog.data?.schemas ?? []).map((s) => s.name);
  const referenced = useMemo(
    () =>
      (catalog.data?.schemas ?? []).flatMap((s) =>
        s.relations
          .filter((r) => r.kind === RelationKind.TABLE || r.kind === RelationKind.PARTITIONED_TABLE)
          .map((r) => ({ schema: s.name, name: r.name })),
      ),
    [catalog.data],
  );
  const filter = (
    <wa-input
      size="s"
      label="Filter"
      className="label-hidden diagram-filter"
      placeholder="Dim all but a table or column…"
      type="search"
      with-clear
      value={needle}
      onInput={(e) => setNeedle(String(typed(e)))}
    >
      <span slot="start">
        <FontAwesomeIcon icon={faMagnifyingGlass} />
      </span>
    </wa-input>
  );
  const centring = (
    <wa-select
      size="s"
      label="Center on"
      className="inline-label diagram-centre"
      placeholder={large ? "Pick a table" : "All tables"}
      value={centre ?? ""}
      with-clear={!large}
      onInput={(e) => {
        const next = String((e.target as WaSelect).value ?? "");
        centreOn(next === "" ? undefined : next);
      }}
    >
      {tables.map((t) => (
        <wa-option key={t.name} value={t.name}>
          {t.name}
        </wa-option>
      ))}
    </wa-select>
  );
  // In a narrow pane Design's tools take the bar, and Center on goes to the filter's row.
  const centreBelow = !oneRow && designing;
  const switchId = useId();
  const tools: ToolbarItem[] = [
    ...(d
      ? [
          {
            id: "design",
            slot: (
              <>
                <wa-switch
                  id={switchId}
                  size="s"
                  className="diagram-design"
                  checked={designing}
                  disabled={reason !== "" || busy}
                  onInput={(e) => turn((e.target as WaSwitch).checked)}
                >
                  <FontAwesomeIcon icon={faPenRuler} /> Design
                </wa-switch>
                <wa-tooltip for={switchId}>
                  {reason ||
                    "Add tables, columns, and keys by drawing. Nothing changes until Apply."}
                </wa-tooltip>
              </>
            ),
          },
        ]
      : []),
    ...(designing
      ? [
          {
            id: "add-table",
            label: "Add table",
            icon: faPlus,
            place: "pinned" as const,
            appearance: "outlined" as const,
            iconOnly: !oneRow,
            disabled: busy,
            hint: "N",
            why: "Add a table on free paper",
            onSelect: () => addTable(),
          },
          {
            id: "undo",
            label: "Undo",
            icon: faArrowRotateLeft,
            place: "pinned" as const,
            iconOnly: true,
            disabled: busy || !undo,
            hint: "Ctrl+Z",
            why: undo ? `Undo: ${undo.label}` : "Nothing to undo",
            onSelect: actions.undo,
          },
          {
            id: "redo",
            label: "Redo",
            icon: faArrowRotateRight,
            place: "pinned" as const,
            iconOnly: true,
            disabled: busy || !redo,
            hint: "Ctrl+Shift+Z",
            why: redo ? `Redo: ${redo.label}` : "Nothing to redo",
            onSelect: actions.redo,
          },
        ]
      : []),
    ...(tables.length > 1 && !centreBelow
      ? [
          {
            id: "centre",
            // Without the filter beside it, Center on takes the row's room, and Export keeps the bar's end.
            grow: !oneRow,
            basis: 8,
            slot: centring,
          },
        ]
      : []),
    ...(oneRow ? [{ id: "filter", grow: true, basis: 8, slot: filter }] : []),
    ...(placed.nodes.length > 0
      ? [
          {
            id: "export",
            slot: (
              <DiagramExport
                of={exported}
                documents={documents}
                pending={designing && pending > 0 ? changesLabel(pending) : undefined}
              />
            ),
          },
        ]
      : []),
  ];

  const panel = designing && selected !== undefined && d && (
    <DesignPanel
      designer={designer}
      live={d}
      tables={referenced}
      onOpenTable={(name) => void navigate(tabHref(connection.id, store.openTable(schema, name)))}
      onClose={leave}
    />
  );
  // Until the schema is read again after an Apply, what it made and dropped is not in it as read.
  const misfits = busy ? [] : problems.filter((p) => p.misfit);

  return (
    <div ref={pane} className="tab-pane">
      <header className="pane-head">
        <FontAwesomeIcon icon={faDiagramProject} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">ER diagram</h1>
        <wa-select
          size="s"
          label="Schema"
          className="inline-label diagram-schema"
          value={schema}
          onInput={(e) => {
            const next = String((e.target as WaSelect).value);
            if (next !== "" && next !== schema) {
              void navigate(diagramHref(connection.id, next));
            }
          }}
        >
          {(schemas.includes(schema) ? schemas : [schema, ...schemas]).map((s) => (
            <wa-option key={s} value={s}>
              {s}
            </wa-option>
          ))}
        </wa-select>
        <div className="pane-facts">
          {d && (
            <span>
              {drawn.length === tables.length
                ? countOf(tables.length, "table")
                : `${formatCount(drawn.length)} of ${countOf(tables.length, "table")}`}
            </span>
          )}
          {d && <span>{countOf(placed.edges.length, "key")}</span>}
        </div>
      </header>
      <Toolbar
        label="ER diagram"
        items={tools}
        end={
          needle.trim() !== "" && drawn.length > 0 ? (
            <span>
              {formatCount(matched)} of {formatCount(drawn.length)} match
            </span>
          ) : undefined
        }
      />
      {!oneRow && (
        <div className="diagram-filter-row">
          {centreBelow && tables.length > 1 && centring}
          {filter}
        </div>
      )}
      {d?.truncated && (
        <p className="pane-note">
          The first {formatCount(tables.length)} tables by name: this database's catalog is read a
          table at a time.
        </p>
      )}
      {(refused || misfits.length > 0 || designer.done > 0) && (
        <ChangedUnderneath
          schema={schema}
          refused={refused}
          since={refused?.since ?? since.current}
          pending={pending}
          misfits={misfits.length}
          done={designer.done}
          onShow={() => {
            turn(true);
            const first = misfits[0]?.table;
            if (first !== undefined && !placed.nodes.some((n) => n.id === first)) {
              centreOn(first);
            }
            designer.select(first);
            // The panel scrolls to it once it opens, and is not opened anew where it shows this table already.
            pane.current?.querySelector(".er-problem")?.scrollIntoView({ block: "nearest" });
          }}
          onDismiss={() => {
            setRefused(undefined);
            designer.forgetDone();
          }}
        />
      )}
      {diagram.isPending ? (
        <div className="pane-state" data-busy="true">
          <Busy>Reading the tables of {schema} and their keys…</Busy>
        </div>
      ) : diagram.error ? (
        <div className="pane-state">
          <ErrorCallout
            title="The diagram could not be read"
            error={diagram.error}
            onRetry={() => void diagram.refetch()}
            retrying={diagram.isFetching}
          />
        </div>
      ) : tables.length === 0 && placed.nodes.length === 0 ? (
        <div className="pane-state">
          <EmptyState
            icon={faDiagramProject}
            title={`No tables in ${schema}`}
            actions={
              reason === "" && (
                <wa-button variant="brand" className="cta" onClick={() => addTable()}>
                  Add table
                </wa-button>
              )
            }
          >
            A diagram draws a schema's tables and the foreign keys between them.{" "}
            {reason === "" ? "Draw its first table, or pick" : "Pick"} another schema above.
          </EmptyState>
        </div>
      ) : drawn.length === 0 && placed.nodes.length === 0 && large ? (
        <div className="pane-state">
          <EmptyState
            icon={faDiagramProject}
            title="Pick a table to center on"
            actions={starts.map((t) => (
              <wa-button
                key={t.name}
                size="s"
                appearance="outlined"
                className="mono"
                onClick={() => centreOn(t.name)}
              >
                {t.name}
              </wa-button>
            ))}
          >
            {schema} has {formatCount(tables.length)} tables, more than {DRAW_ALL} drawn at once:
            pick one to center on, and the tables one key from it are drawn.
          </EmptyState>
        </div>
      ) : drawn.length === 0 && placed.nodes.length === 0 ? (
        <div className="pane-state">
          <EmptyState
            icon={faDiagramProject}
            title={`${centre} is not a table of ${schema}`}
            actions={
              <wa-button appearance="outlined" onClick={() => centreOn(undefined)}>
                Draw all of {schema}
              </wa-button>
            }
          >
            A diagram draws tables and the foreign keys between them: a view has none.
          </EmptyState>
        </div>
      ) : (
        <div className="diagram-body">
          <Diagram
            ref={view}
            schema={schema}
            layout={placed}
            frame={frame}
            design={mode}
            dimmed={dimmed}
            hidden={hidden}
            onOpen={(s, name) => void navigate(tabHref(connection.id, store.openTable(s, name)))}
            onAdd={(name) => setAdded((a) => new Set([...a, name]))}
          />
          {beside && panel && (
            <aside className="er-panel panel" aria-label="Table design">
              {panel}
            </aside>
          )}
        </div>
      )}
      {!beside && (
        <wa-drawer
          className="er-panel-drawer"
          label="Table design"
          placement="bottom"
          open={Boolean(panel)}
          light-dismiss
          onwa-after-hide={own(() => designer.select(undefined))}
        >
          {panel}
          <wa-button slot="footer" variant="brand" onClick={leave}>
            Done
          </wa-button>
        </wa-drawer>
      )}
      {d && pending > 0 && <DesignBar designer={designer} keys={keys} onChanged={onChanged} />}
    </div>
  );
}

/** useUndoKeys runs undo on Ctrl+Z and redo on Ctrl+Shift+Z, but in a field, whose own they are, or over a dialog. */
function useUndoKeys(
  pane: { current: HTMLElement | null },
  on: boolean,
  undo: () => void,
  redo: () => void,
) {
  const latest = useRef({ undo, redo });
  latest.current = { undo, redo };
  useEffect(() => {
    if (!on) {
      return;
    }
    const onKey = (event: KeyboardEvent) => {
      const elsewhere = event
        .composedPath()
        .some((el) => el instanceof Element && /^(input|textarea|wa-dialog)$/.test(el.localName));
      const pressed = (event.ctrlKey || event.metaKey) && !event.altKey;
      const key = event.key.toLowerCase();
      const back = key === "z" && !event.shiftKey;
      const again = (key === "z" && event.shiftKey) || (key === "y" && !event.shiftKey);
      if (!pressed || (!back && !again) || elsewhere || !pane.current?.offsetParent) {
        return;
      }
      event.preventDefault();
      latest.current[back ? "undo" : "redo"]();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [on, pane]);
}

const reasons: Partial<Record<ChangedTableReason, string>> = {
  [ChangedTableReason.GONE]: "dropped",
  [ChangedTableReason.EXISTS]: "made there too",
};

/** ChangedUnderneath says the database is not what the changes were staged against, and which of them it leaves. */
function ChangedUnderneath({
  schema,
  refused,
  since,
  pending,
  misfits,
  done,
  onShow,
  onDismiss,
}: {
  schema: string;
  /** refused are the tables an Apply was refused over. */
  refused: { tables: ChangedTable[] } | undefined;
  since: number;
  pending: number;
  misfits: number;
  done: number;
  onShow: () => void;
  onDismiss: () => void;
}) {
  const time = new Date(since).toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
  });
  return (
    <wa-callout variant="warning" className="er-changed enter" role="status">
      <span slot="icon">
        <FontAwesomeIcon icon={faTriangleExclamation} />
      </span>
      <div className="er-changed-body">
        <p>
          <strong>{schema} changed in the database</strong> since this diagram read it at {time}.{" "}
          {misfits > 0 &&
            `${formatCount(misfits)} of your ${changesLabel(pending)} no longer ${misfits === 1 ? "fits and is" : "fit and are"} marked. `}
          {done > 0 &&
            `${countOf(done, "change")} ${done === 1 ? "is" : "are"} already in the database and ${done === 1 ? "was" : "were"} taken off the list. `}
          {refused && "Nothing was applied."}
        </p>
        {refused && (
          <ul aria-label="Tables that changed">
            {refused.tables.map((t) => (
              <li key={t.name}>
                <span className="mono">{t.name}</span>:{" "}
                {reasons[t.reason] ?? `${t.differs.join(", ")} changed`}
              </li>
            ))}
          </ul>
        )}
        {refused && misfits === 0 && pending > 0 && (
          <p>What you staged still fits. Look at its SQL again, then apply.</p>
        )}
        <div className="er-changed-actions">
          {misfits > 0 && (
            <wa-button size="s" appearance="outlined" onClick={onShow}>
              Show the first
            </wa-button>
          )}
          {(refused || done > 0) && (
            <wa-button size="s" appearance="plain" onClick={onDismiss}>
              Dismiss
            </wa-button>
          )}
        </div>
      </div>
    </wa-callout>
  );
}
