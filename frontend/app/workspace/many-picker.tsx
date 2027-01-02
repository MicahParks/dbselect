import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import type WaInput from "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faLayerGroup } from "@fortawesome/sharp-solid-svg-icons/faLayerGroup";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useId, useState } from "react";

import { AcrossPointer } from "~/across/pointer";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { FilterField } from "~/components/filter-field";
import { TabPanel, Tabs } from "~/components/tabs";
import {
  Capability,
  Engine,
  PasswordStore,
  type SavedConnection,
} from "~/gen/dbselect/v1/connection_pb";
import { client } from "~/lib/api";
import { useFocusOnMount } from "~/lib/autofocus";
import { oneKind } from "~/lib/database-lists";
import { can, engineName } from "~/lib/engine";
import { own } from "~/lib/events";
import { markOf } from "~/lib/mark";
import { label, useSavedConnections } from "~/lib/session";
import { countOf, formatCount } from "~/lib/text";
import { useWorkspace } from "./context";
import { isOwn, keyOf, onMany, OWN } from "./many";
import { useLists } from "./many-lists";
import type { DatabaseRef } from "./store";

interface Chip {
  text: string;
  tone?: "warning" | "quiet";
}

/** Choice is one database the picker offers. */
interface Choice {
  ref: DatabaseRef;
  name: string;
  /** note is the connection's database, or its file. */
  note: string;
  color: string;
  chips: Chip[];
  /** gone is one that was picked and is no longer there to pick. */
  gone?: boolean;
}

function databaseOf({ source }: SavedConnection): string {
  if (source.case !== "fields") {
    return "";
  }
  const { target } = source.value;
  switch (target.case) {
    case "file":
      return target.value;
    case "server":
      return target.value.database;
    default:
      return "";
  }
}

function savedChips(c: SavedConnection): Chip[] {
  return [
    ...(c.readOnly ? [{ text: "read-only", tone: "warning" as const }] : []),
    ...(c.confirmWrites ? [{ text: "confirm writes" }] : []),
    ...(c.ssh ? [{ text: "SSH" }] : []),
    ...([PasswordStore.KEYRING, PasswordStore.COMMAND].includes(c.passwordStore)
      ? [{ text: "asks for a password", tone: "quiet" as const }]
      : []),
  ];
}

/** ManyPicker is what Run runs on: saved connections of the tab's engine, and the databases of its server. */
export function ManyPicker({
  on,
  onUse,
  onClose,
}: {
  on: DatabaseRef[] | undefined;
  /** onUse sets the databases, or undefined for the tab's own alone. */
  onUse: (on: DatabaseRef[] | undefined) => void;
  onClose: () => void;
}) {
  const { connection } = useWorkspace();
  const base = useId();
  const field = useFocusOnMount<WaInput>();
  const saved = useSavedConnections();
  const [tab, setTab] = useState<"connections" | "databases">("connections");
  const [needle, setNeedle] = useState("");
  // A map keeps the order the databases were picked in, which is the order of their rows.
  const [picked, setPicked] = useState(
    () => new Map((on ?? [OWN]).map((ref): [string, DatabaseRef] => [keyOf(ref), ref])),
  );
  const engine = engineName(connection.engine);
  const server = connection.host || label(connection);
  const lists =
    oneKind(connection.engine, Engine.MYSQL) || can(connection, Capability.OTHER_DATABASES);
  const databases = useQuery({
    queryKey: ["databases", connection.id],
    queryFn: () => client.listDatabases({ connectionId: connection.id }),
    enabled: lists,
    staleTime: 60_000,
  });

  const itself: Choice = {
    ref: OWN,
    name: label(connection),
    note: connection.file || connection.database,
    color: connection.color,
    chips: [
      { text: "this tab", tone: "quiet" },
      ...(connection.readOnly ? [{ text: "read-only", tone: "warning" as const }] : []),
      ...(connection.confirmWrites ? [{ text: "confirm writes" }] : []),
      ...(connection.sshHost ? [{ text: "SSH" }] : []),
    ],
  };
  const entries = saved.data?.connections;
  const known = new Map(entries?.map((c) => [c.name, c]));
  const refs = [...picked.values()];
  const connections: Choice[] = [
    itself,
    ...(entries ?? [])
      .filter((c) => oneKind(c.engine, connection.engine) && c.name !== connection.savedName)
      .map((c) => ({
        ref: { connection: c.name, database: "" },
        name: c.name,
        note: databaseOf(c),
        color: c.color,
        chips: savedChips(c),
      })),
    ...refs.flatMap((ref): Choice[] => {
      const c = known.get(ref.connection);
      const gone = entries !== undefined && !(c && oneKind(c.engine, connection.engine));
      if (ref.connection === "" || (!gone && ref.database === "")) {
        return [];
      }
      return [
        {
          ref,
          name: ref.database === "" ? ref.connection : `${ref.database} @ ${ref.connection}`,
          note: "",
          color: c?.color ?? "",
          chips: gone
            ? [{ text: c ? "another kind of database" : "no longer saved", tone: "warning" }]
            : c
              ? savedChips(c)
              : [],
          gone,
        },
      ];
    }),
  ];
  const listed = databases.data?.databases.filter((d) => d.allowConnections);
  const others: Choice[] = [
    ...(listed ?? [])
      .filter((d) => !d.current)
      .map((d) => ({
        ref: { connection: "", database: d.name },
        name: d.name,
        note: "",
        color: connection.color,
        chips: [],
      })),
    ...refs
      .filter(
        (r) =>
          r.connection === "" && !isOwn(r) && listed && !listed.some((d) => d.name === r.database),
      )
      .map((ref) => ({
        ref,
        name: ref.database,
        note: "",
        color: connection.color,
        chips: [{ text: "no longer there", tone: "warning" as const }],
        gone: true,
      })),
  ];

  const words = needle.trim().toLowerCase();
  const matching = (choices: Choice[]) =>
    choices.filter((c) => `${c.name}\n${c.note}`.toLowerCase().includes(words));
  const shown = matching(tab === "connections" ? connections : others);
  const total = new Set([...connections, ...others].map((c) => keyOf(c.ref))).size;
  const check = (choices: Choice[], checked: boolean) =>
    setPicked((now) => {
      const next = new Map(now);
      for (const { ref, gone } of choices) {
        if (!checked) {
          next.delete(keyOf(ref));
        } else if (!gone && !next.has(keyOf(ref))) {
          next.set(keyOf(ref), ref);
        }
      }
      return next;
    });
  const { bar, confirm } = useLists(refs, entries, (next) =>
    setPicked(new Map(next.map((ref) => [keyOf(ref), ref]))),
  );
  const use = onMany(refs);
  const why =
    picked.size === 0 ? "Check a database." : use ? "" : "Check another database than this tab's.";

  const list = (choices: Choice[], none: string) =>
    choices.length === 0 ? (
      <p className="stage-note text-quiet">
        {words !== "" ? `Nothing matches “${needle.trim()}”.` : none}
      </p>
    ) : (
      <ul className="many-choices">
        {choices.map((choice) => (
          <li key={keyOf(choice.ref)} className="many-choice">
            <wa-checkbox
              checked={picked.has(keyOf(choice.ref))}
              onInput={(e) => check([{ ...choice, gone: false }], (e.target as WaCheckbox).checked)}
            >
              <span className="many-choice-text">
                <span className="mark-swatch" {...markOf(choice.color)} aria-hidden="true"></span>
                <span className="many-choice-name">{choice.name}</span>
                {choice.note && <span className="mono text-quiet truncate">{choice.note}</span>}
                <span className="many-choice-chips">
                  {choice.chips.map(({ text, tone }) => (
                    <span key={text} className={tone ? `chip chip-${tone}` : "chip"}>
                      {text}
                    </span>
                  ))}
                </span>
              </span>
            </wa-checkbox>
          </li>
        ))}
      </ul>
    );

  return (
    <>
      <wa-dialog
        className="tool-dialog many-picker"
        label="Run on"
        open
        light-dismiss
        onwa-after-hide={own(onClose)}
      >
        <div className="tool-form">
          {bar}
          <Tabs
            label="What to pick from"
            base={base}
            active={tab}
            onChange={setTab}
            tabs={[
              { name: "connections", label: "Connections" },
              ...(lists ? [{ name: "databases" as const, label: `Databases of ${server}` }] : []),
            ]}
          />
          <div className="many-picker-bar">
            <FilterField
              ref={field}
              label="Filter the databases"
              placeholder="Filter the databases…"
              value={needle}
              onChange={setNeedle}
            />
            <wa-button size="s" appearance="plain" onClick={() => check(shown, true)}>
              Check all
            </wa-button>
            <wa-button size="s" appearance="plain" onClick={() => check(shown, false)}>
              Check none
            </wa-button>
            <span role="status" className="text-quiet">
              {formatCount(picked.size)} of {formatCount(total)} checked
            </span>
          </div>
          <TabPanel
            base={base}
            name="connections"
            active={tab === "connections"}
            className="many-picker-list"
          >
            {saved.error && (
              <ErrorCallout
                title="The saved connections could not be listed"
                error={saved.error}
                onRetry={() => void saved.refetch()}
                retrying={saved.isFetching}
              />
            )}
            {list(matching(connections), "")}
            {entries && connections.length === 1 && words === "" && (
              <p className="stage-note text-quiet">No other {engine} connection is saved.</p>
            )}
          </TabPanel>
          {lists && (
            <TabPanel
              base={base}
              name="databases"
              active={tab === "databases"}
              className="many-picker-list"
            >
              {databases.isPending ? (
                <Busy>Listing the databases of {server}…</Busy>
              ) : databases.error ? (
                <ErrorCallout
                  title="The databases could not be listed"
                  error={databases.error}
                  onRetry={() => void databases.refetch()}
                  retrying={databases.isFetching}
                />
              ) : (
                list(matching(others), `${server} lists no other database this login can open.`)
              )}
            </TabPanel>
          )}
          <p className="form-note text-quiet">
            Each database answers alone: ORDER BY and LIMIT hold in each, never over all. The run
            opens connections of its own, so this tab's transaction and SET are not part of it.
          </p>
          <AcrossPointer />
          {!can(connection, Capability.AI_READ_ONLY) && (
            <wa-callout variant="warning">
              <span slot="icon">
                <FontAwesomeIcon icon={faTriangleExclamation} />
              </span>
              {engine} cannot hold a statement to reading, so dbSelect judges it by its words. A
              SELECT that calls a function that writes would run on every database checked. Only a
              login that cannot write is a guard.
            </wa-callout>
          )}
        </div>
        {why !== "" && (
          <span slot="footer" className="tool-why">
            {why}
          </span>
        )}
        <wa-button slot="footer" appearance="plain" onClick={onClose}>
          Cancel
        </wa-button>
        {on && (
          <wa-button slot="footer" appearance="outlined" onClick={() => onUse(undefined)}>
            Run on this database only
          </wa-button>
        )}
        <wa-button slot="footer" variant="brand" disabled={!use} onClick={() => onUse(use)}>
          <span slot="start">
            <FontAwesomeIcon icon={faLayerGroup} />
          </span>
          Use {countOf(picked.size, "database")}
        </wa-button>
      </wa-dialog>
      {confirm}
    </>
  );
}
