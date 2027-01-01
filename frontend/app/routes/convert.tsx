import { faRightLongToLine } from "@fortawesome/sharp-solid-svg-icons/faRightLongToLine";
import { useQuery } from "@tanstack/react-query";
import { useEffect, useMemo } from "react";
import { useLocation, useNavigate } from "react-router";

import type { Picked } from "~/compare/sides";
import { EmptyState } from "~/components/feedback";
import { convertsFrom, convertsInto } from "~/convert/source";
import { forgetConversion } from "~/convert/store";
import { ConvertView } from "~/convert/view";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { lacks } from "~/lib/engine";
import { catalogQuery, label, rememberConnection, useSession } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import {
  conversionOf,
  convertHref,
  tabShown,
  type Conversion,
  type WorkspaceStore,
} from "~/workspace/store";

/** openLabel is the name an open conversion's tab already has for its source, for one whose connection has closed. */
function openLabel(
  store: WorkspaceStore,
  connectionId: string,
  location: { pathname: string; search: string },
) {
  const tab = store.snapshot().find((t) => tabShown(connectionId, t, location));
  return tab?.kind === "convert" ? tab.sourceLabel : "";
}

/**
 * ConvertTab converts a schema's tables into another database. It is a tab of its target's workspace, since that
 * is the database written: picking another connection as the target, or swapping the two, moves it there.
 */
export default function ConvertTab() {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const location = useLocation();
  const asked = useMemo(() => conversionOf(location.search), [location.search]);
  const sources = (useSession().data?.connections ?? [connection]).filter(convertsFrom);
  const catalog = useQuery(catalogQuery(connection.id, false));
  const fallback =
    connection.defaultSchema || catalog.data?.schemas.find((s) => !s.system)?.name || "";

  // The workspace's own connection as a source has no name, so one conversion has one address.
  const conversion = useMemo<Conversion>(
    () => ({
      ...asked,
      source: asked.source === connection.id ? "" : asked.source,
      targetSchema: asked.targetSchema || fallback,
    }),
    [asked, connection.id, fallback],
  );
  const href = convertHref(connection.id, conversion);
  const stale =
    asked.source !== conversion.source || asked.targetSchema !== conversion.targetSchema;
  useEffect(() => {
    if (stale) {
      void navigate(href, { replace: true, state: location.state });
    }
  }, [stale, href, navigate, location.state]);

  const source =
    conversion.source === "" ? connection : sources.find((c) => c.id === conversion.source);
  const sourceLabel =
    conversion.source === ""
      ? ""
      : source
        ? label(source)
        : openLabel(store, connection.id, location);
  const settled = conversion.targetSchema !== "" || !catalog.isPending;
  useEffect(() => {
    if (settled) {
      store.openConvert(conversion, sourceLabel);
    }
  }, [store, conversion, sourceLabel, settled]);

  /** pick opens the conversion of other schemas in this one's place, in the workspace of whichever is its target. */
  const pick = (next: Picked) => {
    const to: Conversion = {
      source: next.source === next.target ? "" : next.source,
      sourceSchema: next.sourceSchema,
      targetSchema: next.targetSchema,
    };
    const shown = store.snapshot().find((t) => tabShown(connection.id, t, location));
    if (shown) {
      forgetConversion(connection.id, shown.id);
    }
    if (next.target === connection.id) {
      const peer = sources.find((c) => c.id === to.source);
      store.openConvert(to, peer ? label(peer) : "", shown?.id);
      void navigate(convertHref(connection.id, to), { replace: true });
      return;
    }
    if (shown) {
      store.close(shown.id);
    }
    rememberConnection(next.target);
    void navigate(convertHref(next.target, to), { viewTransition: true });
  };

  const why = lacks(connection, Capability.CONVERT);
  if (why !== "" || connection.readOnly) {
    return (
      <div className="tab-pane">
        <div className="pane-state">
          <EmptyState icon={faRightLongToLine} title="Nothing is converted into this connection">
            {why || "This session is read-only, so nothing is converted into it."}
          </EmptyState>
        </div>
      </div>
    );
  }
  const only = (location.state as { tables?: string[] } | null)?.tables;
  return (
    <ConvertView
      key={href}
      conversion={conversion}
      source={source}
      peers={sources.filter(convertsInto)}
      sources={sources}
      targetSchemas={catalog.data?.schemas.map((s) => s.name)}
      only={only}
      onPick={pick}
    />
  );
}
