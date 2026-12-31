import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/option/option.js";
import "@awesome.me/webawesome-pro/dist/components/select/select.js";
import type WaCheckbox from "@awesome.me/webawesome-pro/dist/components/checkbox/checkbox.js";
import type WaSelect from "@awesome.me/webawesome-pro/dist/components/select/select.js";
import { faChartColumn } from "@fortawesome/sharp-solid-svg-icons/faChartColumn";
import { faFileCode } from "@fortawesome/sharp-solid-svg-icons/faFileCode";
import { faGrid2 } from "@fortawesome/sharp-solid-svg-icons/faGrid2";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import { type Folder, FolderStatus } from "~/gen/dbselect/v1/folder_pb";
import type { MoveItem } from "~/gen/dbselect/v1/folder_service_pb";
import { folderClient, queryClient } from "~/lib/api";
import { typed } from "~/lib/events";
import { fileName, movePlanQuery, refreshSaved, rememberMoved } from "~/lib/folder";
import { useSavedConnections } from "~/lib/session";
import { countOf } from "~/lib/text";
import { Step } from "./step";

/** iconOf is an item's icon by the folder its file goes in. */
function iconOf(item: MoveItem) {
  return item.path.startsWith("charts/")
    ? faChartColumn
    : item.path.startsWith("dashboards/")
      ? faGrid2
      : faFileCode;
}

function refreshAll() {
  return Promise.all([
    refreshSaved(),
    queryClient.invalidateQueries({ queryKey: ["savedConnections"] }),
  ]);
}

/** MoveIntoFolder is the second step: what the config file keeps, the file each becomes, and the move. */
export function MoveIntoFolder({ folder }: { folder: Folder }) {
  const plan = useQuery(movePlanQuery);
  const items = plan.data?.items ?? [];
  const saved = useSavedConnections().data?.connections ?? [];
  const [kinds, setKinds] = useState<Record<string, string>>({});
  const [every, setEvery] = useState<string[]>([]);
  const [beside, setBeside] = useState<string[]>([]);
  const kindOf = (connection: string) => saved.find((c) => c.name === connection)?.kind ?? "";
  const owners = [...new Set(items.map((i) => i.connection))].filter((name) => name !== "");
  const going = items.filter((i) => i.problem === "" || beside.includes(i.id));
  const without = owners.find(
    (name) => !every.includes(name) && kindOf(name) === "" && (kinds[name] ?? "").trim() === "",
  );
  const move = useMutation({
    mutationFn: () =>
      folderClient.moveToFolder({
        kinds: Object.fromEntries(
          owners
            .filter((name) => !every.includes(name) && kindOf(name) === "")
            .map((name) => [name, (kinds[name] ?? "").trim()]),
        ),
        everyConnection: every,
        beside,
      }),
    onSuccess: async () => {
      rememberMoved(going.map((i) => [i.id, i.problem === "" ? i.path : i.beside]));
      await refreshAll();
    },
  });
  const done = move.data && (
    <p className="step-lead" role="status" tabIndex={-1} ref={(line) => line?.focus()}>
      <strong>
        Moved {countOf(move.data.movedCount, "item")}. The config file no longer holds them.
      </strong>{" "}
      Commit them when you are ready: dbSelect does not.
      {move.data.leftCount > 0 && ` ${countOf(move.data.leftCount, "item")} stayed in it.`}
    </p>
  );
  if (plan.error) {
    return (
      <Step number={2} title="Move what is saved into it">
        <ErrorCallout
          title="What is saved could not be listed"
          error={plan.error}
          onRetry={() => void plan.refetch()}
          retrying={plan.isFetching}
        />
      </Step>
    );
  }
  const fixed = folder.status !== FolderStatus.READY;
  return (
    <Step
      number={2}
      title="Move what is saved into it"
      status={items.length > 0 && <span className="chip">{items.length} in the config file</span>}
    >
      {done}
      {items.length === 0 ? (
        !done && <p className="step-lead">The config file holds no query, chart, or dashboard.</p>
      ) : (
        <>
          <p className="step-lead">
            Each becomes the file beside its name, and leaves the config file once all of them are
            written. A dashboard and its charts go together, or stay together.
          </p>
          {owners.map((name) => (
            <div key={name} className="move-kind">
              <wa-input
                label={`Files of ${name} are for the kind`}
                className="mono-value"
                placeholder="billing"
                autocomplete="off"
                spellcheck={false}
                disabled={every.includes(name) || kindOf(name) !== "" || move.isPending}
                value={every.includes(name) ? "" : kindOf(name) || (kinds[name] ?? "")}
                onInput={(e) => setKinds({ ...kinds, [name]: typed(e) })}
              >
                <span slot="hint">
                  {kindOf(name) !== ""
                    ? "The connection's own kind, which its form changes."
                    : "A word for what it connects to, such as billing. It goes in the file in place of the connection's name."}
                </span>
              </wa-input>
              <wa-checkbox
                checked={every.includes(name)}
                disabled={move.isPending}
                onInput={(e) =>
                  setEvery(
                    (e.target as WaCheckbox).checked
                      ? [...every, name]
                      : every.filter((n) => n !== name),
                  )
                }
              >
                Every connection
                <span className="wa-visually-hidden"> for the files of {name}</span>
              </wa-checkbox>
            </div>
          ))}
          <div className="data-table-scroll move-table">
            <table className="data-table">
              <thead>
                <tr>
                  <th scope="col">Saved</th>
                  <th scope="col">Its file</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item) => (
                  <tr key={item.id}>
                    <td>
                      <span className="move-name">
                        <FontAwesomeIcon icon={iconOf(item)} fixedWidth className="catalog-icon" />
                        {item.name}
                        {item.connection !== "" && (
                          <span className="chip chip-quiet chip-name">{item.connection}</span>
                        )}
                      </span>
                    </td>
                    <td>
                      <span className="move-file">
                        <span className="mono file-line">
                          {beside.includes(item.id) ? item.beside : item.path || "none"}
                        </span>
                        {item.renamed && (
                          <span
                            className="chip chip-warning"
                            title="A file's name cannot hold : or /. The name is kept inside the file."
                          >
                            name changed
                          </span>
                        )}
                        {item.problem !== "" && (
                          <span className="chip chip-danger" title={item.problem}>
                            {item.beside === "" ? "stays" : "a file is there"}
                          </span>
                        )}
                      </span>
                      {item.beside === "" && item.problem !== "" && (
                        <span className="form-note text-quiet">{item.problem}</span>
                      )}
                      {item.beside !== "" && (
                        <wa-select
                          size="s"
                          className="label-hidden"
                          label={`Then, for ${item.name}`}
                          value={beside.includes(item.id) ? "beside" : "leave"}
                          disabled={move.isPending}
                          onChange={(e) =>
                            setBeside(
                              (e.target as WaSelect).value === "beside"
                                ? [...beside, item.id]
                                : beside.filter((id) => id !== item.id),
                            )
                          }
                        >
                          <wa-option value="leave">Leave it in the config file</wa-option>
                          <wa-option value="beside">
                            Write it beside, as {fileName(item.beside)}
                          </wa-option>
                        </wa-select>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {(plan.data?.unsavedCount ?? 0) > 0 && (
            <p className="form-note text-quiet">
              {countOf(
                plan.data!.unsavedCount,
                "unsaved chart or dashboard",
                "unsaved charts and dashboards",
              )}{" "}
              {plan.data!.unsavedCount === 1 ? "stays where it is." : "stay where they are."}
            </p>
          )}
          {move.error && (
            <ErrorCallout
              title="Nothing was moved"
              error={move.error}
              onRetry={() => move.mutate()}
              retrying={move.isPending}
            />
          )}
          <div className="wa-cluster wa-gap-s">
            <wa-button
              variant="brand"
              className="cta"
              disabled={fixed || going.length === 0 || without !== undefined}
              loading={move.isPending}
              onClick={() => move.mutate()}
            >
              Move {going.length > 0 && `${going.length} `}into the folder
            </wa-button>
            <span className="form-note text-quiet">
              {fixed
                ? "The folder cannot be written."
                : without !== undefined
                  ? `Give ${without}'s files a kind, or tick Every connection.`
                  : going.length === 0
                    ? "A file is in the way of each."
                    : ""}
            </span>
          </div>
        </>
      )}
    </Step>
  );
}

/** GoBack is the last step: the files copied back into the config file, or the folder let go of as it is. */
export function GoBack({ folder, files }: { folder: Folder; files: number }) {
  const [asked, setAsked] = useState<"back" | "stop" | null>(null);
  const back = useMutation({
    mutationFn: () => folderClient.moveToConfig({}),
    onSuccess: async ({ movedCount }) => {
      setAsked(null);
      await refreshAll();
      notify(`${countOf(movedCount, "file")} copied into the config file`);
    },
  });
  const stop = useMutation({
    mutationFn: () => folderClient.setFolder({ path: "" }),
    onSuccess: async () => {
      setAsked(null);
      await refreshAll();
      notify("The folder is no longer used");
    },
  });
  const missing = folder.status === FolderStatus.MISSING;
  return (
    <Step number={3} title="Go back">
      <p className="step-lead">Neither deletes a file.</p>
      <div className="wa-cluster wa-gap-s">
        <wa-button
          appearance="outlined"
          disabled={missing || files === 0}
          onClick={() => {
            back.reset();
            setAsked("back");
          }}
        >
          Move back into the config file…
        </wa-button>
        <wa-button
          appearance="plain"
          onClick={() => {
            stop.reset();
            setAsked("stop");
          }}
        >
          Stop using the folder…
        </wa-button>
      </div>
      <ConfirmDialog
        open={asked === "back"}
        title="Move back into the config file"
        confirmLabel="Move back"
        variant="brand"
        busy={back.isPending}
        onConfirm={() => back.mutate()}
        onCancel={() => setAsked(null)}
      >
        <p style={{ margin: 0 }}>
          The folder's queries, charts, and dashboards are copied into the config file, and the
          folder is no longer used. No file in the folder is deleted.
        </p>
        {folder.staying.length > 0 && (
          <div>
            <p className="form-note">
              {folder.staying.length === 1
                ? "One stays a file alone: it cannot be read, or is for no connection here."
                : `${folder.staying.length} stay files alone: they cannot be read, or are for no connection here.`}
            </p>
            <ul className="file-list">
              {folder.staying.slice(0, 5).map((path) => (
                <li key={path} className="mono file-line">
                  {path}
                </li>
              ))}
            </ul>
          </div>
        )}
        {back.error && <ErrorCallout title="Nothing was moved" error={back.error} />}
      </ConfirmDialog>
      <ConfirmDialog
        open={asked === "stop"}
        title="Stop using the folder"
        confirmLabel="Stop using it"
        variant="brand"
        busy={stop.isPending}
        onConfirm={() => stop.mutate()}
        onCancel={() => setAsked(null)}
      >
        <p style={{ margin: 0 }}>
          Its queries, charts, and dashboards leave the sidebar. No file is deleted, and nothing is
          copied into the config file.
        </p>
        {stop.error && <ErrorCallout title="The folder is still used" error={stop.error} />}
      </ConfirmDialog>
    </Step>
  );
}
