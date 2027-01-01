import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/drawer/drawer.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import type WaSwitch from "@awesome.me/webawesome-pro/dist/components/switch/switch.js";
import { faArrowUpRightFromSquare } from "@fortawesome/sharp-solid-svg-icons/faArrowUpRightFromSquare";
import { faChartNetwork } from "@fortawesome/sharp-solid-svg-icons/faChartNetwork";
import { faEllipsis } from "@fortawesome/sharp-solid-svg-icons/faEllipsis";
import { faExpand } from "@fortawesome/sharp-solid-svg-icons/faExpand";
import { faListTree } from "@fortawesome/sharp-solid-svg-icons/faListTree";
import { faLocationCrosshairs } from "@fortawesome/sharp-solid-svg-icons/faLocationCrosshairs";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faMagnifyingGlassMinus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassMinus";
import { faMagnifyingGlassPlus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassPlus";
import { faTableList } from "@fortawesome/sharp-solid-svg-icons/faTableList";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQueries, useQuery } from "@tanstack/react-query";
import { useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import {
  drawingPictures,
  ExportDropdown,
  PictureItems,
  type PictureChoice,
} from "~/components/export-dropdown";
import { EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { ZOOM_STEP } from "~/diagram/pan-zoom";
import { RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { DependencyDirection, DependencyKind } from "~/gen/dbselect/v1/dependency_pb";
import { errorMessage } from "~/lib/api";
import { can, engineName } from "~/lib/engine";
import { own, typed } from "~/lib/events";
import { useNarrow } from "~/lib/narrow";
import { catalogQuery } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { type GraphOf, tabHref } from "~/workspace/store";
import { useOpener } from "./dependency-tree";
import {
  type Answer,
  build,
  fullName,
  type GraphNode,
  type More,
  nodeId,
  type Side,
  sideKey,
  STEP,
} from "./graph";
import { GraphCanvas, type GraphHandle } from "./graph-canvas";
import { sideLabel } from "./graph-drawing";
import { exportGraph } from "./graph-image";
import { found, place } from "./graph-layout";
import { GraphLists } from "./graph-lists";
import { kindWord, type Named, opensLevel } from "./model";
import { NotSeen, ShortList } from "./unseen";
import { levelQuery } from "./use-dependents";

/** BESIDE is a pane this wide, in rem, which holds the lists beside the graph; under it they are a drawer. */
const BESIDE = 60;

const relationKinds: Partial<Record<RelationKind, DependencyKind>> = {
  [RelationKind.VIEW]: DependencyKind.VIEW,
  [RelationKind.MATERIALIZED_VIEW]: DependencyKind.MATERIALIZED_VIEW,
};

/** Ask is one side of a box whose list is asked for. */
interface Ask {
  key: string;
  object: Named;
  direction: DependencyDirection;
}

const both = [DependencyDirection.USED_BY, DependencyDirection.USES];

/**
 * GraphPanel is the graph of what uses one object and what it uses, a box and a side at a time, with the lists of
 * the box selected beside it: the same lists the Structure tab has, which hold everything the graph draws.
 */
export function GraphPanel({ of }: { of: GraphOf }) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const pane = useRef<HTMLDivElement>(null);
  const canvas = useRef<GraphHandle>(null);
  const root = useMemo<Named>(
    () => ({ kind: of.objectKind, schema: of.schema, name: of.name, table: "", id: of.routineId, type: "" }), // prettier-ignore
    [of.objectKind, of.schema, of.name, of.routineId],
  );
  const rootId = nodeId(root);
  const supported = can(connection, Capability.DEPENDENCIES);
  const listed = supported && both.some((direction) => opensLevel(root, direction));

  const [opened, setOpened] = useState<ReadonlyMap<string, Ask>>(new Map());
  const [shown, setShown] = useState<ReadonlyMap<string, number>>(new Map());
  const [all, setAll] = useState(false);
  const [selected, setSelected] = useState(rootId);
  const [needle, setNeedle] = useState("");
  const [last, setLast] = useState("");
  const sought = useRef(0);
  const beside = !useNarrow(pane, BESIDE);
  const [lists, setLists] = useState<boolean>();
  const listing = lists ?? beside;

  const catalog = useQuery(catalogQuery(connection.id, false));
  const kinds = useMemo(() => {
    const found = new Map<string, DependencyKind>();
    for (const schema of catalog.data?.schemas ?? []) {
      for (const r of schema.relations) {
        found.set(`${schema.name}\n${r.name}`, relationKinds[r.kind] ?? DependencyKind.TABLE);
      }
    }
    return found;
  }, [catalog.data]);

  const asks = useMemo<Ask[]>(
    () => [
      ...both
        .filter((direction) => listed && opensLevel(root, direction))
        .map((direction) => ({ key: sideKey(rootId, direction), object: root, direction })),
      ...opened.values(),
    ],
    [listed, root, rootId, opened],
  );
  const reads = useQueries({
    queries: asks.map((ask) => levelQuery(connection.id, ask.object, "", ask.direction)),
  });
  const answers = new Map(asks.map((ask, i) => [ask.key, reads[i]!]));
  const stamp = reads.map((r) => `${r.status}${r.dataUpdatedAt}${r.errorUpdatedAt}`).join();
  const graph = useMemo(
    () =>
      build(root, {
        open: new Set(opened.keys()),
        read: (key): Answer | undefined => {
          const r = answers.get(key);
          return (
            r && { level: r.data?.level, failure: r.error ? errorMessage(r.error) : undefined }
          );
        },
        shown,
        all,
        kindOf: (schema, name) => kinds.get(`${schema}\n${name}`),
      }),
    // answers is made again each time, and stamp says when what it holds has changed.
    [root, opened, shown, all, kinds, stamp],
  );
  const layout = useMemo(() => place(graph), [graph]);
  const rootNode = graph.nodes[0]!;
  const settled = [rootNode.usedBy, rootNode.uses].every((s) => s?.state !== "reading");
  const chosen = graph.nodes.find((n) => n.id === selected) ?? rootNode;
  const opener = useOpener();
  const openRoot = opener(root);

  const onSide = (node: GraphNode, side: Side) => {
    setLast(side.key);
    if (side.state === "failed") {
      void answers.get(side.key)?.refetch();
      return;
    }
    if (node.root) {
      return;
    }
    setOpened((before) => {
      const next = new Map(before);
      if (!next.delete(side.key)) {
        next.set(side.key, { key: side.key, object: node.object, direction: side.direction });
      }
      return next;
    });
  };
  const onMore = (more: More) =>
    setShown((before) => new Map(before).set(more.side.key, (before.get(more.side.key) ?? STEP) + STEP)); // prettier-ignore
  const graphOf = (object: Named) =>
    void navigate(
      tabHref(
        connection.id,
        store.openDependencies({
          objectKind: object.kind,
          schema: object.schema,
          name: object.name,
          routineId: object.id,
        }),
      ),
    );

  // What was just asked for, said once it is read: a screen reader hears what a press did.
  const acted = graph.nodes.flatMap((n) => [n.usedBy, n.uses].map((s) => ({ n, s }))).find(({ s }) => s?.key === last); // prettier-ignore
  const said = acted?.s ? sideLabel(acted.n, acted.s).replace(/^Hide /, "Read ") : "";

  const left = graph.more.reduce((sum, m) => sum + m.side.left, 0);
  const next = graph.more[0];
  const matches = needle.trim() === "" ? [] : graph.nodes.filter((n) => found(n, needle));
  // Enter in the search goes to each match in turn, since most of a large graph is out of sight.
  const onFind = (e: { key: string }) => {
    if (e.key === "Enter" && matches.length > 0) {
      canvas.current?.show(matches[sought.current % matches.length]!.id);
      sought.current += 1;
    }
  };
  const failed = graph.nodes.flatMap((n) =>
    [n.usedBy, n.uses].flatMap((s) => (s?.state === "failed" ? [{ node: n, side: s }] : [])),
  );
  const exported = (choice: string) => void exportGraph(graph, layout, choice as PictureChoice);

  useCommands((): Command[] =>
    listed
      ? [
          {
            id: "graph:fit",
            group: "Dependency graph",
            label: "Fit to pane",
            detail: "0",
            icon: faExpand,
            run: () => canvas.current?.fit(),
          },
          {
            id: "graph:in",
            group: "Dependency graph",
            label: "Zoom in",
            detail: "+",
            icon: faMagnifyingGlassPlus,
            run: () => canvas.current?.zoom(ZOOM_STEP),
          },
          {
            id: "graph:out",
            group: "Dependency graph",
            label: "Zoom out",
            detail: "-",
            icon: faMagnifyingGlassMinus,
            run: () => canvas.current?.zoom(1 / ZOOM_STEP),
          },
          {
            id: "graph:root",
            group: "Dependency graph",
            label: `Go to ${root.name}`,
            detail: "Home",
            icon: faLocationCrosshairs,
            run: () => canvas.current?.focus(rootId),
          },
          ...(next
            ? [
                {
                  id: "graph:more",
                  group: "Dependency graph",
                  label: "Go to what is not drawn",
                  detail: `${formatCount(left)} left`,
                  icon: faEllipsis,
                  run: () => canvas.current?.focus(next.id),
                },
              ]
            : []),
          {
            id: "graph:lists",
            group: "Dependency graph",
            label: listing ? "Hide the lists" : "Show the lists",
            icon: faListTree,
            keywords: "used by uses text",
            run: () => setLists(!listing),
          },
          {
            id: "graph:all",
            group: "Dependency graph",
            label: all ? `Draw long lists ${STEP} at a time` : "Draw every list whole",
            icon: faTableList,
            run: () => setAll(!all),
          },
          ...(["png:light", "png:dark", "svg:light", "svg:dark"] as const).map((choice) => ({
            id: `graph:${choice}`,
            group: "Dependency graph",
            label: `${drawingPictures[choice.startsWith("png") ? "png" : "svg"]}, ${choice.endsWith("dark") ? "dark" : "light"}`,
            keywords: "export image picture",
            run: () => exported(choice),
          })),
        ]
      : [],
  );

  const tools: ToolbarItem[] = [
    {
      id: "find",
      grow: true,
      basis: 8,
      slot: (
        <wa-input
          size="s"
          label="Find"
          className="label-hidden diagram-filter"
          placeholder="Find a name or kind…"
          type="search"
          with-clear
          value={needle}
          onInput={(e) => {
            sought.current = 0;
            setNeedle(String(typed(e)));
          }}
          onKeyDown={onFind}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faMagnifyingGlass} />
          </span>
        </wa-input>
      ),
    },
    {
      id: "lists",
      slot: (
        <wa-switch
          size="s"
          className="diagram-design"
          checked={listing}
          onInput={(e) => setLists((e.target as WaSwitch).checked)}
        >
          <FontAwesomeIcon icon={faListTree} /> Lists
        </wa-switch>
      ),
    },
    ...(openRoot
      ? [
          {
            id: "open",
            label: `Open ${root.name}`,
            icon: faArrowUpRightFromSquare,
            keep: 1,
            onSelect: openRoot.run,
          },
        ]
      : []),
    {
      id: "root",
      label: `Go to ${root.name}`,
      icon: faLocationCrosshairs,
      place: "more",
      hint: "Home",
      why: "Brings the box this graph is of into sight",
      onSelect: () => canvas.current?.focus(rootId),
    },
    ...(next
      ? [
          {
            id: "more",
            label: "Go to what is not drawn",
            icon: faEllipsis,
            place: "more" as const,
            why: `${formatCount(left)} of a long list wait behind a dashed box: press it to draw more`,
            onSelect: () => canvas.current?.focus(next.id),
          },
        ]
      : []),
    {
      id: "all",
      label: "Draw every list whole",
      icon: faTableList,
      place: "more",
      checked: all,
      why: `A list longer than ${STEP} is drawn ${STEP} at a time`,
      onSelect: () => setAll(!all),
    },
    {
      id: "export",
      slot: (
        <ExportDropdown onSelect={exported}>
          <PictureItems pictures={drawingPictures} />
        </ExportDropdown>
      ),
    },
  ];

  const panel = (
    <GraphLists
      // Another box's lists are other trees: what was open in the last is not open in them.
      key={chosen.id}
      object={chosen.object}
      onGraph={
        !chosen.root && both.some((direction) => opensLevel(chosen.object, direction))
          ? () => graphOf(chosen.object)
          : undefined
      }
    />
  );
  const name = fullName(root);
  return (
    <div ref={pane} className="tab-pane dg-pane">
      <header className="pane-head">
        <FontAwesomeIcon icon={faChartNetwork} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">Dependency graph</h1>
        <span className="chip chip-name mono dg-of" title={name}>
          {kindWord(root)} {root.schema === "" ? "" : `${root.schema}.`}
          {root.name}
        </span>
        {listed && (
          <div className="pane-facts">
            <span>{countOf(graph.nodes.length, "box", "boxes")}</span>
            {left > 0 && <span>{formatCount(left)} not drawn</span>}
          </div>
        )}
      </header>
      {!supported ? (
        <div className="pane-state">
          <EmptyState icon={faChartNetwork} title="No dependencies to draw">
            {engineName(connection.engine)} records nothing of what uses what that dbSelect reads,
            so there is no graph of {root.name}.
          </EmptyState>
        </div>
      ) : !listed ? (
        <div className="pane-state">
          <EmptyState icon={faChartNetwork} title={`No graph of a ${kindWord(root)}`}>
            A graph is of a table, a view, a function, a procedure, a package, a sequence, or a
            type.
          </EmptyState>
        </div>
      ) : (
        <>
          <Toolbar
            label="Dependency graph"
            items={tools}
            end={
              needle.trim() !== "" ? (
                <span>
                  {formatCount(matches.length)} of {formatCount(graph.nodes.length)} match
                  {matches.length > 1 && ": Enter goes to each"}
                </span>
              ) : undefined
            }
          />
          <div className="diagram-body">
            <div className="dg-main">
              <GraphCanvas
                ref={canvas}
                label={`What uses ${name}, and what it uses`}
                graph={graph}
                layout={layout}
                frame={`${rootId} ${settled}`}
                selected={chosen.id}
                needle={needle}
                said={said}
                onSelect={setSelected}
                onSide={onSide}
                onMore={onMore}
                onOpen={(node) => opener(node.object)?.run()}
              />
              <div className="dg-foot">
                {failed.map(({ node, side }) => (
                  <ErrorCallout
                    key={side.key}
                    title={
                      side.direction === DependencyDirection.USED_BY
                        ? `What uses ${fullName(node.object)} could not be read`
                        : `What ${fullName(node.object)} uses could not be read`
                    }
                    error={answers.get(side.key)?.error}
                    onRetry={() => void answers.get(side.key)?.refetch()}
                    retrying={answers.get(side.key)?.isFetching}
                  />
                ))}
                <ShortList unread={graph.levels.flatMap((l) => l.unread)} />
                {[...new Set(graph.levels.map((l) => l.records))]
                  .filter(Boolean)
                  .map((sentence) => (
                    <p key={sentence} className="form-note text-quiet">
                      {sentence}
                    </p>
                  ))}
                <NotSeen engine={graph.levels.map((l) => l.notSeen)} />
              </div>
            </div>
            {beside && listing && (
              <aside className="er-panel panel dg-lists" aria-label="Lists">
                {panel}
              </aside>
            )}
          </div>
          {!beside && (
            <wa-drawer
              className="er-panel-drawer dg-lists"
              label="Lists"
              placement="bottom"
              open={listing}
              light-dismiss
              onwa-after-hide={own(() => setLists(false))}
            >
              {panel}
            </wa-drawer>
          )}
        </>
      )}
    </div>
  );
}
