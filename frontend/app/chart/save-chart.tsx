import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import { faFloppyDisk } from "@fortawesome/sharp-solid-svg-icons/faFloppyDisk";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";

import { isAcross } from "~/across/model";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { chartClient } from "~/lib/api";
import { chartsQuery, refreshCharts } from "~/lib/charts";
import { can } from "~/lib/engine";
import { useWorkspace } from "~/workspace/context";
import { usePlace } from "~/workspace/place";
import { tabHref } from "~/workspace/store";
import { own, typed } from "~/lib/events";
import { specInit, type Spec } from "./spec";

/**
 * SaveChart keeps a result's chart: its statement and its spec, under a title, in the config file or the folder.
 * blocked is why this result's chart cannot be kept.
 */
export function SaveChart({ sql, spec, blocked }: { sql: string; spec: Spec; blocked?: string }) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const [open, setOpen] = useState(false);
  const [title, setTitle] = useState("");
  const [saving, setSaving] = useState(false);
  const listed = useQuery({ ...chartsQuery, enabled: open }).data?.charts ?? [];
  const placing = usePlace(
    "charts",
    title,
    listed.map((c) => c.id),
    saving,
  );
  const save = useMutation({
    onMutate: () => setSaving(true),
    onSettled: () => setSaving(false),
    mutationFn: async () =>
      chartClient.createChart({
        place: await placing.place(),
        chart: {
          title: title.trim(),
          connection: connection.savedName,
          sql,
          spec: specInit(spec),
          saved: true,
        },
      }),
    onSuccess: async ({ chart }) => {
      setOpen(false);
      await refreshCharts();
      if (chart) {
        notify(`Saved ${chart.title}`);
        await navigate(tabHref(connection.id, store.openChart(chart.id, chart.title)));
      }
    },
  });
  const submit = () => {
    if (title.trim() !== "" && !placing.refused && !save.isPending) {
      save.mutate();
    }
  };
  if (connection.savedName === "") {
    return (
      <span className="chart-save-note text-quiet">
        {isAcross(connection)
          ? "A saved chart asks one connection, so one across connections is drawn and exported, not kept."
          : "A chart is kept with a saved connection. This one was opened without saving it."}
      </span>
    );
  }
  if (blocked) {
    return <span className="chart-save-note text-quiet">{blocked}</span>;
  }
  return (
    <>
      <wa-button
        size="s"
        appearance="outlined"
        onClick={() => {
          save.reset();
          setTitle(`${spec.y.join(", ")} by ${spec.x}`);
          setOpen(true);
        }}
      >
        <span slot="start">
          <FontAwesomeIcon icon={faFloppyDisk} />
        </span>
        Save chart
      </wa-button>
      <wa-dialog
        label="Save chart"
        open={open}
        light-dismiss
        onwa-after-hide={own(() => setOpen(false))}
      >
        <form
          className="wa-stack wa-gap-m"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          <wa-input label="Title" value={title} onInput={(e) => setTitle(typed(e))}>
            <span slot="hint">
              {placing.hint ?? (
                <>
                  Saved with its statement in dbSelect's config file, under {connection.savedName}.
                </>
              )}{" "}
              <span className="folder-note">
                It is run again
                {can(connection, Capability.AI_READ_ONLY) ? ", read-only," : ", as written,"} each
                time the chart is opened.
              </span>
            </span>
          </wa-input>
          {placing.fields}
          {save.error && <ErrorCallout title="The chart was not saved" error={save.error} />}
        </form>
        <wa-button slot="footer" appearance="plain" onClick={() => setOpen(false)}>
          Cancel
        </wa-button>
        <wa-button
          slot="footer"
          variant="brand"
          disabled={title.trim() === "" || placing.refused}
          loading={save.isPending}
          onClick={submit}
        >
          Save
        </wa-button>
      </wa-dialog>
    </>
  );
}
