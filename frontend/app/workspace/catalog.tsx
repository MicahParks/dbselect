import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown/dropdown.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import "@awesome.me/webawesome-pro/dist/components/tree-item/tree-item.js";
import "@awesome.me/webawesome-pro/dist/components/tree/tree.js";
import type WaTreeItem from "@awesome.me/webawesome-pro/dist/components/tree-item/tree-item.js";
import { faArrowsRotate } from "@fortawesome/sharp-solid-svg-icons/faArrowsRotate";
import { faBox } from "@fortawesome/sharp-solid-svg-icons/faBox";
import { faCodeCompare } from "@fortawesome/sharp-solid-svg-icons/faCodeCompare";
import { faEye } from "@fortawesome/sharp-solid-svg-icons/faEye";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { faFunction } from "@fortawesome/sharp-solid-svg-icons/faFunction";
import { faLayerGroup } from "@fortawesome/sharp-solid-svg-icons/faLayerGroup";
import { faListOl } from "@fortawesome/sharp-solid-svg-icons/faListOl";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { faShapes } from "@fortawesome/sharp-solid-svg-icons/faShapes";
import { faSliders } from "@fortawesome/sharp-solid-svg-icons/faSliders";
import { faTable } from "@fortawesome/sharp-solid-svg-icons/faTable";
import { faTableColumns } from "@fortawesome/sharp-solid-svg-icons/faTableColumns";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, startTransition, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { useNavigate, useParams, useSearchParams } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { compareFiles } from "~/compare/files";
import { DumpHead, DumpMark } from "~/dump/status";
import { FileChanged } from "~/files/file-changed";
import { fileIcon, fileName, isDataFiles, isDump, isFiles } from "~/files/model";
import { openFiles } from "~/files/open";
import {
  type Package,
  type Relation,
  RelationKind,
  type Routine,
} from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { can, lacks } from "~/lib/engine";
import { typed } from "~/lib/events";
import { catalogQuery, invalidateCatalog } from "~/lib/session";
import { typesColumns } from "~/table/import/types";
import { NewTableDialog } from "~/table/new-table";
import { filterSchemas, schemaSize } from "./catalog-filter";
import { useWorkspace } from "./context";
import { routineHref, tabHref } from "./store";

/** relationIcons is the icon of each kind of relation, in the catalog and at the head of its tab. */
export const relationIcons = {
  [RelationKind.TABLE]: faTable,
  [RelationKind.PARTITIONED_TABLE]: faTableColumns,
  [RelationKind.VIEW]: faEye,
  [RelationKind.MATERIALIZED_VIEW]: faLayerGroup,
  [RelationKind.FOREIGN_TABLE]: faPlug,
  [RelationKind.UNSPECIFIED]: faTable,
};

export function Catalog() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const params = useParams<{ schema?: string; name?: string; routine?: string }>();
  const [search] = useSearchParams();
  const files = isDataFiles(connection);
  const dump = isDump(connection);
  const [filter, setFilter] = useState("");
  const [includeSystem, setIncludeSystem] = useState(false);
  const catalog = useQuery(catalogQuery(connection.id, includeSystem));
  const [creating, setCreating] = useState(false);
  const [byFile, setByFile] = useState(false);
  const createReason = lacks(connection, Capability.CREATE_TABLE);
  const importable =
    !connection.readOnly &&
    createReason === "" &&
    can(connection, Capability.IMPORT) &&
    typesColumns(connection.engine);
  // A sequence opens in a tab of its own where the connection reads and changes one.
  const sequences = dump || can(connection, Capability.ALTER_SEQUENCES);
  // A routine opens in one where the connection reads its source, and a package's in the package's.
  const routines = dump || can(connection, Capability.ROUTINES);
  const routineOf = (schema: string, routineId: string, call?: string) => ({
    "data-schema": routines && routineId !== "" ? schema : undefined,
    "data-routine": routines && routineId !== "" ? routineId : undefined,
    "data-call": call,
    selected:
      routines &&
      params.schema === schema &&
      params.routine === routineId &&
      (search.get("call") ?? undefined) === call,
  });
  // Where a table can be made: the schemas that are not the system's, the connection's own first.
  const creatable = (catalog.data?.schemas ?? [])
    .filter((s) => !s.system)
    .map((s) => s.name)
    .sort(
      (a, b) => Number(b === connection.defaultSchema) - Number(a === connection.defaultSchema),
    );

  const newTable = (file: boolean) => {
    setByFile(file);
    setCreating(true);
  };

  const needle = filter.trim().toLowerCase();
  const tables = catalog.data?.schemas.flatMap((s) => s.relations.map((r) => r.name)) ?? [];
  const schemas = useMemo(
    () => filterSchemas(catalog.data?.schemas ?? [], needle),
    [catalog.data, needle],
  );

  const onSelect = (event: Event) => {
    const item = (event as CustomEvent<{ selection: WaTreeItem[] }>).detail.selection[0];
    const schema = item?.dataset.schema;
    const name = item?.dataset.name;
    const { sequence, routine, call } = item?.dataset ?? {};
    if (schema && name) {
      void navigate(tabHref(connection.id, store.openTable(schema, name)));
    } else if (schema && sequence) {
      void navigate(tabHref(connection.id, store.openSequence(schema, sequence)));
    } else if (schema && routine) {
      void navigate(routineHref(connection.id, schema, routine, call));
    }
  };

  return (
    <>
      <div className="sidebar-tools">
        <wa-input
          className="catalog-filter label-hidden"
          size="s"
          label="Filter"
          placeholder="Filter…"
          type="search"
          value={filter}
          onInput={(e) => setFilter(typed(e))}
          with-clear
        >
          <span slot="start">
            <FontAwesomeIcon icon={faMagnifyingGlass} />
          </span>
        </wa-input>
        {files && (
          <>
            <wa-button id="add-files" size="s" appearance="plain" onClick={openFiles}>
              <FontAwesomeIcon icon={faPlus} />
              <span className="wa-visually-hidden">Add files</span>
            </wa-button>
            <wa-tooltip for="add-files">Add files</wa-tooltip>
            {tables.length > 1 && (
              <>
                <wa-button
                  id="compare-files"
                  size="s"
                  appearance="plain"
                  onClick={() => void navigate(compareFiles(connection.id, tables[0]!, tables))}
                >
                  <FontAwesomeIcon icon={faCodeCompare} />
                  <span className="wa-visually-hidden">Compare files</span>
                </wa-button>
                <wa-tooltip for="compare-files">Compare files</wa-tooltip>
              </>
            )}
          </>
        )}
        {!connection.readOnly && (
          <>
            <wa-button
              id="new-table"
              size="s"
              appearance="plain"
              disabled={creatable.length === 0 || createReason !== ""}
              onClick={() => newTable(false)}
            >
              <FontAwesomeIcon icon={faPlus} />
              <span className="wa-visually-hidden">New table</span>
            </wa-button>
            <wa-tooltip for="new-table">{createReason || "New table"}</wa-tooltip>
          </>
        )}
        <wa-dropdown
          placement="bottom-end"
          onwa-select={(e) => {
            const item = (e as CustomEvent<{ item: { value: string; checked: boolean } }>).detail
              .item;
            if (item.value === "system") {
              setIncludeSystem(item.checked);
            } else if (item.value === "refresh") {
              void invalidateCatalog(connection.id);
            } else if (item.value === "from-file") {
              newTable(true);
            }
          }}
        >
          <wa-button
            slot="trigger"
            id="catalog-options"
            size="s"
            appearance="plain"
            loading={catalog.isFetching}
          >
            <FontAwesomeIcon icon={faSliders} />
            <span className="wa-visually-hidden">Catalog options</span>
          </wa-button>
          <wa-dropdown-item value="refresh">
            <FontAwesomeIcon slot="icon" icon={faArrowsRotate} fixedWidth />
            Refresh
          </wa-dropdown-item>
          {importable && (
            <wa-dropdown-item value="from-file" disabled={creatable.length === 0}>
              <FontAwesomeIcon slot="icon" icon={faFileImport} fixedWidth />
              New table from a file…
            </wa-dropdown-item>
          )}
          {!isFiles(connection) && (
            <wa-dropdown-item value="system" type="checkbox" checked={includeSystem}>
              System schemas
            </wa-dropdown-item>
          )}
        </wa-dropdown>
        <wa-tooltip for="catalog-options">Catalog options</wa-tooltip>
        {/* Outside the sidebar, which clips what it holds: a checker takes a label past its edge for a hidden one. */}
        {createPortal(
          <NewTableDialog
            open={creating}
            file={byFile}
            schemas={creatable}
            onClose={() => setCreating(false)}
            onCreated={(schema, name) =>
              void navigate(tabHref(connection.id, store.openTable(schema, name)))
            }
          />,
          document.body,
        )}
      </div>
      <div className="sidebar-scroll">
        <nav className="catalog" aria-label="Database catalog">
          {dump && <DumpHead />}
          {catalog.isPending && (
            <div className="wa-stack wa-gap-s" style={{ padding: "var(--wa-space-s)" }}>
              <wa-skeleton effect="sheen"></wa-skeleton>
              <wa-skeleton effect="sheen"></wa-skeleton>
              <wa-skeleton effect="sheen"></wa-skeleton>
            </div>
          )}
          {catalog.error && <ErrorCallout title="Catalog unavailable" error={catalog.error} />}
          {catalog.isSuccess && schemas.length === 0 && (
            <p className="text-quiet" style={{ padding: "var(--wa-space-s)" }}>
              {needle ? "Nothing matches." : dump ? "No table yet." : "No schemas to show."}
            </p>
          )}
          {schemas.length > 0 && (
            <wa-tree
              selection="leaf"
              onwa-selection-change={onSelect}
              style={{ "--indent-guide-width": "1px" }}
            >
              {schemas.map((schema) => (
                <Branch
                  key={schema.name}
                  label={<span className="catalog-schema">{schema.name}</span>}
                  count={schema.relations.length}
                  expanded={needle !== "" || schemas.length === 1 || schema.name === "public"}
                  empty={schemaSize(schema) === 0}
                >
                  {byWorkbook(files, schema.relations).map(({ path, relations }) => {
                    const leaves = relations.map((rel) => (
                      <wa-tree-item
                        key={rel.name}
                        data-schema={schema.name}
                        data-name={rel.name}
                        selected={params.schema === schema.name && params.name === rel.name}
                        title={rel.comment || undefined}
                      >
                        <FontAwesomeIcon
                          icon={files ? fileIcon(rel.comment) : relationIcons[rel.kind]}
                          className="catalog-icon"
                          fixedWidth
                        />
                        <span className="catalog-item truncate">{rel.name}</span>
                        {files && <FileChanged connectionId={connection.id} table={rel.name} />}
                        {dump && <DumpMark schema={schema.name} name={rel.name} />}
                      </wa-tree-item>
                    ));
                    return path === "" ? (
                      leaves
                    ) : (
                      <Branch
                        key={path}
                        label={
                          <>
                            <FontAwesomeIcon
                              icon={fileIcon(path)}
                              className="catalog-icon"
                              fixedWidth
                            />
                            <span className="catalog-item truncate" title={path}>
                              {fileName(path)}
                            </span>
                          </>
                        }
                        count={relations.length}
                        expanded
                      >
                        {leaves}
                      </Branch>
                    );
                  })}
                  {schema.routines.length > 0 && (
                    <Branch
                      label={<GroupLabel icon={faFunction}>Functions</GroupLabel>}
                      count={schema.routines.length}
                      expanded={needle !== ""}
                    >
                      {schema.routines.map((fn, i) => (
                        <RoutineItem
                          key={`${fn.name}-${i}`}
                          routine={fn}
                          {...routineOf(schema.name, fn.id)}
                        />
                      ))}
                    </Branch>
                  )}
                  {schema.packages.length > 0 && (
                    <Branch
                      label={<GroupLabel icon={faBox}>Packages</GroupLabel>}
                      count={schema.packages.length}
                      expanded={needle !== ""}
                    >
                      {schema.packages.map((pkg) => (
                        <Branch
                          key={pkg.name}
                          label={<PackageLabel pkg={pkg} />}
                          count={pkg.routines.length}
                          expanded={needle !== ""}
                          empty={pkg.routines.length === 0 && !routines}
                        >
                          {routines && (
                            <wa-tree-item {...routineOf(schema.name, pkg.name)}>
                              <span className="catalog-item truncate">Spec and body</span>
                            </wa-tree-item>
                          )}
                          {pkg.routines.map((fn, i) => (
                            <RoutineItem
                              key={`${fn.name}-${i}`}
                              routine={fn}
                              {...routineOf(schema.name, fn.id === "" ? "" : pkg.name, fn.id)}
                            />
                          ))}
                        </Branch>
                      ))}
                    </Branch>
                  )}
                  {schema.sequences.length > 0 && (
                    <Branch
                      label={<GroupLabel icon={faListOl}>Sequences</GroupLabel>}
                      count={schema.sequences.length}
                      expanded={needle !== ""}
                    >
                      {schema.sequences.map((seq) => (
                        <wa-tree-item
                          key={seq.name}
                          title={seq.dataType}
                          data-schema={sequences ? schema.name : undefined}
                          data-sequence={sequences ? seq.name : undefined}
                          selected={
                            params.schema === schema.name && params.name === seq.name && sequences
                          }
                        >
                          <span className="catalog-item truncate mono">{seq.name}</span>
                        </wa-tree-item>
                      ))}
                    </Branch>
                  )}
                  {schema.enumTypes.length > 0 && (
                    <Branch
                      label={<GroupLabel icon={faShapes}>Enum types</GroupLabel>}
                      count={schema.enumTypes.length}
                      expanded={needle !== ""}
                    >
                      {schema.enumTypes.map((en) => (
                        <wa-tree-item key={en.name} title={en.labels.join(", ")}>
                          <span className="catalog-item truncate mono">{en.name}</span>
                        </wa-tree-item>
                      ))}
                    </Branch>
                  )}
                </Branch>
              ))}
            </wa-tree>
          )}
        </nav>
      </div>
    </>
  );
}

/** byWorkbook puts together the sheets of each workbook that has several, under its path. */
function byWorkbook(files: boolean, relations: Relation[]) {
  if (!files) {
    return [{ path: "", relations }];
  }
  const all = new Map<string, Relation[]>();
  for (const rel of relations) {
    const sheets = all.get(rel.comment);
    if (sheets) {
      sheets.push(rel);
    } else {
      all.set(rel.comment, [rel]);
    }
  }
  return [...all].map(([path, group]) => ({
    path: group.length > 1 ? path : "",
    relations: group,
  }));
}

// A branch draws its items once first expanded, in a transition so its spinner shows: pg_catalog holds thousands.
export function Branch({
  label,
  count,
  expanded,
  empty = false,
  children,
}: {
  label: ReactNode;
  count: number;
  expanded: boolean;
  empty?: boolean;
  children: ReactNode;
}) {
  const [drawn, setDrawn] = useState(expanded);
  return (
    <wa-tree-item
      // An item is taken for a leaf as it is first drawn, so a schema's first table draws it anew.
      key={empty ? "leaf" : "branch"}
      expanded={expanded}
      lazy={!drawn && !empty}
      onwa-lazy-load={(e) => {
        if (e.target === e.currentTarget) startTransition(() => setDrawn(true));
      }}
    >
      {label}
      <span className="catalog-count">{count}</span>
      {drawn && children}
    </wa-tree-item>
  );
}

function RoutineItem({
  routine,
  ...item
}: {
  routine: Routine;
  "data-schema"?: string;
  "data-routine"?: string;
  "data-call"?: string;
  selected: boolean;
}) {
  return (
    <wa-tree-item
      {...item}
      title={`${routine.name}(${routine.arguments})${routine.returnType ? " → " + routine.returnType : ""}`}
    >
      <span className="catalog-item truncate mono">
        {routine.name}
        <span className="text-quiet">({routine.arguments})</span>
      </span>
    </wa-tree-item>
  );
}

function PackageLabel({ pkg }: { pkg: Package }) {
  const status = `${pkg.hasBody ? "Spec and body" : "Spec, no body"}${pkg.valid ? "" : ", invalid"}`;
  return (
    <span className="catalog-item truncate mono" title={status}>
      {pkg.name}
      {!pkg.valid && <span className="text-quiet"> invalid</span>}
    </span>
  );
}

function GroupLabel({ icon, children }: { icon: IconDefinition; children: ReactNode }) {
  return (
    <>
      <FontAwesomeIcon icon={icon} className="catalog-icon" fixedWidth />
      <span className="catalog-group">{children}</span>
    </>
  );
}
