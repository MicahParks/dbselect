import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faCopy } from "@fortawesome/sharp-solid-svg-icons/faCopy";
import { faDiagramProject } from "@fortawesome/sharp-solid-svg-icons/faDiagramProject";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faFileArrowDown } from "@fortawesome/sharp-solid-svg-icons/faFileArrowDown";
import { faFileCsv } from "@fortawesome/sharp-solid-svg-icons/faFileCsv";
import { faFileLines } from "@fortawesome/sharp-solid-svg-icons/faFileLines";
import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTableList } from "@fortawesome/sharp-solid-svg-icons/faTableList";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { faMinus } from "@fortawesome/sharp-solid-svg-icons/faMinus";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useLocation, useNavigate } from "react-router";

import { Busy } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { TabPanel, Tabs } from "~/components/tabs";
import { notify } from "~/components/toast";
import { compareFiles, compareWithFile } from "~/compare/files";
import { AccessDefinition, isDefinition } from "~/access/definition";
import { isAccess } from "~/access/model";
import { DefinitionPane } from "~/dump/definition";
import { partialWhy, tableOf, unfinished, useDump } from "~/dump/model";
import { useFileActions } from "~/files/actions";
import { AddTableDialog, addsFrom } from "~/files/add-table-dialog";
import { ColumnStatistics } from "~/files/column-statistics";
import { FileFacts } from "~/files/file-facts";
import { isWholeFile, wordOf } from "~/files/kinds";
import {
  fileIcon,
  type FileKind,
  fileName,
  isDataFiles,
  isDump,
  kindOf,
  malformed,
  readAt,
  useOpenFile,
} from "~/files/model";
import { pickFile } from "~/files/open";
import { ProblemsPanel } from "~/files/problems-panel";
import { ReadAsDialog } from "~/files/read-as-dialog";
import { RelationKind, type RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { errorMessage } from "~/lib/api";
import { can, engineText, speaksSql } from "~/lib/engine";
import { selectedValue } from "~/lib/events";
import { catalogQuery, invalidateCatalog, relationQuery, useSession } from "~/lib/session";
import { qualify } from "~/lib/syntax";
import { formatBytes, formatCount } from "~/lib/text";
import { pendingCount } from "~/table/pending";
import { ReadFailure } from "~/table/read-failure";
import { type Found, RowsPanel } from "~/table/rows-panel";
import { tableId, useChanges } from "~/table/store";
import { structureCount } from "~/table/structure";
import { StructurePanel } from "~/table/structure-panel";
import { testDataWhy, useOpenTestData } from "~/test-data/entry";
import { openDocument, openDump } from "~/tools/open";
import { relationIcons } from "~/workspace/kind-icons";
import { useWorkspace } from "~/workspace/context";
import { compareHref, diagramHref, tabHref } from "~/workspace/store";
import { convertsFrom } from "~/convert/source";
import { TargetDialog } from "~/convert/target-dialog";
import type { Route } from "./+types/table";

export default function TableTab({ params }: Route.ComponentProps) {
  const { store } = useWorkspace();
  useEffect(() => {
    store.openTable(params.schema, params.name);
  }, [store, params.schema, params.name]);
  return (
    <TableView key={`${params.schema}.${params.name}`} schema={params.schema} name={params.name} />
  );
}

const kindLabels: Record<RelationKind, string> = {
  [RelationKind.UNSPECIFIED]: "relation",
  [RelationKind.TABLE]: "table",
  [RelationKind.PARTITIONED_TABLE]: "partitioned table",
  [RelationKind.VIEW]: "view",
  [RelationKind.MATERIALIZED_VIEW]: "materialized view",
  [RelationKind.FOREIGN_TABLE]: "foreign table",
};

type View = "rows" | "structure" | "problems";

function TableView({ schema, name }: { schema: string; name: string }) {
  const { connection } = useWorkspace();
  const relation = useQuery(relationQuery(connection.id, schema, name));

  if (relation.isPending) {
    return (
      <div className="tab-pane table-pane" data-busy="true" aria-busy="true">
        <TableHead schema={schema} name={name}>
          <Busy>Reading the table…</Busy>
        </TableHead>
        <div className="table-skeleton" aria-hidden="true">
          <wa-skeleton effect="sheen" className="table-skeleton-bar"></wa-skeleton>
          {Array.from({ length: 8 }, (_, i) => (
            <wa-skeleton key={i} effect="sheen"></wa-skeleton>
          ))}
        </div>
      </div>
    );
  }
  if (relation.error || !relation.data.relation) {
    return (
      <div className="tab-pane table-pane">
        <TableHead schema={schema} name={name} />
        <ReadFailure
          title={`${schema}.${name} could not be described`}
          query={relation}
          gone={
            isDump(connection)
              ? `The ${wordOf(connection)} has no table or view of this name.`
              : "The database has no table or view of this name now."
          }
        />
      </div>
    );
  }
  const { kind } = relation.data.relation;
  if (
    isDump(connection) &&
    (kind === RelationKind.VIEW || kind === RelationKind.MATERIALIZED_VIEW)
  ) {
    return <DefinitionPane schema={schema} kind="relation" value={name} />;
  }
  if (isAccess(connection) && isDefinition(relation.data.relation)) {
    return <AccessDefinition relation={relation.data.relation} />;
  }
  return <Described relation={relation.data.relation} />;
}

/** TableHead is the first row of a table's tab: what it is, and whatever the tab puts beside its name. */
const readAsWords: Record<FileKind, string> = {
  csv: "another delimiter, encoding, or header",
  json: "another array, or nested values as columns",
  sheet: "another range or header",
  dbf: "another encoding, or its deleted rows",
};

function TableHead({
  schema,
  name,
  icon = faTable,
  children,
}: {
  schema: string;
  name: string;
  icon?: IconDefinition;
  children?: ReactNode;
}) {
  const { connection } = useWorkspace();
  const files = isDataFiles(connection) || isAccess(connection);
  return (
    <header className="pane-head table-head">
      <FontAwesomeIcon icon={icon} className="table-head-icon" fixedWidth />
      <h1 className="pane-title table-title mono" title={files ? name : `${schema}.${name}`}>
        <span className="truncate">
          {!files && <span className="table-title-schema">{schema}.</span>}
          {name}
        </span>
      </h1>
      {children}
    </header>
  );
}

/**
 * Described is a table's tab once the database has described it: one row that says what it is and switches
 * between its rows and its structure, then whichever of the two is shown. The one not shown stays drawn, so a
 * page, a filter, and a selection are kept.
 */
function Described({ relation: r }: { relation: RelationDetails }) {
  const { connection, traits, store, pending, structure } = useWorkspace();
  const navigate = useNavigate();
  const { schema, name } = r;
  const base = useId();
  const menu = useId();
  const [view, setView] = useState<View>("rows");
  const [structureShown, setStructureShown] = useState(false);
  const show = (next: View) => {
    setView(next);
    if (next === "structure") {
      setStructureShown(true);
    }
  };

  const file = useOpenFile(connection, name);
  const inDump = isDump(connection);
  const wholeFile = isWholeFile(connection);
  const dump = useDump(connection);
  const dumpedTable = dump && tableOf(dump, schema, name);
  // A search of every table of a dump leads here with what it searched for.
  const { state: sent } = useLocation() as { state: { search?: string } | null };
  const fileActions = useFileActions(schema, name, file);
  const [readingAs, setReadingAs] = useState(false);
  const [adding, setAdding] = useState(false);
  const adds = file ? addsFrom(file) : "";
  const [found, setFound] = useState<Found | null>(null);
  // A file's columns are what all of it holds, so they are read again once it is read to its end.
  const reading = file !== undefined && !file.done && file.error === "";
  const wasReading = useRef(false);
  useEffect(() => {
    if (wasReading.current && !reading) {
      void invalidateCatalog(connection.id);
    }
    wasReading.current = reading;
  }, [reading, connection.id]);

  const table = tableId(schema, name);
  const rowChanges = pendingCount(useChanges(pending, table));
  const structureChanges = structureCount(useChanges(structure, table));

  const qualified = qualify(connection.engine, schema, name);
  // A MongoDB command names a collection alone, and no Redis command names the table its keys are shown as.
  const words = engineText(connection.engine);
  const copied = words.keyPattern ? "" : words.extendedJSON ? name : qualified;
  const diagrams = can(connection, Capability.ER_DIAGRAM) && r.kind !== RelationKind.VIEW;
  const queries = speaksSql(connection.engine);
  const openDiagram = () => void navigate(diagramHref(connection.id, schema, name));
  const openQuery = () =>
    void navigate(tabHref(connection.id, store.newQueryTab(`SELECT * FROM ${qualified}`)));
  const copyName = () =>
    void navigator.clipboard.writeText(copied).then(() => notify(`Copied ${copied}`));
  // The database's own tool dumps one table where it can, on a saved connection alone.
  const dumps = can(connection, Capability.DUMP_RESTORE) && traits?.dump?.tables === true;
  const dumpWhy = connection.savedName === "" ? "save the connection to dump it" : "";
  const dumpTable = () => openDump([{ schema, name }]);
  const documents = can(connection, Capability.SCHEMA_DOCUMENT);
  const documentTable = () => openDocument({ schema, table: name });
  // A table's rows are compared with another schema's, this table's schema the target and the source to pick.
  const compares =
    can(connection, Capability.DATA_COMPARE) &&
    (r.kind === RelationKind.TABLE || r.kind === RelationKind.PARTITIONED_TABLE);
  const catalog = useQuery({ ...catalogQuery(connection.id, false), enabled: file !== undefined });
  const compareFile = () =>
    void navigate(
      compareFiles(
        connection.id,
        name,
        catalog.data?.schemas.flatMap((s) => s.relations.map((other) => other.name)) ?? [],
      ),
    );
  const session = useSession();
  const compareFromFile = () =>
    pickFile({
      label: `Compare ${name} with a file`,
      action: "Compare",
      run: async (path) =>
        navigate(
          await compareWithFile(
            { connectionId: connection.id, schema, table: name },
            path,
            session.data?.connections ?? [],
          ),
        ),
    });
  // A database in a file is never written, so its table is the source, and the target is what is still to pick.
  const compareData = () =>
    void navigate(
      compareHref(connection.id, {
        source: "",
        sourceSchema: wholeFile ? schema : "",
        targetSchema: schema,
        view: "data",
        table: name,
      }),
    );
  // What takes all of a dump waits for its end, which says whether it is whole.
  const unread = (dump && dumpedTable && partialWhy(dump, dumpedTable)) || unfinished(dump);

  // A table is converted from here, its source's side: the dialog picks the database it is made in.
  const converts =
    convertsFrom(connection) &&
    (r.kind === RelationKind.TABLE || r.kind === RelationKind.PARTITIONED_TABLE);
  const [converting, setConverting] = useState(false);
  const openTestData = useOpenTestData(connection);
  const fills =
    can(connection, Capability.TEST_DATA) &&
    (r.kind === RelationKind.TABLE || r.kind === RelationKind.PARTITIONED_TABLE);
  const fillWhy = testDataWhy(connection);

  const works = queries || diagrams || documents || dumps || fills || compares || converts;
  const acts = works || file !== undefined || copied !== "";

  const actions: Record<string, () => void> = {
    convert: () => setConverting(true),
    query: openQuery,
    diagram: openDiagram,
    dump: dumpTable,
    "test-data": () => openTestData(schema, name),
    document: documentTable,
    compare: file ? compareFile : compareData,
    "compare-file": compareFromFile,
    copy: copyName,
    "read-as": () => setReadingAs(true),
    reopen: () =>
      void fileActions
        .reopen()
        .then(() => notify(`Opened ${fileName(file?.file?.path ?? "")} again`))
        .catch((err: unknown) => notify(errorMessage(err), "danger", 6000)),
    close: fileActions.close,
    "add-table": () => setAdding(true),
    ...(fileActions.remove ? { "remove-table": fileActions.remove } : {}),
  };

  useCommands((): Command[] => {
    const group = "This table";
    const detail = `${schema}.${name}`;
    return [
      {
        id: "table:view",
        group,
        label: view === "rows" ? "Show the structure" : "Show the rows",
        detail,
        icon: view === "rows" ? faTableList : faTableRows,
        keywords: "columns keys indexes definition rows data",
        run: () => show(view === "rows" ? "structure" : "rows"),
      },
      ...(queries
        ? [
            {
              id: "table:query",
              group,
              label: "Query this table",
              detail,
              icon: faTerminal,
              keywords: "select sql new query tab",
              run: openQuery,
            },
          ]
        : []),
      ...(diagrams
        ? [
            {
              id: "table:diagram",
              group,
              label: "ER diagram of this table",
              detail,
              icon: faDiagramProject,
              keywords: "entity relationship foreign keys",
              run: openDiagram,
            },
          ]
        : []),
      ...(documents
        ? [
            {
              id: "table:document",
              group,
              label: "Document this table…",
              detail,
              icon: faFileLines,
              keywords: "documentation data dictionary html markdown export",
              run: documentTable,
            },
          ]
        : []),
      ...(dumps && dumpWhy === ""
        ? [
            {
              id: "table:dump",
              group,
              label: "Dump…",
              detail,
              icon: faFileArrowDown,
              keywords: "backup export pg_dump mysqldump file",
              run: dumpTable,
            },
          ]
        : []),
      ...(compares && unread === ""
        ? [
            {
              id: "table:compare-data",
              group,
              label: "Compare data…",
              detail,
              icon: faCodeCompare,
              keywords: "diff difference rows sync another schema staging production",
              run: file ? compareFile : compareData,
            },
            ...(file
              ? []
              : [
                  {
                    id: "table:compare-file",
                    group,
                    label: "Compare with a file…",
                    detail,
                    icon: faFileCsv,
                    keywords: "diff difference rows sync csv tsv excel xlsx json dbf",
                    run: compareFromFile,
                  },
                ]),
          ]
        : []),
      ...(file
        ? [
            {
              id: "table:read-as",
              group,
              label: "Read as…",
              detail,
              icon: fileIcon(file.file?.path ?? ""),
              keywords: "delimiter encoding header quote csv range sheet array nested deleted",
              run: () => setReadingAs(true),
            },
            ...(adds === ""
              ? []
              : [
                  {
                    id: "table:add-table",
                    group,
                    label: "Add a table from this file…",
                    detail: `of ${adds}`,
                    icon: faPlus,
                    keywords: "named range cells array json sheet",
                    run: () => setAdding(true),
                  },
                ]),
            {
              id: "table:close-file",
              group,
              label: "Close file",
              detail,
              icon: faXmark,
              run: fileActions.close,
            },
          ]
        : []),
      ...(copied === ""
        ? []
        : [
            {
              id: "table:copy-name",
              group,
              label: "Copy name",
              detail: copied,
              icon: faCopy,
              run: copyName,
            },
          ]),
    ];
  });

  return (
    <div className="tab-pane table-pane">
      <TableHead schema={schema} name={name} icon={relationIcons[r.kind]}>
        {!file && <span className="chip table-kind">{kindLabels[r.kind]}</span>}
        <Tabs
          label="Rows or structure"
          base={base}
          className="table-views"
          active={view}
          onChange={show}
          tabs={[
            {
              name: "rows",
              label: "Rows",
              icon: faTableRows,
              count: rowChanges > 0 ? rowChanges : undefined,
            },
            {
              name: "structure",
              label: "Structure",
              icon: faTableList,
              count: structureChanges > 0 ? structureChanges : undefined,
            },
            ...(file
              ? [
                  {
                    name: "problems" as const,
                    label: "Problems",
                    icon: faTriangleExclamation,
                    count: malformed(file) > 0n ? Number(malformed(file)) : undefined,
                  },
                ]
              : []),
          ]}
        />
        {file && (
          <FileFacts
            file={file}
            onReadAs={() => setReadingAs(true)}
            onProblems={() => show("problems")}
          />
        )}
        {r.comment && !file && (
          <span className="table-comment truncate" title={r.comment}>
            {r.comment}
          </span>
        )}
        {!file && !inDump && (
          <div className="pane-facts table-facts">
            {r.estimatedRows >= 0 && (
              <span title="The planner's estimate">
                ~{formatCount(Math.round(r.estimatedRows))} rows
              </span>
            )}
            {r.totalSizeBytes > 0n && (
              <span title="The table and its indexes on disk">{formatBytes(r.totalSizeBytes)}</span>
            )}
            {r.owner !== "" && <span title="Owner">{r.owner}</span>}
          </div>
        )}
        {acts && (
          <>
            <wa-dropdown
              className="table-menu"
              placement="bottom-end"
              onwa-select={(e) => actions[selectedValue(e)]?.()}
            >
              <wa-button slot="trigger" id={menu} appearance="plain" size="s">
                <FontAwesomeIcon icon={faEllipsisVertical} />
                <span className="wa-visually-hidden">Table actions</span>
              </wa-button>
              {queries && (
                <wa-dropdown-item value="query">
                  <FontAwesomeIcon slot="icon" icon={faTerminal} fixedWidth />
                  Query this table
                  <span slot="details" className="text-quiet">
                    a SELECT in a new tab
                  </span>
                </wa-dropdown-item>
              )}
              {diagrams && (
                <wa-dropdown-item value="diagram">
                  <FontAwesomeIcon slot="icon" icon={faDiagramProject} fixedWidth />
                  ER diagram
                  <span slot="details" className="text-quiet">
                    centered on this table
                  </span>
                </wa-dropdown-item>
              )}
              {documents && (
                <wa-dropdown-item value="document">
                  <FontAwesomeIcon slot="icon" icon={faFileLines} fixedWidth />
                  Document this table…
                  <span slot="details" className="text-quiet">
                    as HTML or Markdown
                  </span>
                </wa-dropdown-item>
              )}
              {dumps && (
                <wa-dropdown-item value="dump" disabled={dumpWhy !== ""}>
                  <FontAwesomeIcon slot="icon" icon={faFileArrowDown} fixedWidth />
                  Dump…
                  <span slot="details" className="text-quiet">
                    {dumpWhy || "with the database's own tool"}
                  </span>
                </wa-dropdown-item>
              )}
              {fills && (
                <wa-dropdown-item value="test-data" disabled={fillWhy !== ""}>
                  <FontAwesomeIcon slot="icon" icon={faFlaskVial} fixedWidth />
                  Generate test data…
                  <span slot="details" className="text-quiet">
                    {fillWhy === "" ? "made-up rows, added to it" : "this session is read-only"}
                  </span>
                </wa-dropdown-item>
              )}
              {compares && (
                <wa-dropdown-item value="compare" disabled={unread !== ""}>
                  <FontAwesomeIcon slot="icon" icon={faCodeCompare} fixedWidth />
                  {wholeFile ? "Compare with a table…" : file ? "Compare…" : "Compare data…"}
                  <span slot="details" className="text-quiet">
                    {unread ||
                      (wholeFile
                        ? `to find what it has and the ${wordOf(connection)} does not`
                        : file
                          ? "with another file or a table"
                          : "with another schema's")}
                  </span>
                </wa-dropdown-item>
              )}
              {compares && !file && (
                <wa-dropdown-item value="compare-file" disabled={unread !== ""}>
                  <FontAwesomeIcon slot="icon" icon={faFileCsv} fixedWidth />
                  Compare with a file…
                  <span slot="details" className="text-quiet">
                    CSV, Excel, JSON, a dump, or a backup
                  </span>
                </wa-dropdown-item>
              )}
              {file && (
                <>
                  <wa-dropdown-item value="read-as">
                    <FontAwesomeIcon
                      slot="icon"
                      icon={fileIcon(file.file?.path ?? "")}
                      fixedWidth
                    />
                    Read as…
                    <span slot="details" className="text-quiet">
                      {readAsWords[kindOf(file)]}
                    </span>
                  </wa-dropdown-item>
                  {adds !== "" && (
                    <wa-dropdown-item value="add-table">
                      <FontAwesomeIcon slot="icon" icon={faPlus} fixedWidth />
                      Add a table…
                      <span slot="details" className="text-quiet">
                        of {adds}
                      </span>
                    </wa-dropdown-item>
                  )}
                  {fileActions.remove && (
                    <wa-dropdown-item value="remove-table">
                      <FontAwesomeIcon slot="icon" icon={faMinus} fixedWidth />
                      Remove this table
                      <span slot="details" className="text-quiet">
                        the file is not touched
                      </span>
                    </wa-dropdown-item>
                  )}
                  <wa-dropdown-item value="reopen">
                    <FontAwesomeIcon slot="icon" icon={faArrowsRotate} fixedWidth />
                    Open it again
                    <span slot="details" className="text-quiet">
                      as it is on disk now
                    </span>
                  </wa-dropdown-item>
                  <wa-dropdown-item value="close">
                    <FontAwesomeIcon slot="icon" icon={faXmark} fixedWidth />
                    Close file
                    <span slot="details" className="text-quiet">
                      {(file.sheetFacts?.sheets ?? 1) > 1
                        ? "every sheet of it; the file is not touched"
                        : "closes it here; the file is not touched"}
                    </span>
                  </wa-dropdown-item>
                </>
              )}
              {converts && (
                <wa-dropdown-item value="convert">
                  <FontAwesomeIcon slot="icon" icon={faRightLongToLine} fixedWidth />
                  Convert to another database…
                  <span slot="details" className="text-quiet">
                    this table, or its schema
                  </span>
                </wa-dropdown-item>
              )}
              {copied !== "" && (
                <>
                  {works && <wa-divider></wa-divider>}
                  <wa-dropdown-item value="copy">
                    <FontAwesomeIcon slot="icon" icon={faCopy} fixedWidth />
                    Copy name
                    <span slot="details" className="text-quiet mono">
                      {copied}
                    </span>
                  </wa-dropdown-item>
                </>
              )}
            </wa-dropdown>
            <wa-tooltip for={menu}>Table actions</wa-tooltip>
          </>
        )}
      </TableHead>
      <TabPanel base={base} name="rows" active={view === "rows"} className="table-panel">
        <RowsPanel
          key={inDump && dumpedTable ? "dumped" : "table"}
          relation={r}
          active={view === "rows"}
          source={file && { file, ...fileActions, onReadAs: () => setReadingAs(true) }}
          dumped={dump && dumpedTable && { dump, table: dumpedTable }}
          searchFirst={sent?.search}
          goTo={found}
        />
      </TabPanel>
      <TabPanel base={base} name="structure" active={view === "structure"} className="table-panel">
        <StructurePanel
          relation={r}
          shown={structureShown}
          statistics={
            file &&
            ((narrow) => (
              <ColumnStatistics
                key={readAt(file)}
                connectionId={connection.id}
                table={name}
                columns={r.columns.map((c) => c.name)}
                tight={narrow}
              />
            ))
          }
        />
      </TabPanel>
      {file && (
        <>
          <TabPanel
            base={base}
            name="problems"
            active={view === "problems"}
            className="table-panel"
          >
            <ProblemsPanel
              connectionId={connection.id}
              table={name}
              file={file}
              shown={view === "problems"}
              onGoTo={(row) => {
                show("rows");
                setFound({ row });
              }}
            />
          </TabPanel>
          <ReadAsDialog
            file={file}
            open={readingAs}
            onClose={() => setReadingAs(false)}
            onRead={fileActions.readAs}
          />
          {adds !== "" && (
            <AddTableDialog
              file={file}
              among={fileActions.among}
              open={adding}
              onClose={() => setAdding(false)}
              onAdd={fileActions.add}
            />
          )}
        </>
      )}
      {converts && (
        <TargetDialog
          open={converting}
          source={connection}
          schema={schema}
          tables={[name]}
          onClose={() => setConverting(false)}
        />
      )}
    </div>
  );
}
