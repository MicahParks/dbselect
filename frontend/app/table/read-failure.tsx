import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import type { UseQueryResult } from "@tanstack/react-query";

import { ErrorCallout } from "~/components/error-callout";
import { invalidateCatalog } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";

/**
 * ReadFailure is a tab whose object the database did not describe: what failed, Try again, and Refresh, which reads
 * the catalog again for an object that is gone. gone is what is said when the database answered with nothing.
 */
export function ReadFailure({
  title,
  query,
  gone,
}: {
  title: string;
  query: UseQueryResult;
  gone: string;
}) {
  const { connection } = useWorkspace();
  return (
    <div className="pane-scroll">
      <ErrorCallout
        title={title}
        error={query.error ?? new Error(gone)}
        onRetry={() => void query.refetch()}
        retrying={query.isRefetching}
      >
        <wa-button
          size="s"
          appearance="plain"
          onClick={() => void invalidateCatalog(connection.id)}
        >
          Refresh
        </wa-button>
      </ErrorCallout>
    </div>
  );
}
