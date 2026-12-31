import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tree-item/tree-item.js";
import "@awesome.me/webawesome-pro/dist/components/tree/tree.js";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { useQuery } from "@tanstack/react-query";
import { useMemo, useState } from "react";
import { useNavigate } from "react-router";

import { Capability } from "~/gen/dbselect/v1/connection_pb";
import {
  type Dependency,
  DependencyDirection,
  DependencyEvidence,
  DependencyKind,
} from "~/gen/dbselect/v1/dependency_pb";
import { errorMessage } from "~/lib/api";
import { can } from "~/lib/engine";
import { own } from "~/lib/events";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "~/workspace/context";
import { routineHref, tabHref } from "~/workspace/store";
import { DependencyRow, NAMED_WHY } from "./dependency-row";
import { columnsOf, isAbove, marker, type Named, objectKey, opensLevel, written } from "./model";
import { levelQuery } from "./use-dependents";

/** treeKeys are the keys the tree takes from whatever in it has the focus, which a source scrolls by. */
const treeKeys = new Set(["ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight", "Home", "End"]);

/** keepKeys keeps the keys that scroll a source from the tree around it. */
function keepKeys(element: HTMLElement | null) {
  const keep = (event: KeyboardEvent) => {
    if (treeKeys.has(event.key)) {
      event.stopPropagation();
    }
  };
  element?.addEventListener("keydown", keep);
  return () => element?.removeEventListener("keydown", keep);
}

/**
 * DependencyTree is a list of what uses an object, or of what it uses: each opens to its source and its own list, read
 * as it is opened. Enter, Left, and Right are the tree's own.
 */
export function DependencyTree({
  label,
  dependencies,
  root,
  column,
  direction,
}: {
  label: string;
  dependencies: readonly Dependency[];
  /** root is what the list is of, and column the one of its columns, or empty. */
  root: Named;
  column: string;
  direction: DependencyDirection;
}) {
  const path = useMemo(() => [root], [root]);
  return (
    <wa-tree
      className="dep-tree"
      aria-label={label}
      selection="leaf"
      style={{ "--indent-guide-width": "1px" }}
    >
      {dependencies.map((d) => (
        <Item
          key={d.object ? objectKey(d.object) : ""}
          dependency={d}
          path={path}
          column={column}
          direction={direction}
        />
      ))}
    </wa-tree>
  );
}

function Item({
  dependency: d,
  path,
  column,
  direction,
}: {
  dependency: Dependency;
  /** path is the way here: the list's own object first, what this is listed under last. */
  path: readonly Named[];
  column: string;
  direction: DependencyDirection;
}) {
  const { connection } = useWorkspace();
  const [asked, setAsked] = useState(false);
  const object = d.object!;
  const under = path.at(-1)!;
  const above = isAbove(path, object);
  const deep = !above && opensLevel(object, direction);
  const opens = deep || (!above && d.source !== "");
  const read = useQuery({
    ...levelQuery(connection.id, object, "", direction),
    enabled: deep && asked,
  });
  const drawn = asked && (!deep || read.isSuccess || read.isError);
  const level = read.data?.level;
  const beneath = useMemo(() => [...path, object], [path, object]);
  const { after, uses } = columnsOf(d, direction, column);
  const usedBy = direction === DependencyDirection.USED_BY;
  return (
    <wa-tree-item lazy={opens && !drawn} onwa-lazy-load={own(() => setAsked(true))}>
      <span className="dep-label">
        {path.length > 1 && (
          <span className="dep-trail text-quiet mono" aria-hidden="true">
            {path
              .slice(1)
              .map((o) => o.name)
              .join(" › ")}
          </span>
        )}
        <DependencyRow dependency={d} home={under} after={after} uses={uses}>
          {above && (
            <span
              className="chip chip-quiet"
              title="It is on the way here, so it is not opened again."
            >
              already above
            </span>
          )}
        </DependencyRow>
      </span>
      {drawn && (
        <Source
          dependency={d}
          text={level?.source || d.source}
          unreadable={level?.sourceUnreadable ?? ""}
          names={usedBy ? [under.name, column] : []}
        />
      )}
      {drawn && read.error && (
        <wa-tree-item className="dep-part">
          <span className="dep-note">
            <span className="field-error">
              Its own uses could not be read.{" "}
              <span className="mono">{errorMessage(read.error)}</span>
            </span>
            <wa-button
              size="s"
              appearance="outlined"
              loading={read.isFetching}
              onClick={() => void read.refetch()}
            >
              Try again
            </wa-button>
          </span>
        </wa-tree-item>
      )}
      {drawn && level && level.unread.length > 0 && (
        <wa-tree-item className="dep-part">
          <span className="dep-note">
            <FontAwesomeIcon icon={faTriangleExclamation} /> This list is short.{" "}
            {level.unread.join(" ")}
          </span>
        </wa-tree-item>
      )}
      {drawn &&
        level?.dependencies.map((next) => (
          <Item
            key={next.object ? objectKey(next.object) : ""}
            dependency={next}
            path={beneath}
            column=""
            direction={direction}
          />
        ))}
      {drawn && level?.dependencies.length === 0 && (
        <wa-tree-item className="dep-part">
          <span className="dep-note text-quiet">{usedBy ? "Used by" : "Uses"}: none found.</span>
        </wa-tree-item>
      )}
    </wa-tree-item>
  );
}

/** Source is what an opened thing is: its text, with what it is listed for marked, and the way to its tab. */
function Source({
  dependency: d,
  text,
  unreadable,
  names,
}: {
  dependency: Dependency;
  text: string;
  unreadable: string;
  names: readonly string[];
}) {
  const open = useOpen(d.object!);
  const wanted = names.join("\n");
  const mark = useMemo(() => marker(wanted.split("\n")), [wanted]);
  const named = d.evidence === DependencyEvidence.NAMED;
  const { name } = written(d.object!);
  if (text === "" && unreadable === "" && !named && !open) {
    return null;
  }
  return (
    <wa-tree-item className="dep-part">
      <div ref={keepKeys} className="dep-source">
        {named && <p className="form-note text-quiet">{NAMED_WHY}</p>}
        {text !== "" ? (
          <SqlText text={text} label={`Source of ${name}`} mark={mark} />
        ) : (
          unreadable !== "" && (
            <p className="form-note text-quiet">Its source is not shown: {unreadable}.</p>
          )
        )}
        {open && (
          <wa-button size="s" appearance="plain" onClick={open.run}>
            Open{open.name !== "" && <> {open.name}</>}
            <span className="wa-visually-hidden"> {name}</span>
          </wa-button>
        )}
      </div>
    </wa-tree-item>
  );
}

/** useOpen opens an object's tab, or its table's, named where it is not the object's own. Not everything has one. */
export function useOpen(object: Named): Opener | undefined {
  return useOpener()(object);
}

/** Opener opens a tab: name is whose, where it is not the object's own. */
export interface Opener {
  name: string;
  run: () => void;
}

/** useOpener is useOpen for any object, asked for when it is known. */
export function useOpener(): (object: Named) => Opener | undefined {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  return (object) => openerOf(connection, store, navigate, object);
}

function openerOf(
  connection: ReturnType<typeof useWorkspace>["connection"],
  store: ReturnType<typeof useWorkspace>["store"],
  navigate: ReturnType<typeof useNavigate>,
  object: Named,
): Opener | undefined {
  const { schema, name, table, id } = object;
  switch (object.kind) {
    case DependencyKind.TABLE:
    case DependencyKind.VIEW:
    case DependencyKind.MATERIALIZED_VIEW:
      return {
        name: "",
        run: () => void navigate(tabHref(connection.id, store.openTable(schema, name))),
      };
    case DependencyKind.FUNCTION:
    case DependencyKind.PROCEDURE:
    case DependencyKind.PACKAGE:
      return can(connection, Capability.ROUTINES)
        ? { name: "", run: () => void navigate(routineHref(connection.id, schema, id || name)) }
        : undefined;
    case DependencyKind.SEQUENCE:
      return can(connection, Capability.ALTER_SEQUENCES)
        ? {
            name: "",
            run: () => void navigate(tabHref(connection.id, store.openSequence(schema, name))),
          }
        : undefined;
  }
  return table === ""
    ? undefined
    : {
        name: table,
        run: () => void navigate(tabHref(connection.id, store.openTable(schema, table))),
      };
}
