import { faFlaskVial } from "@fortawesome/sharp-solid-svg-icons/faFlaskVial";
import { faListCheck } from "@fortawesome/sharp-solid-svg-icons/faListCheck";
import { faPlay } from "@fortawesome/sharp-solid-svg-icons/faPlay";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { useRef, useState } from "react";

import { type ViewChoice, ViewSwitch } from "~/components/view-switch";
import { client } from "~/lib/api";
import { label } from "~/lib/session";
import { formatCount } from "~/lib/text";
import { useWorkspace } from "~/workspace/context";
import { FillDialog } from "./fill-dialog";
import { FillView } from "./fill-view";
import { blocked, totalOf } from "./model";
import { PlanView } from "./plan-view";
import { filling, outcomeOf, standingOf } from "./run";
import { SaveDialog } from "./save-dialog";
import { useTestData, type TestData } from "./store";

// The generators are what the binary was built with.
const generatorsQuery = {
  queryKey: ["test-data-generators"],
  queryFn: () => client.listTestDataGenerators({}),
  staleTime: Infinity,
};

/**
 * TestDataView is a schema's test data: the plan of what is made for each table, and the fill of it. What it holds
 * lives outside it, so a fill goes on while another tab is shown.
 */
export function TestDataView({ store, schema }: { store: TestData; schema: string }) {
  const { connection } = useWorkspace();
  const state = useTestData(store);
  const generators = useQuery(generatorsQuery).data?.generators ?? [];
  const [saving, setSaving] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  const [goTo, setGoTo] = useState<{ table: string; column: string }>();
  const { run, plan, view } = state;
  const wrong = blocked(plan).length;
  const going = filling(run);
  const outcome = outcomeOf(run);
  const written = run.tables.filter((_, place) => standingOf(run, place) === "written").length;
  const views: ViewChoice<"plan" | "fill">[] = [
    {
      view: "plan",
      label: "Plan",
      icon: faListCheck,
      chip: wrong > 0 && (
        <span className="chip chip-danger">{formatCount(wrong)} can't be filled</span>
      ),
    },
    {
      view: "fill",
      label: "Fill",
      icon: faPlay,
      chip: going ? (
        <span className="chip convert-count">
          <span className="live-dot" aria-hidden="true"></span>
          {formatCount(written)} of {formatCount(run.tables.length)}
        </span>
      ) : outcome === "filled" ? (
        <span className="chip chip-success">filled</span>
      ) : (
        (outcome === "trial" || outcome === "refused") && (
          <span className="chip chip-danger">refused</span>
        )
      ),
      why: run.phase === "idle" ? "Nothing has been filled yet" : undefined,
    },
  ];
  return (
    <div
      className="tab-pane compare-pane convert-pane gen-pane"
      data-busy={going || state.planning ? "true" : undefined}
      aria-busy={going || state.planning}
    >
      <header className="pane-head compare-head">
        <FontAwesomeIcon icon={faFlaskVial} className="pane-icon" />
        <h1 className="pane-title pane-title-fixed">Test data for {schema}</h1>
        <ViewSwitch
          label="What is shown of the test data"
          view={view}
          views={views}
          onChange={(next) => {
            setGoTo(undefined);
            store.set({ view: next });
          }}
        />
      </header>
      <p className="pane-note">
        Made-up rows are added to <b>{label(connection)}</b>. Nothing is deleted, and no trigger or
        constraint is turned off.
      </p>
      {view === "plan" ? (
        <PlanView
          store={store}
          state={state}
          schema={schema}
          generators={generators}
          goTo={goTo}
          onSave={() => setSaving(true)}
        />
      ) : (
        <FillView
          heading={heading}
          store={store}
          state={state}
          schema={schema}
          onShow={(table, column) => {
            setGoTo({ table, column });
            store.set({ view: "plan" });
          }}
        />
      )}
      <FillDialog
        store={store}
        state={state}
        schema={schema}
        onHidden={() => heading.current?.focus()}
      />
      <SaveDialog
        open={saving}
        schema={schema}
        rows={totalOf(plan).rows}
        store={store}
        onClose={() => setSaving(false)}
      />
    </div>
  );
}
