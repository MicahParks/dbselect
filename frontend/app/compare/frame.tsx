import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faPlugCircleXmark } from "@fortawesome/sharp-solid-svg-icons/faPlugCircleXmark";
import { faRightLeft } from "@fortawesome/sharp-solid-svg-icons/faRightLeft";
import { faTableList } from "@fortawesome/sharp-solid-svg-icons/faTableList";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { type ReactNode, useEffect, useRef } from "react";
import { useLocation, useNavigate } from "react-router";

import { EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { ViewSwitch, type ViewChoice } from "~/components/view-switch";
import type { Connection } from "~/gen/dbselect/v1/connection_pb";
import { catalogQuery } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import type { CompareView, Comparison } from "~/workspace/store";
import { useFilePick } from "./file-pick";
import { type FileSides, type SourceFile, sourceKind, type SourceKind } from "./files";
import { type FilePick, type Picked, Sides } from "./sides";

/** OFFERED is how many of the source's schemas a compare with none picked offers to start from. */
const OFFERED = 6;

const VIEWS: ViewChoice<CompareView>[] = [
  { view: "structure", label: "Structure", icon: faTableList },
  { view: "data", label: "Data", icon: faTableRows },
];

const NO_ROWS = "A file holds no rows";

/** Frame is what both views of a compare share: the two schemas, how each is named, and the ways to change them. */
export interface Frame {
  view: CompareView;
  onView: (view: CompareView) => void;
  comparison: Comparison;
  /** source is the source's connection, or nothing once it has closed. */
  source: Connection | undefined;
  /** file is the source where it is a file and no connection's schema. */
  file: SourceFile | undefined;
  /** peers are the open connections either side may be in this view. */
  peers: Connection[];
  targetSchemas: string[] | undefined;
  /** sourceName and targetName are each schema as the compare names it: by its connection too beside another's. */
  sourceName: string;
  targetName: string;
  /** picked is a compare with both schemas picked, and same one whose two schemas are one. */
  picked: boolean;
  same: boolean;
  files: FileSides;
  onPick: (next: Picked) => void;
}

/** useSourceSchemas are the source's schemas, once its catalog is read. */
function useSourceSchemas(source: Connection | undefined): string[] | undefined {
  const catalog = useQuery({
    ...catalogQuery(source?.id ?? "", false),
    enabled: source !== undefined,
  });
  return catalog.data?.schemas.map((s) => s.name);
}

/**
 * CompareFrame is a compare tab around either view: its head, which says what is compared and switches between
 * the structure and the data, and the two sides.
 */
export function CompareFrame({
  frame,
  facts,
  busy,
  locked = false,
  stage,
  sourceFile,
  targetFile,
  onSwap,
  fileSchemas,
  children,
}: {
  frame: Frame;
  /** facts are what is true of the compare shown, at the head's far side. */
  facts?: ReactNode;
  busy: boolean;
  /** locked holds the two schemas as they are: while a sync writes, they are not picked again. */
  locked?: boolean;
  /** stage names what the pane shows under its head, where one view goes through several. */
  stage?: string;
  /** sourceFile and targetFile pick a side's file, where the side is a connection of files. */
  sourceFile?: FilePick;
  targetFile?: FilePick;
  /** onSwap swaps the sides, where that is more than their two schemas. */
  onSwap?: () => void;
  /** fileSchemas are the schemas the source's file names, and the one compared, once it is read. */
  fileSchemas?: { schemas: string[]; schema: string };
  /** children are the view, given the way to ask for another file. */
  children: ReactNode | ((ask: (kind: SourceKind) => void) => ReactNode);
}) {
  const { connection } = useWorkspace();
  const pane = useRef<HTMLDivElement>(null);
  const shown = useRef(stage);
  useEffect(() => {
    if (shown.current === stage) {
      return;
    }
    shown.current = stage;
    // The button that led here went with the stage it stood on, and the focus with it: the new stage takes it,
    // so the keyboard goes on from there and not from the top of the window.
    if (document.activeElement === document.body) {
      pane.current?.querySelector<HTMLElement>(".compare-scroll")?.focus();
    }
  }, [stage]);
  const { comparison, source, file, view, onView, onPick } = frame;
  const sourceSelect = useRef<WaSelect>(null);
  const files = useFilePick(
    (kind, path) =>
      onPick({
        source: "",
        sourceSchema: "",
        target: connection.id,
        targetSchema: comparison.targetSchema,
        file: { format: kind.format, path },
      }),
    () => sourceSelect.current?.focus(),
  );
  /** intoFile moves the compare to a snapshot as its target, which is of no workspace. */
  const intoFile = (path: string, from: Pick<Picked, "source" | "sourceSchema" | "file">) =>
    onPick({ ...from, target: "", targetSchema: "", targetFile: path });
  const targets = useFilePick(
    (_, path) =>
      intoFile(path, {
        source: source?.id ?? "",
        sourceSchema: comparison.sourceSchema,
        ...(file?.kind.target ? { file: { format: file.kind.format, path: file.path } } : {}),
      }),
    () => sourceSelect.current?.focus(),
    true,
  );
  // A command that compares with a file opens the tab with the question already asked, once.
  const navigate = useNavigate();
  const location = useLocation();
  const asked = (location.state as { file?: SourceKind["format"] } | null)?.file;
  const asking = useRef(false);
  const { ask } = files;
  useEffect(() => {
    if (asked === undefined || asking.current) {
      asking.current = asked !== undefined;
      return;
    }
    asking.current = true;
    void navigate(`${location.pathname}${location.search}`, { replace: true, state: null });
    ask(sourceKind(asked));
  });
  const sourceSchemas = useSourceSchemas(source);
  // A file is never the target of a table, so a file and a table are not swapped.
  const into = frame.files.source && !frame.files.target;
  const swappable =
    frame.picked &&
    (onSwap !== undefined || !frame.same) &&
    !locked &&
    !(into && view === "data") &&
    (file?.kind.target ?? true);
  const swap =
    onSwap ??
    (() => {
      const from = { source: connection.id, sourceSchema: comparison.targetSchema };
      if (file) {
        intoFile(file.path, from);
      } else if (source) {
        onPick({ ...from, target: source.id, targetSchema: comparison.sourceSchema });
      }
    });

  useCommands((): Command[] => [
    ...(file
      ? []
      : [
          {
            id: "compare:view",
            group: "This compare",
            label: view === "data" ? "Compare the structure" : "Compare the data",
            detail: `${frame.sourceName} → ${frame.targetName}`,
            icon: view === "data" ? faTableList : faTableRows,
            keywords: "rows tables columns schema ddl sync view",
            run: () => onView(view === "data" ? "structure" : "data"),
          },
        ]),
    ...(swappable
      ? [
          {
            id: "compare:swap",
            group: "This compare",
            label: "Swap source and target",
            detail: `${frame.targetName} → ${frame.sourceName}`,
            icon: faRightLeft,
            keywords: "reverse direction",
            run: swap,
          },
        ]
      : []),
  ]);

  return (
    <div
      ref={pane}
      className="tab-pane compare-pane"
      data-busy={busy ? "true" : undefined}
      aria-busy={busy}
    >
      <header className="pane-head compare-head">
        <FontAwesomeIcon icon={faCodeCompare} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">Compare</h1>
        <ViewSwitch
          label="What is compared"
          view={view}
          views={file ? VIEWS.map((v) => (v.view === "data" ? { ...v, why: NO_ROWS } : v)) : VIEWS}
          onChange={onView}
        />
        <div className="pane-facts">{facts}</div>
      </header>
      <Sides
        comparison={comparison}
        target={connection}
        source={source}
        file={file}
        fileSchemas={fileSchemas}
        sourceSelect={sourceSelect}
        onFile={view === "structure" ? files.ask : undefined}
        onTargetFile={view === "structure" ? targets.ask : undefined}
        peers={frame.peers}
        sourceSchemas={sourceSchemas}
        targetSchemas={frame.targetSchemas}
        swappable={swappable}
        sourceFile={sourceFile}
        targetFile={targetFile}
        locked={locked}
        onPick={onPick}
        onSwap={swap}
      />
      {typeof children === "function" ? children(files.ask) : children}
      {files.dialog}
      {targets.dialog}
    </div>
  );
}

/**
 * Unpicked is what stands in a compare's place until it has two schemas to read: that its source has closed, or
 * which schema is still to pick, with the source's first few to start from. Its children say what the view does
 * with the two.
 */
export function Unpicked({ frame, children }: { frame: Frame; children: ReactNode }) {
  const { connection } = useWorkspace();
  const { source, onPick } = frame;
  const { targetSchema } = frame.comparison;
  const sourceSchemas = useSourceSchemas(source);
  if (frame.file) {
    return (
      <div className="pane-state">
        <EmptyState icon={faCodeCompare} title="Pick the target schema">
          {frame.file.name} is compared with a schema of this connection: pick it above.
        </EmptyState>
      </div>
    );
  }
  if (source === undefined) {
    return (
      <div className="pane-state">
        <EmptyState icon={faPlugCircleXmark} title="The source's connection has closed">
          A compare reads both schemas as they are now, so both connections stay open. Pick an open
          connection as the source above, or open that database again from the connection's menu,
          All connections.
        </EmptyState>
      </div>
    );
  }
  // The source's first schemas, where a compare most often starts: staging beside live in one database.
  const offered = (sourceSchemas ?? [])
    .filter((s) => source.id !== connection.id || s !== targetSchema)
    .slice(0, OFFERED);
  return (
    <div className="pane-state">
      <EmptyState
        icon={faCodeCompare}
        title={targetSchema === "" ? "Pick the two schemas" : "Pick the source schema"}
        actions={offered.map((schema) => (
          <wa-button
            key={schema}
            size="s"
            appearance="outlined"
            className="mono"
            onClick={() =>
              onPick({
                source: source.id,
                sourceSchema: schema,
                target: connection.id,
                targetSchema,
              })
            }
          >
            {schema}
          </wa-button>
        ))}
      >
        {children}
      </EmptyState>
    </div>
  );
}
