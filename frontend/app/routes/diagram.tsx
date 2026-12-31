import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faDiagramProject } from "@fortawesome/sharp-solid-svg-icons/faDiagramProject";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { faExpand } from "@fortawesome/sharp-solid-svg-icons/faExpand";
import { faFileExport } from "@fortawesome/sharp-solid-svg-icons/faFileExport";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faMagnifyingGlassMinus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassMinus";
import { faMagnifyingGlassPlus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassPlus";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { drawingPictures } from "~/components/export-dropdown";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { Diagram, type DiagramHandle } from "~/diagram/diagram";
import { DiagramExport, exportDiagram, type Exported } from "~/diagram/export";
import { DRAW_ALL, layout, listed, matches, neighbours, shown } from "~/diagram/layout";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { client } from "~/lib/api";
import { can } from "~/lib/engine";
import { typed } from "~/lib/events";
import { useNarrow } from "~/lib/narrow";
import { useScheme } from "~/lib/scheme";
import { catalogQuery } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { openDbml, openDocument } from "~/tools/open";
import { useWorkspace } from "~/workspace/context";
import { diagramHref, tabHref } from "~/workspace/store";

/** STARTS is how many tables a schema too large to draw whole offers to start from. */
const STARTS = 6;
/**
 * A pane this wide, in rem, holds Centre on, the filter, Export, and the count of matches in one row; a narrower
 * one gives the filter a row of its own, as a table's rows give their condition.
 */
const ONE_ROW = 44;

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
  const drawn = useMemo(
    () => listed(shown(tables, keys, centre, added), keys),
    [tables, keys, centre, added],
  );
  const placed = useMemo(() => layout(drawn, keys), [drawn, keys]);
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
    const byName = new Map(drawn.map((t) => [t.name, t]));
    return (name: string) => {
      const t = byName.get(name);
      return t !== undefined && !matches(t, needle);
    };
  }, [drawn, needle]);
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
  const view = useRef<DiagramHandle>(null);
  const centreOn = (name: string | undefined) => {
    setCentre(name);
    setAdded(new Set());
  };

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
      group: "Centre the diagram on",
      label: t.name,
      detail: schema,
      icon: faTable,
      run: () => centreOn(t.name),
    })),
  ]);

  const schemas = (catalog.data?.schemas ?? []).map((s) => s.name);
  const pane = useRef<HTMLDivElement>(null);
  const oneRow = !useNarrow(pane, ONE_ROW);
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
  const tools: ToolbarItem[] = [
    ...(tables.length > 1
      ? [
          {
            id: "centre",
            // Without the filter beside it, Centre on takes the row's room, and Export keeps the bar's end.
            grow: !oneRow,
            basis: 8,
            slot: (
              <wa-select
                size="s"
                label="Centre on"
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
            ),
          },
        ]
      : []),
    ...(oneRow ? [{ id: "filter", grow: true, basis: 8, slot: filter }] : []),
    ...(drawn.length > 0
      ? [{ id: "export", slot: <DiagramExport of={exported} documents={documents} /> }]
      : []),
  ];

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
      {!oneRow && <div className="diagram-filter-row">{filter}</div>}
      {d?.truncated && (
        <p className="pane-note">
          The first {formatCount(tables.length)} tables by name: this database's catalog is read a
          table at a time.
        </p>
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
      ) : tables.length === 0 ? (
        <div className="pane-state">
          <EmptyState icon={faDiagramProject} title={`No tables in ${schema}`}>
            A diagram draws a schema's tables and the foreign keys between them. Pick another schema
            above.
          </EmptyState>
        </div>
      ) : drawn.length === 0 && large ? (
        <div className="pane-state">
          <EmptyState
            icon={faDiagramProject}
            title="Pick a table to centre on"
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
            pick one to centre on, and the tables one key from it are drawn.
          </EmptyState>
        </div>
      ) : drawn.length === 0 ? (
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
        <Diagram
          ref={view}
          schema={schema}
          layout={placed}
          dimmed={dimmed}
          hidden={hidden}
          onOpen={(s, name) => void navigate(tabHref(connection.id, store.openTable(s, name)))}
          onAdd={(name) => setAdded((a) => new Set([...a, name]))}
        />
      )}
    </div>
  );
}
