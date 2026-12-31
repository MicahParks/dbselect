import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import "@awesome.me/webawesome-pro/dist/components/skeleton/skeleton.js";
import { faChartNetwork } from "@fortawesome/sharp-solid-svg-icons/faChartNetwork";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { type RefObject, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { type RelationDetails, RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { DependencyDirection, DependencyKind } from "~/gen/dbselect/v1/dependency_pb";
import type { ListDependenciesResponse } from "~/gen/dbselect/v1/dbselect_service_pb";
import { formatCount } from "~/lib/text";
import { Section } from "~/table/structure-section";
import { useWorkspace } from "~/workspace/context";
import { tabHref } from "~/workspace/store";
import { DependencyTree } from "./dependency-tree";
import type { Named } from "./model";
import { NotSeen, ShortList } from "./unseen";
import { levelQuery } from "./use-dependents";

/** dependencyParts are the two sections as the Structure tab's jump names them. */
export const dependencyParts = [
  { id: "used-by", label: "Used by", pending: false },
  { id: "uses", label: "Uses", pending: false },
];

/** objectOf names a relation as the lists and the graph ask of it. */
export function objectOf(relation: Pick<RelationDetails, "schema" | "name" | "kind">): Named {
  const { schema, name } = relation;
  const kind =
    relation.kind === RelationKind.VIEW
      ? DependencyKind.VIEW
      : relation.kind === RelationKind.MATERIALIZED_VIEW
        ? DependencyKind.MATERIALIZED_VIEW
        : DependencyKind.TABLE;
  return { kind, schema, name, table: "", id: "", type: "" };
}

/**
 * DependencySections are what uses a table or a view, or one column of it, and what the whole of it uses. column is
 * the one Used by is of, which a column's row sets too.
 */
export function DependencySections({
  relation,
  headId,
  column,
  onColumn,
}: {
  relation: RelationDetails;
  headId: (part: string) => string;
  column: string;
  onColumn: (column: string) => void;
}) {
  return (
    <>
      <DependencySection
        relation={relation}
        part="used-by"
        headId={headId("used-by")}
        title="Used by"
        direction={DependencyDirection.USED_BY}
        subject={(of) => `What uses ${of}`}
        column={column}
        onColumn={onColumn}
      />
      <DependencySection
        relation={relation}
        part="uses"
        headId={headId("uses")}
        title="Uses"
        direction={DependencyDirection.USES}
        subject={(of) => `What ${of} uses`}
      />
    </>
  );
}

/** useSeen is on once an element has been in sight. */
function useSeen(ref: RefObject<HTMLElement | null>): boolean {
  const [seen, setSeen] = useState(false);
  useEffect(() => {
    if (!ref.current || seen) {
      return;
    }
    const watcher = new IntersectionObserver((entries) => {
      if (entries.some((entry) => entry.isIntersecting)) {
        setSeen(true);
      }
    });
    watcher.observe(ref.current);
    return () => watcher.disconnect();
  }, [ref, seen]);
  return seen;
}

function DependencySection({
  relation,
  part,
  headId,
  title,
  direction,
  subject,
  column: picked = "",
  onColumn,
}: {
  relation: RelationDetails;
  part: string;
  headId: string;
  title: string;
  direction: DependencyDirection;
  /** subject says what is listed of a name, at the start of a sentence. */
  subject: (of: string) => string;
  column?: string;
  /** onColumn picks the column the list is of, where it can be of one. */
  onColumn?: (column: string) => void;
}) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const body = useRef<HTMLDivElement>(null);
  const seen = useSeen(body);
  const columns = relation.columns.map((c) => c.name);
  // A column that was dropped or renamed since is the whole again.
  const column = columns.includes(picked) ? picked : "";
  const root = useMemo(() => objectOf(relation), [relation]);
  const read = useQuery({
    ...levelQuery(connection.id, root, column, direction),
    enabled: seen,
  });
  const level = read.data?.level;
  const found = level?.dependencies.length ?? 0;
  const of = column === "" ? relation.name : `${relation.name}.${column}`;
  return (
    <Section
      part={part}
      headId={headId}
      title={title}
      head={
        <>
          {found > 0 && <span className="section-fact">{formatCount(found)} found</span>}
          {onColumn && columns.length > 0 && (
            <wa-select
              size="s"
              className="inline-label mono-value dep-for"
              label="For"
              value={String(columns.indexOf(column) + 1)}
              onInput={(e) => {
                const place = Number((e.target as WaSelect).value);
                onColumn(columns[place - 1] ?? "");
              }}
            >
              <wa-option value="0">
                {root.kind === DependencyKind.TABLE ? "The whole table" : "The whole view"}
              </wa-option>
              {columns.map((name, i) => (
                <wa-option key={name} value={String(i + 1)}>
                  {name}
                </wa-option>
              ))}
            </wa-select>
          )}
          {onColumn && (
            <wa-button
              size="s"
              appearance="outlined"
              className={columns.length > 0 ? undefined : "dep-end"}
              onClick={() =>
                void navigate(
                  tabHref(
                    connection.id,
                    store.openDependencies({
                      objectKind: root.kind,
                      schema: root.schema,
                      name: root.name,
                      routineId: "",
                    }),
                  ),
                )
              }
            >
              <span slot="start">
                <FontAwesomeIcon icon={faChartNetwork} />
              </span>
              Graph
              <span className="wa-visually-hidden">
                {" "}
                of what uses {relation.name}, and what it uses
              </span>
            </wa-button>
          )}
        </>
      }
    >
      <div ref={body} className="dep-list">
        <LevelList
          read={read}
          subject={subject(of)}
          root={root}
          column={column}
          direction={direction}
        />
      </div>
    </Section>
  );
}

/** LevelList is one list as far as it is read: what it holds, what it could not read, and what no list holds. */
export function LevelList({
  read,
  subject,
  root,
  column,
  direction,
  unseen = true,
}: {
  read: UseQueryResult<ListDependenciesResponse>;
  /** subject says what is listed, at the start of a sentence: "What uses orders". */
  subject: string;
  root: Named;
  column: string;
  direction: DependencyDirection;
  /** unseen is false where the screen says once, elsewhere, what no list holds. */
  unseen?: boolean;
}) {
  const level = read.data?.level;
  return read.error ? (
    <ErrorCallout
      title={`${subject} could not be read`}
      error={read.error}
      onRetry={() => void read.refetch()}
      retrying={read.isFetching}
    />
  ) : level === undefined ? (
    <div className="dep-tree dep-reading" role="status" aria-label={`Reading ${lowered(subject)}`}>
      <wa-skeleton effect="sheen" style={{ width: "48%" }}></wa-skeleton>
      <wa-skeleton effect="sheen" style={{ width: "62%" }}></wa-skeleton>
      <wa-skeleton effect="sheen" style={{ width: "54%" }}></wa-skeleton>
    </div>
  ) : (
    <>
      <ShortList unread={level.unread} />
      {level.records !== "" && <p className="stage-note">{level.records}</p>}
      {level.dependencies.length === 0 ? (
        <p className="stage-note">None found.</p>
      ) : (
        <DependencyTree
          // Another column's list is another tree: what was open in the last is not open in it.
          key={column}
          label={subject}
          dependencies={level.dependencies}
          root={root}
          column={column}
          direction={direction}
        />
      )}
      {unseen && <NotSeen engine={[level.notSeen]} />}
    </>
  );
}

function lowered(sentence: string): string {
  return sentence.charAt(0).toLowerCase() + sentence.slice(1);
}
