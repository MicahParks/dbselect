import { useQuery } from "@tanstack/react-query";

import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { toolField } from "~/settings/fields";
import { SettingsForm, type Section } from "~/settings/form";
import { toolsQuery } from "~/lib/tools";

const sections: Section[] = [
  {
    title: "Rows",
    fields: [
      {
        kind: "number",
        key: "defaultPageSize",
        label: "Rows per page",
        hint: "How many rows a table shows at a time.",
      },
      {
        kind: "number",
        key: "maxPageSize",
        label: "Largest page",
        hint: "The most rows one page may hold.",
      },
      {
        kind: "number",
        key: "maxQueryRows",
        label: "Rows kept from a query",
        hint: "The most rows the editor reads and keeps from one result. A statement that only reads stops there, and so does any an AI client runs.",
      },
      {
        kind: "number",
        key: "exactCountThreshold",
        label: "Exact count threshold",
        hint: "A table estimated below this many rows is counted exactly; above it, the estimate is shown.",
      },
    ],
  },
  {
    title: "Connections and timeouts",
    fields: [
      {
        kind: "number",
        key: "poolSize",
        label: "Connections per database",
        hint: "The most server connections one open database holds for browsing and edits, for databases opened from now on. Each query tab that has run holds one more.",
      },
      {
        kind: "duration",
        key: "connectTimeout",
        label: "Connect timeout",
        hint: "How long opening a database may take.",
      },
      {
        kind: "duration",
        key: "queryTimeout",
        label: "Request timeout",
        hint: "Bounds catalog, browse, and edit requests, and each call an AI client makes. A query in the editor runs until it is cancelled.",
      },
      {
        kind: "duration",
        key: "transactionIdleTimeout",
        label: "Idle transaction timeout",
        hint: "A query tab's open transaction with no run, commit, or rollback for this long is rolled back, so it holds no locks for a tab left alone.",
      },
    ],
  },
  {
    title: "SQL editor",
    fields: [
      {
        kind: "switch",
        key: "completeSnippets",
        label: "Snippets",
        hint: "A few letters become a query. Yours are on the Snippets page.",
      },
      {
        kind: "switch",
        key: "completeStar",
        label: "Expand * to columns",
        hint: "Offered when the cursor is after a * whose tables are known.",
      },
      {
        kind: "switch",
        key: "completeJoins",
        label: "Joins from foreign keys",
        hint: "After JOIN, offers the tables a foreign key leads to, with ON written.",
      },
      {
        kind: "switch",
        key: "confirmNoWhere",
        label: "Ask before an UPDATE or DELETE with no WHERE",
        hint: "Asked on every connection, with or without Confirm writes.",
      },
    ],
  },
  {
    title: "Advanced timeouts",
    fold: true,
    fields: [
      {
        kind: "duration",
        key: "sessionIdleTimeout",
        label: "Idle timeout",
        hint: "When the window makes no request for this long, the databases it had open are closed.",
      },
      {
        kind: "duration",
        key: "sessionSweepInterval",
        label: "Session sweep interval",
        hint: "How often idle sessions are looked for and closed. Waits for a restart.",
        startOnly: true,
      },
      {
        kind: "duration",
        key: "shutdownTimeout",
        label: "Shutdown timeout",
        hint: "How long dbSelect waits for requests to finish when it stops.",
      },
    ],
  },
];

/**
 * useToolsSection is the fold that lists every database tool a dump or a restore runs: what the search found of
 * each, and a path to use in its place.
 */
function useToolsSection(): Section {
  const tools = useQuery(toolsQuery(""));
  const fields = (tools.data?.tools ?? []).map(toolField);
  const found = fields.filter((field) => field.tool.problem === "").length;
  return {
    title: "Database tools",
    id: "database-tools",
    fold: true,
    fields,
    summary: tools.data && (
      <span className={found > 0 ? "chip" : "chip chip-quiet"}>
        {found} of {fields.length} found
      </span>
    ),
    note: (
      <div className="settings-fold-note">
        <p className="text-quiet form-note">
          Dump and restore run each database's own tools, which dbSelect looks for on your PATH and
          where each is usually installed. A path here is used in place of the search.{" "}
          <a href="/docs/dump-and-restore" target="_blank" rel="noreferrer">
            Dump and restore in the docs
          </a>
        </p>
        {tools.isPending ? (
          <Busy>Looking for the tools…</Busy>
        ) : (
          tools.error && (
            <ErrorCallout
              title="The tools could not be looked for"
              error={tools.error}
              onRetry={() => void tools.refetch()}
              retrying={tools.isFetching}
            />
          )
        )}
      </div>
    ),
  };
}

export default function SettingsGeneral() {
  const tools = useToolsSection();
  return (
    <SettingsForm
      title="General"
      lead="Limits, timeouts, and the SQL editor's help, in effect as soon as they are saved. A duration is written as 30s, 5m, or 1h30m."
      sections={[...sections, tools]}
    />
  );
}
