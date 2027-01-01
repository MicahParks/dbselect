import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faArrowsLeftRight } from "@fortawesome/sharp-solid-svg-icons/faArrowsLeftRight";
import { faChartNetwork } from "@fortawesome/sharp-solid-svg-icons/faChartNetwork";
import { faBolt } from "@fortawesome/sharp-solid-svg-icons/faBolt";
import { faComment } from "@fortawesome/sharp-solid-svg-icons/faComment";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faICursor } from "@fortawesome/sharp-solid-svg-icons/faICursor";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faListOl } from "@fortawesome/sharp-solid-svg-icons/faListOl";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faTrash } from "@fortawesome/sharp-solid-svg-icons/faTrash";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useIsMutating, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { type ReactNode, useId, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { afterPalette, type Command, useCommands } from "~/components/palette";
import { notify } from "~/components/toast";
import { Toolbar, type Tool, type ToolbarItem } from "~/components/toolbar";
import { dependencyParts, DependencySections, objectOf } from "~/dependencies/dependency-sections";
import { rowChips, useTableDependents } from "~/dependencies/table-changes";
import { useShown } from "~/dependencies/touched-block";
import { isBackup } from "~/backup/words";
import { dumpDefinitionQuery } from "~/dump/definition";
import { notWritten, useDump } from "~/dump/model";
import { isDump } from "~/files/model";
import { ConstraintKind, RelationKind, type RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { Capability, type Connection, Engine } from "~/gen/dbselect/v1/connection_pb";
import { MetaGrid } from "~/grid/meta-grid";
import { can, canAlterConstraint, engineText, lacks } from "~/lib/engine";
import { useNarrow } from "~/lib/narrow";
import { catalogQuery, invalidateCatalog, relationDefinitionQuery } from "~/lib/session";
import { triggerTemplate } from "~/lib/syntax";
import { countOf, formatBytes, formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { hrefAfter, tabHref } from "~/workspace/store";
import { ColumnDrawer, type ColumnTarget } from "./column-drawer";
import { IndexDialog, KeyDialog, onlyChecks } from "./key-dialog";
import { tableId, useChanges } from "./store";
import { SqlDrawer, type SqlTarget } from "./sql-drawer";
import { SqlText } from "./sql-text";
import { columnNames, storedColumn, type StoredColumn, tableChanges } from "./structure";
import { applyKey, StructureBar } from "./structure-bar";
import { type Part, StructureJump, useCurrentPart } from "./structure-jump";
import { Section } from "./structure-section";
import {
  columnListing,
  indexListing,
  keyListing,
  partitionListing,
  triggerListing,
  type Listed,
} from "./structure-listings";
import { CommentDialog, DropDialog, RenameDialog } from "./table-dialogs";

/** constraintKinds are what Add key may add, in its dialog's order. */
const constraintKinds = [
  ConstraintKind.PRIMARY_KEY,
  ConstraintKind.UNIQUE,
  ConstraintKind.FOREIGN_KEY,
  ConstraintKind.CHECK,
];

/** asWritten heads a dump's own text of a table, which is no server's of it. A backup has the parts of one alone. */
function asWritten(connection: Connection): string {
  return isBackup(connection) ? "Definition" : "As the dump wrote it";
}

/**
 * StructurePanel draws a relation's structure and collects the pending changes to it: a table's columns, keys,
 * indexes, triggers, and name, a view's query, and either's comment. shown is a Structure tab shown once: a
 * definition GetRelation left out is read only then.
 */
export function StructurePanel({
  relation,
  shown,
  statistics,
}: {
  relation: RelationDetails;
  shown: boolean;
  /** statistics draws what the columns hold, for a data file's table. */
  statistics?: (narrow: boolean) => ReactNode;
}) {
  const { connection, store, pending, structure } = useWorkspace();
  const deferred = useQuery({
    ...relationDefinitionQuery(connection.id, relation.schema, relation.name),
    enabled: relation.definitionDeferred && shown,
  });
  const inDump = isDump(connection);
  const dump = useDump(connection);
  const written = useQuery({
    ...dumpDefinitionQuery(connection.id, relation.schema, "relation", relation.name),
    enabled: inDump && shown,
  });
  const navigate = useNavigate();
  const uid = useId();
  const { schema, name } = relation;
  const table = tableId(schema, name);
  const changes = useChanges(structure, table);
  const applying = useIsMutating({ mutationKey: applyKey(connection.id, table) }) > 0;
  const [column, setColumn] = useState<ColumnTarget | null>(null);
  const [adding, setAdding] = useState<"key" | "index" | null>(null);
  const [renaming, setRenaming] = useState(false);
  const [dropping, setDropping] = useState(false);
  const [commenting, setCommenting] = useState(false);
  const [sql, setSql] = useState<SqlTarget | null>(null);
  const [usedColumn, setUsedColumn] = useState("");
  const depends = can(connection, Capability.DEPENDENCIES);
  const planned = useMemo(() => tableChanges(changes), [changes]);
  const touched = useTableDependents(schema, name, planned);
  const uses = useShown(touched.asked);
  const catalog = useQuery(catalogQuery(connection.id, false));
  const root = useRef<HTMLDivElement>(null);
  const scroller = useRef<HTMLDivElement>(null);
  const narrow = useNarrow(root, 44);
  const medium = useNarrow(root, 58);
  const tight = useNarrow(root, 30);

  const isTable =
    relation.kind === RelationKind.TABLE || relation.kind === RelationKind.PARTITIONED_TABLE;
  const isView =
    relation.kind === RelationKind.VIEW || relation.kind === RelationKind.MATERIALIZED_VIEW;
  const writeReason = inDump
    ? notWritten(connection)
    : connection.readOnly
      ? "This session is read-only."
      : isView
        ? "A view's columns follow its query."
        : !isTable
          ? "Only a table's structure can be changed."
          : "";
  const writable = !connection.readOnly && (isTable || isView);
  const comments = writable && can(connection, Capability.ALTER_COMMENTS);
  const queryEditable =
    !connection.readOnly &&
    relation.kind === RelationKind.VIEW &&
    relation.viewQuery !== "" &&
    can(connection, Capability.ALTER_VIEWS);
  const triggersEditable =
    !connection.readOnly && isTable && can(connection, Capability.ALTER_TRIGGERS);
  const toggles = triggersEditable && can(connection, Capability.DISABLE_TRIGGERS);
  const transactional = can(connection, Capability.TRANSACTIONAL_DDL);
  const shownComment = changes.comment ?? relation.comment;
  const alterReason = lacks(connection, Capability.ALTER_TABLE);
  const dropReason = lacks(connection, Capability.DROP_TABLE);
  const editable = writeReason === "" && alterReason === "";
  const fixedColumns = can(connection, Capability.ALTER_COLUMN)
    ? ""
    : "This database fixes a column's type, whether it takes NULL, and its default when the table is made. Its name can change, and it can be dropped.";
  const allowed = editable
    ? constraintKinds.filter((kind) => canAlterConstraint(connection, kind))
    : [];
  const keys = allowed.length > 0;
  const addKey = onlyChecks(allowed) ? "Add check" : "Add key";
  const indexes = editable && can(connection, Capability.CREATE_INDEX);
  const renames = can(connection, Capability.RENAME_TABLE);
  const words = engineText(connection.engine);
  const resulting = columnNames(
    relation.columns.map((c) => c.name),
    changes,
  );
  const tables = (catalog.data?.schemas ?? []).flatMap((s) =>
    s.relations
      .filter((r) => r.kind === RelationKind.TABLE || r.kind === RelationKind.PARTITIONED_TABLE)
      .map((r) => ({ schema: s.name, name: r.name })),
  );

  const saveColumn = ({ comment, ...spec }: StoredColumn) => {
    if (column?.kind === "stored") {
      const was = relation.columns.find((c) => c.name === column.name);
      if (was) {
        structure.editColumn(table, column.name, storedColumn(was), { ...spec, comment });
      }
    } else if (column?.kind === "pending") {
      structure.updateNewColumn(table, column.id, spec);
    } else {
      structure.addColumn(table, spec);
    }
  };

  const triggerHint = transactional
    ? "The trigger's whole statement, one CREATE TRIGGER. Apply drops the trigger and runs it, in one transaction."
    : "The trigger's whole statement, one CREATE TRIGGER. Apply drops the trigger and runs it: this database commits each, so a statement it refuses leaves the trigger dropped and its new statement pending.";
  const editTrigger = (
    trigger: string,
    label: string,
    text: string,
    save: (text: string) => void,
  ) =>
    setSql({
      label: `${label} on ${schema}.${name}`,
      text,
      hint: triggerHint,
      saveLabel: trigger === "" ? "Add trigger" : "Save trigger",
      onSave: save,
    });
  const addTrigger = () =>
    editTrigger("", "New trigger", triggerTemplate(connection.engine, schema, name), (text) =>
      structure.addTrigger(table, text),
    );

  const chips = rowChips(touched, uses);
  const listed: Listed = { relation, changes, structure, table, narrow, medium, chips };
  const columnList = columnListing(
    listed,
    comments,
    editable,
    setColumn,
    depends ? showUsedBy : undefined,
  );
  const keyList = keyListing(listed, (kind) => editable && canAlterConstraint(connection, kind));
  const indexList = indexListing(listed, editable);
  const triggerList = triggerListing(listed, triggersEditable, toggles, editTrigger);
  const partitionList = partitionListing(listed);
  const partitionCount = `${formatCount(relation.partitions.length)}${relation.partitionsTruncated ? "+" : ""}`;
  const tablespace = connection.engine === Engine.CLICKHOUSE ? "Engine" : "Tablespace";
  const stored =
    relation.totalSizeBytes > 0n ||
    relation.estimatedRows >= 0 ||
    relation.owner !== "" ||
    relation.tablespace !== "";

  const editQuery = () =>
    setSql({
      label: `Query of ${schema}.${name}`,
      text: changes.viewQuery ?? relation.viewQuery,
      hint: "The view's query, its text after AS. Apply replaces it and keeps the rest of the view: its name, its columns' names, and its options.",
      saveLabel: "Save query",
      onSave: (text) => structure.setViewQuery(table, relation.viewQuery, text),
    });

  const overview =
    comments ||
    relation.comment !== "" ||
    relation.unreadable !== "" ||
    stored ||
    changes.rename !== "" ||
    changes.comment !== null;
  const keysShown = keyList.rows.length > 0 || keys;
  const indexesShown = indexList.rows.length > 0 || indexes;
  const triggersShown = triggerList.rows.length > 0 || triggersEditable;
  const parts: Part[] = [
    ...(overview
      ? [
          {
            id: "overview",
            label: "Overview",
            pending: changes.comment !== null || changes.rename !== "",
          },
        ]
      : []),
    {
      id: "columns",
      label: "Columns",
      count: formatCount(relation.columns.length),
      pending: changes.columns.size + changes.newColumns.length > 0,
    },
    ...(statistics ? [{ id: "statistics", label: "Statistics", pending: false }] : []),
    ...(keysShown
      ? [
          {
            id: "keys",
            label: "Keys",
            count: formatCount(relation.constraints.length),
            pending: changes.droppedConstraints.size + changes.newConstraints.length > 0,
          },
        ]
      : []),
    ...(indexesShown
      ? [
          {
            id: "indexes",
            label: "Indexes",
            count: formatCount(relation.indexes.length),
            pending: changes.droppedIndexes.size + changes.newIndexes.length > 0,
          },
        ]
      : []),
    ...(triggersShown
      ? [
          {
            id: "triggers",
            label: "Triggers",
            count: formatCount(relation.triggers.length),
            pending: changes.triggers.size + changes.newTriggers.length > 0,
          },
        ]
      : []),
    ...(depends ? dependencyParts : []),
    ...(relation.partitions.length > 0
      ? [{ id: "partitions", label: "Partitions", count: partitionCount, pending: false }]
      : []),
    {
      id: "definition",
      label: inDump ? asWritten(connection) : "Definition",
      pending: changes.viewQuery !== null,
    },
  ];
  const [current, show] = useCurrentPart(scroller, parts.map((p) => p.id).join(" "));
  const headId = (part: string) => `${uid}${part}`;
  function jump(part: string) {
    show(part);
    document.getElementById(headId(part))?.focus({ preventScroll: true });
  }
  function showUsedBy(of: string) {
    setUsedColumn(of);
    jump("used-by");
  }

  const reveal = () => {
    if (root.current?.offsetParent !== null) {
      return;
    }
    const tab = root.current.closest('[role="tabpanel"]')?.getAttribute("aria-labelledby");
    document.getElementById(tab ?? "")?.click();
  };
  const on = `${schema}.${name}`;
  const openGraph = () =>
    void navigate(
      tabHref(
        connection.id,
        store.openDependencies({
          objectKind: objectOf(relation).kind,
          schema,
          name,
          routineId: "",
        }),
      ),
    );
  useCommands((): Command[] => {
    const offer = (
      id: string,
      label: string,
      icon: IconDefinition,
      keywords: string,
      run: () => void,
    ): Command => ({
      id: `structure:${on}:${id}`,
      group: "This table",
      label,
      detail: on,
      icon,
      keywords: `structure schema alter ${keywords}`,
      run: () => {
        reveal();
        run();
      },
    });
    const goTo = (part: string) => () => afterPalette(() => jump(part));
    return [
      ...(depends
        ? [
            offer(
              "used-by",
              `What uses ${name}`,
              faArrowsLeftRight,
              "dependencies dependents references",
              goTo("used-by"),
            ),
            offer(
              "uses",
              `What ${name} uses`,
              faArrowsLeftRight,
              "dependencies depends references",
              goTo("uses"),
            ),
            offer(
              "graph",
              `Dependency graph of ${name}`,
              faChartNetwork,
              "dependencies uses used by diagram draw",
              openGraph,
            ),
          ]
        : []),
      ...(editable
        ? [offer("add-column", "Add column", faPlus, "field", () => setColumn({ kind: "new" }))]
        : []),
      ...(keys
        ? [
            offer("add-key", addKey, faKey, "constraint primary unique foreign check", () =>
              setAdding("key"),
            ),
          ]
        : []),
      ...(indexes
        ? [offer("add-index", "Add index", faListOl, "create index", () => setAdding("index"))]
        : []),
      ...(triggersEditable
        ? [offer("add-trigger", "Add trigger", faBolt, "create trigger", addTrigger)]
        : []),
      ...(comments
        ? [
            offer("comment", "Edit comment", faComment, "description note", () =>
              setCommenting(true),
            ),
          ]
        : []),
      ...(queryEditable
        ? [offer("query", "Edit query", faFileCode, "view definition select", editQuery)]
        : []),
      ...(editable && renames
        ? [offer("rename", "Rename table…", faICursor, "name", () => setRenaming(true))]
        : []),
      ...(writeReason === "" && dropReason === ""
        ? [offer("drop", "Drop table…", faTrash, "delete remove", () => setDropping(true))]
        : []),
    ];
  });

  const tools: Tool[] =
    writeReason !== ""
      ? []
      : [
          {
            id: "add-column",
            label: "Add column",
            icon: faPlus,
            place: "pinned",
            appearance: "outlined",
            iconOnly: tight,
            disabled: alterReason !== "",
            why: alterReason,
            onSelect: () => setColumn({ kind: "new" }),
          },
          ...(renames
            ? [
                {
                  id: "rename",
                  label: "Rename table…",
                  icon: faICursor,
                  place: "more",
                  disabled: alterReason !== "",
                  why: alterReason || "Waits with the table's other changes",
                  onSelect: () => setRenaming(true),
                } satisfies Tool,
              ]
            : []),
          {
            id: "drop",
            label: "Drop table…",
            icon: faTrash,
            place: "more",
            variant: "danger",
            disabled: dropReason !== "",
            why: dropReason || "At once, and cannot be undone",
            onSelect: () => setDropping(true),
          },
        ];
  const items: ToolbarItem[] = [
    {
      id: "parts",
      grow: true,
      basis: 8,
      slot: <StructureJump parts={parts} current={current} onJump={jump} />,
    },
    ...tools,
    ...(depends
      ? [
          {
            id: "graph",
            label: "Dependency graph",
            icon: faChartNetwork,
            place: "more",
            why: "What uses it and what it uses, drawn",
            onSelect: openGraph,
          } satisfies Tool,
        ]
      : []),
  ];

  const plain = (label: string, icon: IconDefinition, onClick: () => void) => (
    <wa-button size="s" appearance="plain" onClick={onClick}>
      <span slot="start">
        <FontAwesomeIcon icon={icon} />
      </span>
      {label}
    </wa-button>
  );
  const fact = (label: string, value: string, mono = false) => (
    <div className="fact-tile">
      <dt className="eyebrow">{label}</dt>
      <dd className={mono ? "mono" : undefined}>{value}</dd>
    </div>
  );
  const takeBack = (what: string, run: () => void) => (
    <button
      type="button"
      className="pending-note-undo"
      aria-label={`Take back the ${what}`}
      onClick={run}
    >
      Take back
    </button>
  );
  const fixedKeys = editable && !keys && (
    <p className="section-note">
      This database fixes a table's keys, foreign keys, and checks when the table is made.
    </p>
  );

  return (
    <div ref={root} className="structure-tab" data-busy={applying}>
      <Toolbar label="Structure" items={items} />
      <div ref={scroller} className="pane-scroll structure-scroll">
        {overview && (
          <Section
            part="overview"
            headId={headId("overview")}
            title="Overview"
            head={
              comments && (
                <div className="section-head-actions">
                  {plain("Edit comment", faPen, () => setCommenting(true))}
                </div>
              )
            }
          >
            {relation.comment !== "" ? (
              <p className="structure-comment">{relation.comment}</p>
            ) : (
              comments && <p className="section-note">No comment.</p>
            )}
            {relation.unreadable !== "" && <p className="section-note">{relation.unreadable}</p>}
            {changes.comment !== null && (
              <p className="pending-note">
                <span>
                  {changes.comment === "" ? (
                    "The comment will be dropped."
                  ) : (
                    <>
                      The comment will be <q>{changes.comment}</q>.
                    </>
                  )}
                </span>
                {takeBack("comment", () => structure.settle(table, "comment"))}
              </p>
            )}
            {changes.rename !== "" && (
              <p className="pending-note">
                <span>
                  The table will be renamed to <span className="mono">{changes.rename}</span>.
                </span>
                {takeBack("rename", () => structure.settle(table, "rename-table"))}
              </p>
            )}
            {stored && (
              <dl className="fact-tiles">
                {(isTable || relation.estimatedRows >= 0) &&
                  fact(
                    "Estimated rows",
                    relation.estimatedRows < 0
                      ? "never analyzed"
                      : formatCount(Math.round(relation.estimatedRows)),
                  )}
                {(isTable || relation.sizeBytes > 0n) &&
                  fact("Table size", formatBytes(relation.sizeBytes))}
                {(isTable || relation.totalSizeBytes > 0n) &&
                  fact("With indexes", formatBytes(relation.totalSizeBytes))}
                {relation.owner !== "" && fact("Owner", relation.owner)}
                {(isTable || relation.tablespace !== "") &&
                  fact(tablespace, relation.tablespace || "default")}
                {relation.sortingKey !== "" && fact("Sorting key", relation.sortingKey, true)}
                {relation.partitionKey !== "" && fact("Partition key", relation.partitionKey, true)}
                {relation.ttl !== "" && fact("TTL", relation.ttl, true)}
              </dl>
            )}
          </Section>
        )}
        <Section
          part="columns"
          headId={headId("columns")}
          title="Columns"
          count={formatCount(relation.columns.length)}
          head={
            <>
              {relation.primaryKey.length > 0 && (
                <span className="section-fact" title="Primary key">
                  <FontAwesomeIcon icon={faKey} />
                  <span className="wa-visually-hidden">Primary key:</span>
                  {relation.primaryKey.join(", ")}
                </span>
              )}
              {writeReason !== "" && <p className="section-why">{writeReason}</p>}
            </>
          }
        >
          <MetaGrid label="Columns" {...columnList} narrow={medium} />
          {!keysShown && fixedKeys}
        </Section>
        {statistics && (
          <Section part="statistics" headId={headId("statistics")} title="Statistics">
            {statistics(narrow)}
          </Section>
        )}
        {keysShown && (
          <Section
            part="keys"
            headId={headId("keys")}
            title="Keys and constraints"
            count={formatCount(relation.constraints.length)}
            head={
              keys && (
                <div className="section-head-actions">
                  {plain(addKey, faPlus, () => setAdding("key"))}
                </div>
              )
            }
          >
            {keyList.rows.length > 0 ? (
              <MetaGrid label="Keys and constraints" {...keyList} narrow={medium} />
            ) : (
              <p className="section-empty">No keys or constraints.</p>
            )}
            {fixedKeys}
          </Section>
        )}
        {indexesShown && (
          <Section
            part="indexes"
            headId={headId("indexes")}
            title="Indexes"
            count={formatCount(relation.indexes.length)}
            head={
              indexes && (
                <div className="section-head-actions">
                  {plain("Add index", faPlus, () => setAdding("index"))}
                </div>
              )
            }
          >
            {indexList.rows.length > 0 ? (
              <MetaGrid label="Indexes" {...indexList} narrow={medium} />
            ) : (
              <p className="section-empty">No indexes.</p>
            )}
          </Section>
        )}
        {triggersShown && (
          <Section
            part="triggers"
            headId={headId("triggers")}
            title="Triggers"
            count={formatCount(relation.triggers.length)}
            head={
              triggersEditable && (
                <div className="section-head-actions">
                  {plain("Add trigger", faPlus, addTrigger)}
                </div>
              )
            }
          >
            {triggerList.rows.length > 0 ? (
              <MetaGrid label="Triggers" {...triggerList} narrow={medium} />
            ) : (
              <p className="section-empty">No triggers.</p>
            )}
          </Section>
        )}
        {depends && (
          <DependencySections
            relation={relation}
            headId={headId}
            column={usedColumn}
            onColumn={setUsedColumn}
          />
        )}
        {relation.partitions.length > 0 && (
          <Section
            part="partitions"
            headId={headId("partitions")}
            title="Partitions"
            count={partitionCount}
          >
            <MetaGrid label="Partitions" {...partitionList} narrow={medium} />
            {relation.partitionsTruncated && (
              <p className="section-note">
                The {formatCount(relation.partitions.length)} largest partitions: the table has
                more.
              </p>
            )}
          </Section>
        )}
        <Definition
          headId={headId("definition")}
          title={inDump ? asWritten(connection) : "Definition"}
          definition={
            inDump
              ? written.data?.definition
              : relation.definitionDeferred
                ? deferred.data?.definition
                : relation.definition
          }
          late={inDump ? written : relation.definitionDeferred ? deferred : undefined}
          dialect={dump?.dialect}
          onEdit={queryEditable ? editQuery : undefined}
        >
          {changes.viewQuery !== null && (
            <>
              <p className="pending-note">
                <span>The view's query will be replaced with:</span>
                {takeBack("query", () => structure.settle(table, "view-query"))}
              </p>
              <SqlText text={changes.viewQuery} label="Query" className="pending-ddl" />
            </>
          )}
        </Definition>
      </div>
      <StructureBar schema={schema} name={name} changes={changes} touched={touched} uses={uses} />
      <ColumnDrawer
        target={column}
        table={on}
        types={words.types}
        fixed={fixedColumns}
        comments={comments && isTable}
        taken={resulting}
        onSave={saveColumn}
        onClose={() => setColumn(null)}
      />
      <CommentDialog
        open={commenting}
        name={on}
        comment={shownComment}
        onSave={(text) => structure.setComment(table, relation.comment, text)}
        onClose={() => setCommenting(false)}
      />
      <SqlDrawer target={sql} onClose={() => setSql(null)} />
      <KeyDialog
        open={adding === "key"}
        allowed={allowed}
        columns={resulting}
        tables={tables}
        onAdd={(key) => structure.addConstraint(table, key)}
        onClose={() => setAdding(null)}
      />
      <IndexDialog
        open={adding === "index"}
        columns={resulting}
        onAdd={(index) => structure.addIndex(table, index)}
        onClose={() => setAdding(null)}
      />
      <RenameDialog
        open={renaming}
        name={name}
        pending={changes.rename}
        onRename={(to) => structure.renameTable(table, name, to)}
        onClose={() => setRenaming(false)}
      />
      <DropDialog
        open={dropping}
        connectionId={connection.id}
        schema={schema}
        name={name}
        holds={[
          relation.estimatedRows >= 0
            ? `~${countOf(Math.round(relation.estimatedRows), "row")}`
            : "",
          relation.totalSizeBytes > 0n ? formatBytes(relation.totalSizeBytes) : "",
          countOf(relation.columns.length, "column"),
          relation.indexes.length > 0 ? countOf(relation.indexes.length, "index", "indexes") : "",
          relation.triggers.length > 0 ? countOf(relation.triggers.length, "trigger") : "",
        ].filter(Boolean)}
        pending={pending.count(table) + structure.count(table)}
        onClose={() => setDropping(false)}
        onDropped={async () => {
          notify(`Dropped ${on}`);
          pending.discard(table);
          structure.discard(table);
          const next = store.closeTable(schema, name);
          await invalidateCatalog(connection.id);
          await navigate(hrefAfter(connection.id, next), {
            replace: true,
          });
        }}
      />
    </div>
  );
}

/**
 * Definition is a relation's definition, or the one read after it where GetRelation left it out. onEdit opens a
 * view's query to edit, where it can change; children are what waits to replace it.
 */
function Definition({
  headId,
  title,
  definition,
  late,
  dialect,
  onEdit,
  children,
}: {
  headId: string;
  title: string;
  /** definition is undefined until it is read. */
  definition: string | undefined;
  /** late is what reads it, where the relation came without it. */
  late?: UseQueryResult;
  /** dialect is a dump's, whose text is not its connection's. */
  dialect?: string;
  onEdit?: () => void;
  children?: ReactNode;
}) {
  return (
    <Section
      part="definition"
      headId={headId}
      title={title}
      head={
        <div className="section-head-actions">
          {onEdit && (
            <wa-button size="s" appearance="plain" onClick={onEdit}>
              <span slot="start">
                <FontAwesomeIcon icon={faPen} />
              </span>
              Edit query
            </wa-button>
          )}
          {definition !== undefined && (
            <wa-copy-button value={definition} copy-label="Copy"></wa-copy-button>
          )}
        </div>
      }
    >
      {late?.error ? (
        <ErrorCallout
          title="The definition could not be read"
          error={late.error}
          onRetry={() => void late.refetch()}
          retrying={late.isFetching}
        />
      ) : definition === undefined ? (
        <div className="ddl ddl-reading" role="status" aria-label="Reading the definition">
          <wa-skeleton effect="sheen" style={{ width: "38%" }}></wa-skeleton>
          <wa-skeleton effect="sheen" style={{ width: "62%" }}></wa-skeleton>
          <wa-skeleton effect="sheen" style={{ width: "54%" }}></wa-skeleton>
        </div>
      ) : definition === "" && dialect !== undefined ? (
        <p className="section-note">The file holds no definition of it.</p>
      ) : (
        <SqlText text={definition} dialect={dialect} />
      )}
      {children}
    </Section>
  );
}
