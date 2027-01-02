import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import type { IconDefinition } from "@fortawesome/fontawesome-svg-core";
import { faListOl } from "@fortawesome/sharp-solid-svg-icons/faListOl";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { queryOptions, useQuery } from "@tanstack/react-query";

import { wordOf } from "~/files/kinds";
import { RelationKind } from "~/gen/dbselect/v1/catalog_pb";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { client } from "~/lib/api";
import { catalogQuery } from "~/lib/session";
import { formatCount } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "~/workspace/context";
import { relationIcons, routineIcon } from "~/workspace/kind-icons";
import { useDump } from "./model";

type Kind = "relation" | "sequence" | "routine";

/** dumpDefinitionQuery reads an object's statements as a dump has them. Its key is under the relations' own. */
export function dumpDefinitionQuery(
  connectionId: string,
  schema: string,
  kind: Kind,
  value: string,
) {
  return queryOptions({
    queryKey: ["relation", connectionId, "dump", schema, kind, value],
    queryFn: () =>
      client.getDumpDefinition({ connectionId, schema, object: { case: kind, value } }),
    staleTime: Infinity,
  });
}

const words: Record<Kind, { icon: IconDefinition; label: string; note: string }> = {
  relation: {
    icon: relationIcons[RelationKind.VIEW],
    label: "view",
    note: "A dump holds a view's definition and none of its rows: a server works them out.",
  },
  sequence: {
    icon: faListOl,
    label: "sequence",
    note: "Nothing in a dump runs. This is the sequence's text.",
  },
  routine: {
    icon: routineIcon,
    label: "function",
    note: "Nothing in a dump runs. This is the function's text.",
  },
};

/** DefinitionPane is the tab of what a dump holds the text of alone: a view, a sequence, or a function. */
export function DefinitionPane({
  schema,
  kind,
  value,
}: {
  schema: string;
  kind: Kind;
  /** value is the object's name, or a routine's id. */
  value: string;
}) {
  const { connection } = useWorkspace();
  const dump = useDump(connection);
  const read = useQuery(dumpDefinitionQuery(connection.id, schema, kind, value));
  const catalog = useQuery(catalogQuery(connection.id, false));
  const routine = catalog.data?.schemas
    .find((s) => s.name === schema)
    ?.routines.find((r) => kind === "routine" && r.id === value);
  const name = routine?.name ?? value;
  const relation = catalog.data?.schemas
    .find((s) => s.name === schema)
    ?.relations.find((r) => kind === "relation" && r.name === value);
  const { label, note } = words[kind];
  const icon = relation ? relationIcons[relation.kind] : words[kind].icon;
  const word = wordOf(connection);
  const text = read.data?.definition;
  return (
    <div className="tab-pane">
      <header className="pane-head table-head">
        <FontAwesomeIcon icon={icon} className="table-head-icon" fixedWidth />
        <h1 className="pane-title table-title mono" title={`${schema}.${name}`}>
          <span className="truncate">
            <span className="table-title-schema">{schema}.</span>
            {name}
          </span>
        </h1>
        <span className="chip table-kind">{label}</span>
        <span className="pane-facts">
          {read.data && read.data.line > 0n && <span>line {formatCount(read.data.line)}</span>}
          {text && <wa-copy-button value={text} copy-label="Copy"></wa-copy-button>}
        </span>
      </header>
      <p className="pane-note">{note.replace("dump", word)}</p>
      {read.isPending ? (
        <div className="pane-state">
          <Busy>Reading its text…</Busy>
        </div>
      ) : read.error ? (
        <div className="pane-state">
          <ErrorCallout
            title={`${name} could not be read`}
            error={read.error}
            onRetry={() => void read.refetch()}
            retrying={read.isFetching}
          />
        </div>
      ) : (
        <div className="pane-scroll">
          {text ? (
            <SqlText text={text} label={`Definition of ${name}`} dialect={dump?.dialect} />
          ) : (
            <p className="stage-note">The {word} holds no text for it.</p>
          )}
        </div>
      )}
    </div>
  );
}
