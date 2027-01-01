import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faArrowRight } from "@fortawesome/sharp-solid-svg-icons/faArrowRight";
import { faFolderOpen } from "@fortawesome/sharp-solid-svg-icons/faFolderOpen";
import { faFileImport } from "@fortawesome/sharp-solid-svg-icons/faFileImport";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faPlus } from "@fortawesome/sharp-solid-svg-icons/faPlus";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { Link, redirect, useNavigate, useRevalidator } from "react-router";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { Screen } from "~/components/screen";
import { notify } from "~/components/toast";
import { PasswordDialog } from "~/connect/password-dialog";
import { FILTER_FROM, SavedCard, type SavedAction, describe } from "~/connect/saved-card";
import { fileMark } from "~/backup/words";
import { DUMP_MARK } from "~/dump/model";
import { isDump } from "~/files/model";
import { openFiles, sayUnopened } from "~/files/open";
import { connect as connectFiles } from "~/files/unlock";
import { Capability, ExternalTool, type SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { configClient } from "~/lib/api";
import { acrossIcon, useAcrossCommand } from "~/across/commands";
import { ACROSS } from "~/across/model";
import { chartsQuery } from "~/lib/charts";
import { dashboardsQuery } from "~/lib/dashboards";
import { engineMark, engineName, supports } from "~/lib/engine";
import { typed } from "~/lib/events";
import { savedQueriesQuery } from "~/lib/saved-queries";
import { fetchEngines, fetchSavedConnections, fetchSession, label, useOpened } from "~/lib/session";
import { countOf, listOf } from "~/lib/text";
import type { Route } from "./+types/connect";

export async function clientLoader() {
  const session = await fetchSession();
  const [{ connections }, { engines }] = await Promise.all([
    fetchSavedConnections(),
    fetchEngines(),
  ]);
  if (connections.length === 0) {
    throw redirect("/connect/new");
  }
  // The engines that cannot hold a session read-only, whose saved connections do not offer one.
  const unlockable = engines
    .filter((t) => !supports(t, Capability.READ_ONLY_SESSION))
    .map((t) => t.engine);
  return { saved: connections, open: session.connections, unlockable };
}

export default function Connect({ loaderData }: Route.ComponentProps) {
  const { saved, open, unlockable } = loaderData;
  const navigate = useNavigate();
  const revalidator = useRevalidator();
  const opened = useOpened();
  const [deleting, setDeleting] = useState<string | null>(null);
  const [filter, setFilter] = useState("");

  // A connect can be given up on: its request is ended, which ends the server's attempt with it.
  const attempt = useRef<AbortController | null>(null);
  const connect = useMutation({
    mutationFn: ({ name, readOnly }: { name: string; readOnly: boolean }) => {
      attempt.current = new AbortController();
      return connectFiles(
        { source: { case: "savedName", value: name }, readOnly },
        { signal: attempt.current.signal },
      );
    },
    onSuccess: async (response) => {
      await opened(response.connection);
      sayUnopened(response.unopenedFiles);
    },
  });
  // An imported connection is asked for its password before it is first opened.
  const [asking, setAsking] = useState<{ connection: SavedConnection; readOnly: boolean }>();
  const start = (name: string, readOnly: boolean) => {
    const imported = saved.find(
      (c) => c.name === name && c.importedFrom !== ExternalTool.UNSPECIFIED,
    );
    if (imported) {
      connect.reset();
      setAsking({ connection: imported, readOnly });
    } else {
      connect.mutate({ name, readOnly });
    }
  };
  const cancel = () => {
    attempt.current?.abort();
    connect.reset();
  };
  const remove = useMutation({
    mutationFn: (name: string) => configClient.deleteSavedConnection({ name }),
    onSuccess: async (_, name) => {
      setDeleting(null);
      notify(`Deleted ${name}`);
      await revalidator.revalidate();
    },
  });

  const readOnlyReason = (c: SavedConnection) =>
    unlockable.includes(c.engine)
      ? `${engineName(c.engine)} cannot hold a session read-only`
      : c.pooler
        ? "a connection pooler holds no session"
        : "";
  const act = (name: string, action: SavedAction) => {
    if (action === "read-only") {
      start(name, true);
    } else if (action === "edit") {
      void navigate(`/connect/edit/${encodeURIComponent(name)}`, { viewTransition: true });
    } else if (action === "duplicate") {
      void navigate(`/connect/new?from=${encodeURIComponent(name)}`, { viewTransition: true });
    } else {
      remove.reset();
      setDeleting(name);
    }
  };

  const toImport = () => void navigate("/connect/import", { viewTransition: true });
  const openAcross = useAcrossCommand("Connect to");
  useCommands((): Command[] => [
    ...saved.map((c) => ({
      id: `connect:${c.name}`,
      group: "Connect to",
      label: c.name,
      detail: engineName(c.engine),
      keywords: describe(c),
      run: () => start(c.name, false),
    })),
    {
      id: "connect-import",
      group: "Connect to",
      label: "Import connections from another tool",
      icon: faFileImport,
      keywords: "Azure Data Studio DBeaver DataGrip TablePlus",
      run: toImport,
    },
  ]);

  const needle = filter.trim().toLowerCase();
  const shown = saved.filter(
    (c) =>
      needle === "" ||
      `${c.name} ${engineName(c.engine)} ${describe(c)}`.toLowerCase().includes(needle),
  );
  const failed =
    connect.isError && !connect.error.message.includes("aborted") ? connect.variables.name : null;

  return (
    <Screen wide>
      <div className="page-head">
        <div className="page-head-text">
          <p className="eyebrow">
            {countOf(saved.length, "saved connection")} in dbSelect's config file
          </p>
          <h1>Connect to a database</h1>
        </div>
        <div className="form-actions page-head-actions">
          {saved.length + open.length > 1 && (
            <wa-button appearance="outlined" onClick={openAcross}>
              <span slot="start">
                <FontAwesomeIcon icon={acrossIcon} />
              </span>
              {ACROSS}
            </wa-button>
          )}
          <wa-button appearance="outlined" onClick={toImport}>
            <span slot="start">
              <FontAwesomeIcon icon={faFileImport} />
            </span>
            Import connections
          </wa-button>
          <wa-button appearance="outlined" onClick={openFiles}>
            <span slot="start">
              <FontAwesomeIcon icon={faFolderOpen} />
            </span>
            Open files
          </wa-button>
          <wa-button
            variant="brand"
            className="cta"
            onClick={() => void navigate("/connect/new", { viewTransition: true })}
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPlus} />
            </span>
            New connection
          </wa-button>
        </div>
      </div>

      {open.length > 0 && (
        <section className="open-now" aria-label="Open now">
          <span className="eyebrow">Open now</span>
          {open.map((c) => (
            <Link key={c.id} to={`/c/${c.id}`} className="open-now-link" viewTransition>
              <span className="engine-mark" aria-hidden="true">
                {isDump(c) ? fileMark(c, DUMP_MARK) : engineMark(c.engine)}
              </span>
              <span className="truncate">{label(c)}</span>
              <FontAwesomeIcon icon={faArrowRight} />
            </Link>
          ))}
        </section>
      )}

      {saved.length >= FILTER_FROM && (
        <wa-input
          className="connection-filter label-hidden"
          label="Filter"
          placeholder="Filter by name, engine, or host…"
          type="search"
          with-clear
          value={filter}
          onInput={(e) => setFilter(typed(e))}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faMagnifyingGlass} />
          </span>
        </wa-input>
      )}

      <div className="connection-grid stagger">
        {shown.map((c) => (
          <SavedCard
            key={c.name}
            connection={c}
            connecting={connect.isPending && connect.variables.name === c.name}
            disabled={connect.isPending}
            error={failed === c.name ? connect.error : undefined}
            readOnlyReason={readOnlyReason(c)}
            onConnect={() => start(c.name, false)}
            onCancel={cancel}
            onAction={(action) => act(c.name, action)}
          />
        ))}
        {needle === "" && (
          <Link to="/connect/new" className="connection-new" viewTransition>
            <FontAwesomeIcon icon={faPlus} />
            <span>New connection</span>
          </Link>
        )}
      </div>
      {shown.length === 0 && (
        <EmptyState
          icon={faMagnifyingGlass}
          title={`No connection matches “${filter.trim()}”`}
          actions={
            <wa-button appearance="outlined" onClick={() => setFilter("")}>
              Clear the filter
            </wa-button>
          }
        />
      )}

      {asking && (
        <PasswordDialog
          key={asking.connection.name}
          connection={asking.connection}
          readOnly={asking.readOnly}
          onOpened={opened}
          onClose={(changed) => {
            setAsking(undefined);
            if (changed) {
              void revalidator.revalidate();
            }
          }}
        />
      )}

      <ConfirmDialog
        open={deleting !== null}
        title="Delete this saved connection?"
        confirmLabel="Delete"
        busy={remove.isPending}
        onConfirm={() => deleting !== null && remove.mutate(deleting)}
        onCancel={() => setDeleting(null)}
      >
        <p style={{ margin: 0 }}>
          <strong>{deleting}</strong> leaves the config file, with its password.{" "}
          <KeptWith name={deleting} />A database it has open stays open.
        </p>
        {remove.error && <ErrorCallout title="It was not deleted" error={remove.error} />}
      </ConfirmDialog>
    </Screen>
  );
}

/**
 * KeptWith names what a saved connection's delete takes with it: its saved queries, dashboards, and charts. It
 * asks for them only while a delete is being confirmed.
 */
function KeptWith({ name }: { name: string | null }) {
  const enabled = name !== null;
  const goes = (all: { connection: string }[] | undefined) =>
    all?.filter((x) => x.connection === name).length ?? 0;
  const queries = goes(useQuery({ ...savedQueriesQuery, enabled }).data?.savedQueries);
  const dashboards = goes(
    useQuery({ ...dashboardsQuery, enabled, refetchInterval: false }).data?.dashboards,
  );
  const charts = goes(useQuery({ ...chartsQuery, enabled, refetchInterval: false }).data?.charts);
  const parts = [
    ...(queries > 0 ? [countOf(queries, "saved query", "saved queries")] : []),
    ...(dashboards > 0 ? [countOf(dashboards, "dashboard")] : []),
    ...(charts > 0 ? [countOf(charts, "chart")] : []),
  ];
  if (parts.length === 0) {
    return null;
  }
  return (
    <>
      Its {listOf(parts)} {queries + dashboards + charts === 1 ? "goes" : "go"} with it.{" "}
    </>
  );
}
