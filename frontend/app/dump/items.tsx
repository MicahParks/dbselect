import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { type Dump, DumpItemKind } from "~/gen/dbselect/v1/dump_pb";
import { client } from "~/lib/api";
import { own } from "~/lib/events";
import { countOf, formatCount } from "~/lib/text";
import { SqlText } from "~/table/sql-text";
import { useWorkspace } from "~/workspace/context";
import { foundSoFar } from "./model";

interface Words {
  one: string;
  many?: string;
  /** why is what became of them, after their count. */
  why: string;
}

const passedOver: Partial<Record<DumpItemKind, Words>> = {
  [DumpItemKind.CLIENT_COMMAND]: { one: "client command", why: "never run" },
  [DumpItemKind.SETTING]: { one: "setting", why: "a server's, not a file's" },
  [DumpItemKind.GRANT]: { one: "grant or owner", many: "grants and owners", why: "not applied" },
  [DumpItemKind.COMMENT]: { one: "comment", why: "read, and no row" },
  [DumpItemKind.NO_ROWS]: {
    one: "table with structure and no rows",
    many: "tables with structure and no rows",
    why: "the dump was made without them",
  },
  [DumpItemKind.GENERATED]: { one: "generated column", why: "a dump holds no such values" },
  [DumpItemKind.LARGE_OBJECT]: { one: "large object", why: "not shown" },
  [DumpItemKind.SECRET]: {
    one: "secret hidden",
    many: "secrets hidden",
    why: "•••• hidden stands in its place wherever its text is shown",
  },
  [DumpItemKind.DEFINITION]: {
    one: "other definition",
    why: "an extension, a type, a policy: not made here",
  },
};

const notUnderstood: Partial<Record<DumpItemKind, string>> = {
  [DumpItemKind.STATEMENT]: "Statements dbSelect does not read",
  [DumpItemKind.TYPE]: "Types read as text",
  [DumpItemKind.BLOCK]: "Blocks of a kind this dbSelect does not know",
  [DumpItemKind.ROW]: "Rows that do not fit their table",
  [DumpItemKind.NAME]: "Tables under another name here",
};

/** PassedOver is what was understood of a dump and left out on purpose: a line a kind, each a fold onto its items. */
export function PassedOver({ dump }: { dump: Dump }) {
  return (
    <div className="dump-folds">
      {dump.passedOver
        .filter((c) => c.count > 0n)
        .map(({ kind, count }) => (
          <PassedKind key={kind} dump={dump} kind={kind} count={count} />
        ))}
    </div>
  );
}

function PassedKind({ dump, kind, count }: { dump: Dump; kind: DumpItemKind; count: bigint }) {
  const [opened, setOpened] = useState(false);
  const words = passedOver[kind] ?? { one: "other item", why: "passed over" };
  const one =
    kind === DumpItemKind.CLIENT_COMMAND && dump.dialect === "PostgreSQL"
      ? "psql command"
      : words.one;
  return (
    <wa-details appearance="plain" className="dump-fold" onwa-show={own(() => setOpened(true))}>
      <span slot="summary">
        <strong>{countOf(Number(count), one, words.many)}</strong>: {words.why}
      </span>
      {opened && (
        <Items dump={dump} kind={kind} count={count}>
          {(item, label) =>
            item.text === "" ? null : (
              <SqlText text={item.text} label={label} dialect={dump.dialect} />
            )
          }
        </Items>
      )}
    </wa-details>
  );
}

/** NotUnderstood is what of a dump was not read, by its kind, each item as the file has it. */
export function NotUnderstood({ dump }: { dump: Dump }) {
  return dump.notUnderstood
    .filter((c) => c.count > 0n)
    .map(({ kind, count }) => (
      <section key={kind} className="wa-stack wa-gap-s">
        <header className="section-head">
          <h3 className="dump-kind">{notUnderstood[kind] ?? "Other parts"}</h3>
          <span className="chip chip-warning">{foundSoFar(dump, count)}</span>
        </header>
        <Items
          dump={dump}
          kind={kind}
          count={count}
          said={
            kind === DumpItemKind.STATEMENT
              ? "passed over. What follows it was read."
              : kind === DumpItemKind.TYPE
                ? "its values are shown as the dump writes them."
                : ""
          }
        >
          {(item, label) =>
            item.text === "" ? null : (
              <pre className="problem-text" tabIndex={0} aria-label={label}>
                {item.text}
              </pre>
            )
          }
        </Items>
      </section>
    ));
}

interface Item {
  text: string;
}

function Items({
  dump,
  kind,
  count,
  said = "",
  children,
}: {
  dump: Dump;
  kind: DumpItemKind;
  count: bigint;
  /** said follows each item's title or line. */
  said?: string;
  children: (item: Item, label: string) => ReactNode;
}) {
  const { connection } = useWorkspace();
  const list = useQuery({
    queryKey: ["dumpItems", connection.id, kind, String(count)],
    queryFn: () => client.listDumpItems({ connectionId: connection.id, kind }),
    enabled: dump.changed === "",
    placeholderData: (before) => before,
  });
  if (list.error) {
    return (
      <ErrorCallout
        title="These could not be listed"
        error={list.error}
        onRetry={() => void list.refetch()}
        retrying={list.isFetching}
      />
    );
  }
  if (!list.data) {
    return <Busy>Listing them…</Busy>;
  }
  const { items } = list.data;
  return (
    <>
      <ul className="problems">
        {items.map((item, i) => {
          const line = item.line > 0n ? `Line ${formatCount(item.line)}` : "";
          const lead = item.title || line || `Item ${formatCount(i + 1)}`;
          return (
            <li key={`${item.line}-${i}`} className="problem">
              <span className="problem-what">
                <strong>{lead}</strong>
                {said !== "" && `: ${said}`}
                {item.title !== "" && line !== "" && <span className="text-quiet"> {line}</span>}
              </span>
              {children(item, `${lead} as written`)}
              {item.truncated && (
                <span className="text-quiet problem-cut">
                  Cut at {formatCount(item.text.length)} characters.
                </span>
              )}
            </li>
          );
        })}
      </ul>
      {count > BigInt(items.length) && (
        <p className="stage-note">and {formatCount(count - BigInt(items.length))} more</p>
      )}
    </>
  );
}
