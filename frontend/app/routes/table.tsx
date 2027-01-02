import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faEllipsisVertical } from "@fortawesome/sharp-solid-svg-icons/faEllipsisVertical";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTableList } from "@fortawesome/sharp-solid-svg-icons/faTableList";
import { faTableRows } from "@fortawesome/sharp-solid-svg-icons/faTableRows";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { Fragment, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useLocation, useNavigate } from "react-router";

import { Busy } from "~/components/feedback";
import { useCommands } from "~/components/palette";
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
import { fileName, isDataFiles, isDump, malformed, readAt, useOpenFile } from "~/files/model";
import { pickFile } from "~/files/open";
import { ProblemsPanel } from "~/files/problems-panel";
import { ReadAsDialog } from "~/files/read-as-dialog";
import { RelationKind, type RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { errorMessage } from "~/lib/api";
import { selectedValue } from "~/lib/events";
import { catalogQuery, invalidateCatalog, relationQuery, useSession } from "~/lib/session";
import { formatBytes, formatCount } from "~/lib/text";
import { isStoredTable } from "~/table/kinds";
import { pendingCount } from "~/table/pending";
import { ReadFailure } from "~/table/read-failure";
import { type Found, RowsPanel } from "~/table/rows-panel";
import { tableId, useChanges } from "~/table/store";
import { structureCount } from "~/table/structure";
import { StructurePanel } from "~/table/structure-panel";
import { commandsOf, COPY, tableActions } from "~/table/table-actions";
import { useOpenTestData } from "~/test-data/entry";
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
  // A table's rows are compared with another schema's, this table's schema the target and the source to pick. A
  // database in a file is never written, so its table is the source, and the target is what is still to pick.
  const compareData = () =>
    void navigate(
      compareHref(connection.id, {
        source: "",
        sourceSchema: isWholeFile(connection) ? schema : "",
        targetSchema: schema,
        view: "data",
        table: name,
      }),
    );
  // What takes all of a dump waits for its end, which says whether it is whole.
  const unread = (dump && dumpedTable && partialWhy(dump, dumpedTable)) || unfinished(dump);

  // A table is converted from here, its source's side: the dialog picks the database it is made in.
  const converts = convertsFrom(connection) && isStoredTable(r.kind);
  const [converting, setConverting] = useState(false);
  const openTestData = useOpenTestData(connection);

  const actions = tableActions({
    connection,
    relation: r,
    file,
    dumps: traits?.dump?.tables === true,
    unread,
    runs: {
      query: (sql) => void navigate(tabHref(connection.id, store.newQueryTab(sql))),
      diagram: () => void navigate(diagramHref(connection.id, schema, name)),
      document: () => openDocument({ schema, table: name }),
      dump: () => openDump([{ schema, name }]),
      fill: () => openTestData(schema, name),
      compare: file ? compareFile : compareData,
      compareFile: compareFromFile,
      readAs: () => setReadingAs(true),
      addTable: () => setAdding(true),
      removeTable: fileActions.remove,
      reopen: () =>
        void fileActions
          .reopen()
          .then(() => notify(`Opened ${fileName(file?.file?.path ?? "")} again`))
          .catch((err: unknown) => notify(errorMessage(err), "danger", 6000)),
      close: fileActions.close,
      convert: converts ? () => setConverting(true) : undefined,
      copy: (copied) =>
        void navigator.clipboard.writeText(copied).then(() => notify(`Copied ${copied}`)),
    },
  });
  useCommands(() => {
    const on = `${schema}.${name}`;
    return [
      {
        id: "table:view",
        group: "This table",
        label: view === "rows" ? "Show the structure" : "Show the rows",
        detail: on,
        icon: view === "rows" ? faTableList : faTableRows,
        keywords: "columns keys indexes definition rows data",
        run: () => show(view === "rows" ? "structure" : "rows"),
      },
      ...commandsOf(actions, on),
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
        {actions.length > 0 && (
          <>
            <wa-dropdown
              className="table-menu"
              placement="bottom-end"
              onwa-select={(e) => actions.find((a) => a.id === selectedValue(e))?.run()}
            >
              <wa-button slot="trigger" id={menu} appearance="plain" size="s">
                <FontAwesomeIcon icon={faEllipsisVertical} />
                <span className="wa-visually-hidden">Table actions</span>
              </wa-button>
              {actions.map(({ id, icon, label, hint, off }, i) => (
                <Fragment key={id}>
                  {id === COPY && i > 0 && <wa-divider></wa-divider>}
                  <wa-dropdown-item value={id} disabled={off}>
                    <FontAwesomeIcon slot="icon" icon={icon} fixedWidth />
                    {label}
                    <span slot="details" className={`text-quiet${id === COPY ? " mono" : ""}`}>
                      {hint}
                    </span>
                  </wa-dropdown-item>
                </Fragment>
              ))}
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
