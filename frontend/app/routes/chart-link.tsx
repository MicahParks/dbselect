import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faPen } from "@fortawesome/sharp-solid-svg-icons/faPen";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { redirect, useNavigate, useRevalidator } from "react-router";

import { ErrorCallout } from "~/components/error-callout";
import { Screen } from "~/components/screen";
import { chartClient, client } from "~/lib/api";
import { fetchSession, refreshSession, rememberConnection } from "~/lib/session";
import { chartHref } from "~/workspace/store";
import type { Route } from "./+types/chart-link";

/**
 * A chart's link: it finds the chart, opens the chart's saved connection if this window has not, and goes to the
 * chart's tab there. What it could not do, finding the chart or opening its connection, is what its screen says.
 */
export async function clientLoader({ params }: Route.ClientLoaderArgs) {
  const session = await fetchSession();
  let target: string;
  let name = "";
  try {
    const { chart } = await chartClient.getChart({ id: params.chartId });
    // A file's chart is for every connection of its kind: one that is open, else the first.
    const names = chart?.file ? chart.file.connections : [chart?.connection ?? ""];
    let connection = session.connections.find(
      (c) => c.savedName !== "" && names.includes(c.savedName),
    );
    name = connection?.savedName ?? names[0] ?? "";
    if (name === "") {
      throw new Error("No saved connection here is of the kind the chart's file is for.");
    }
    if (!connection) {
      const opened = await client.connect({ source: { case: "savedName", value: name } });
      await refreshSession();
      connection = opened.connection;
    }
    if (!connection) {
      throw new Error("the connection did not open");
    }
    rememberConnection(connection.id);
    target = chartHref(connection.id, params.chartId);
  } catch (error) {
    return { error, connection: name };
  }
  throw redirect(target);
}

export default function ChartLink({ loaderData }: Route.ComponentProps) {
  const navigate = useNavigate();
  const revalidator = useRevalidator();
  const { error, connection } = loaderData;
  return (
    <Screen>
      <div className="page-head">
        <div className="page-head-text">
          <p className="eyebrow">A chart's link</p>
          <h1>The chart could not be opened</h1>
        </div>
      </div>
      <ErrorCallout
        title={
          connection === ""
            ? "The chart was not found"
            : `Its connection, ${connection}, did not open`
        }
        error={error}
        onRetry={() => void revalidator.revalidate()}
        retrying={revalidator.state === "loading"}
      >
        {connection !== "" && (
          <wa-button
            size="s"
            appearance="plain"
            onClick={() =>
              void navigate(`/connect/edit/${encodeURIComponent(connection)}`, {
                viewTransition: true,
              })
            }
          >
            <span slot="start">
              <FontAwesomeIcon icon={faPen} />
            </span>
            Edit the connection
          </wa-button>
        )}
      </ErrorCallout>
      <p className="text-quiet form-note">
        {connection === ""
          ? "A chart that was never saved goes when dbSelect stops, and a deleted one is gone for good."
          : "A chart runs on the saved connection it was made on, so its link opens that connection first."}
      </p>
      <div className="form-actions">
        <wa-button
          variant="brand"
          className="cta"
          onClick={() => void navigate("/connect", { viewTransition: true })}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faPlug} />
          </span>
          All connections
        </wa-button>
      </div>
    </Screen>
  );
}
