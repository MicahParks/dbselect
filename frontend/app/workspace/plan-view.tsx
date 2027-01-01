import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import { isFieldSet } from "@bufbuild/protobuf";
import { faCode } from "@fortawesome/sharp-solid-svg-icons/faCode";
import { faDiagramSubtask } from "@fortawesome/sharp-solid-svg-icons/faDiagramSubtask";
import { faDownload } from "@fortawesome/sharp-solid-svg-icons/faDownload";
import { faFire } from "@fortawesome/sharp-solid-svg-icons/faFire";
import { faListTree } from "@fortawesome/sharp-solid-svg-icons/faListTree";
import { faMagnifyingGlassMinus } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlassMinus";
import { faScaleBalanced } from "@fortawesome/sharp-solid-svg-icons/faScaleBalanced";
import { faXmark } from "@fortawesome/sharp-solid-svg-icons/faXmark";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMemo, useRef, useState } from "react";

import {
  drawingPictures,
  ExportDropdown,
  exportPicture,
  PictureItems,
  type Drawing,
  type PictureChoice,
} from "~/components/export-dropdown";
import { type Command, useCommands } from "~/components/palette";
import { Toolbar, type ToolbarItem } from "~/components/toolbar";
import { ViewSwitch, type ViewChoice } from "~/components/view-switch";
import { PlanSchema, type Plan } from "~/gen/dbselect/v1/result_pb";
import { useScheme } from "~/lib/scheme";
import { countOf, formatDuration } from "~/lib/text";
import { flameOf, zoomed } from "./flame";
import { countedWarning, formatMillis, shapeOf, warningText } from "./plan";
import { PlanComparison } from "./plan-comparison";
import { PlanFlame } from "./plan-flame";
import { flamePng, flameSvg } from "./plan-image";
import { PlanTree, warningIcons } from "./plan-tree";
import { timeOfDay, useKeptPlans, usePlanShow, type KeptPlan, type PlanShow } from "./plans";
import type { TabPlace } from "./tab-place";

/** shows are the ways a plan is drawn, as the head's switch and the palette name them. */
const shows: (ViewChoice<PlanShow> & { command: string })[] = [
  { view: "tree", label: "Tree", icon: faListTree, command: "Show the plan as a tree" },
  { view: "flame", label: "Flame graph", icon: faFire, command: "Show the plan as a flame graph" },
  { view: "raw", label: "Raw plan", icon: faCode, command: "Show the raw plan" },
];

/** pretty indents a JSON plan; any other engine's text is shown as it came. */
function pretty(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}

/** keptSays names a kept plan in a menu: when it arrived, and how long its statement took where it ran. */
function keptSays(kept: KeptPlan): string {
  const at = timeOfDay(kept.at);
  return isFieldSet(kept.plan, PlanSchema.field.executionMillis)
    ? `${at}, ${formatMillis(kept.plan.executionMillis)}`
    : at;
}

/** oneLine is a statement as a menu has room for it. */
function oneLine(sql: string): string {
  const line = sql.replace(/\s+/g, " ").trim();
  return line.length > 60 ? `${line.slice(0, 59)}…` : line;
}

/**
 * PlanView is a statement's plan in a query tab: a bar of the ways to draw it, a line of what the plan took and
 * what its steps warn of, and under them the plan as a tree, as a flame graph, as the database printed it, or
 * beside an earlier plan of the tab.
 */
export function PlanView({
  plan,
  duration,
  place,
}: {
  plan: Plan;
  duration?: bigint;
  place: TabPlace;
}) {
  const pane = useRef<HTMLDivElement>(null);
  const [chosen, setShow] = usePlanShow(place);
  const kept = useKeptPlans(place);
  // What is picked for one plan is not the next plan's: a zoom, and the plan it is compared with.
  const [picked, setPicked] = useState<{ plan: Plan; root?: number; other?: string }>();
  const mine = picked?.plan === plan ? picked : undefined;
  const shape = useMemo(() => shapeOf(plan), [plan]);
  const flame = useMemo(() => flameOf(shape.steps), [shape]);
  const root = mine?.root ?? 0;
  const cells = useMemo(() => zoomed(flame, shape.steps, root), [flame, shape, root]);
  const text = useMemo(() => pretty(plan.raw), [plan.raw]);
  const others = kept.filter((k) => k.plan !== plan);
  const other = others.find((k) => k.id === mine?.other);
  const otherShape = useMemo(() => other && shapeOf(other.plan), [other]);
  const backdrop = useScheme().dark ? "dark" : "light";

  // A plan the database gave no tree for has only its text.
  const show: PlanShow = shape.steps.length === 0 ? "raw" : chosen;
  const compare = (id: string | undefined) => setPicked({ plan, root, other: id });
  const zoom = (step: number) => setPicked({ plan, root: step, other: mine?.other });
  const choose = (next: PlanShow) => {
    compare(undefined);
    setShow(next);
  };
  const drawing: Drawing = {
    noun: "flame graph",
    file: "plan-flame-graph",
    svg: (on) => flameSvg({ flame, steps: shape.steps, cells }, on),
    png: (on) => flamePng({ flame, steps: shape.steps, cells }, on),
  };
  const flamed = show === "flame" && !other;

  useCommands((): Command[] => {
    // A plan in a results tab that is not the one shown offers nothing.
    if (!pane.current?.checkVisibility()) {
      return [];
    }
    const group = "This plan";
    return [
      ...shows
        .filter((s) => shape.steps.length > 0 && (other !== undefined || s.view !== show))
        .map((s) => ({
          id: `plan:${s.view}`,
          group,
          label: s.command,
          icon: s.icon,
          keywords: "explain view",
          run: () => choose(s.view),
        })),
      ...others.map((k) => ({
        id: `plan:compare:${k.id}`,
        group,
        label: `Compare with the plan of ${keptSays(k)}`,
        detail: oneLine(k.sql),
        icon: faScaleBalanced,
        keywords: "explain diff before after change",
        run: () => compare(k.id),
      })),
      ...(other
        ? [
            {
              id: "plan:compare-stop",
              group,
              label: "Stop comparing plans",
              icon: faXmark,
              keywords: "explain",
              run: () => compare(undefined),
            },
          ]
        : []),
      ...(flamed && root !== 0
        ? [
            {
              id: "plan:whole",
              group,
              label: "Show the whole plan in the flame graph",
              icon: faMagnifyingGlassMinus,
              keywords: "zoom out reset",
              run: () => zoom(0),
            },
          ]
        : []),
      ...(flamed
        ? (["png", "svg"] as const).map((picture) => ({
            id: `plan:flame-${picture}`,
            group,
            label: `${drawingPictures[picture]} of the flame graph`,
            detail: `${backdrop === "dark" ? "Dark" : "Light"} backdrop`,
            icon: faDownload,
            keywords: "export image picture",
            run: () => void exportPicture(drawing, `${picture}:${backdrop}`),
          }))
        : []),
    ];
  });

  const tag = (
    <div className="result-facts">
      <span className="chip chip-brand">
        <FontAwesomeIcon icon={faDiagramSubtask} /> Plan
        {shape.analyzed && <span className="plan-fact-quiet"> · analyzed</span>}
      </span>
    </div>
  );
  const summary = (
    <p className="plan-summary">
      {isFieldSet(plan, PlanSchema.field.executionMillis) && (
        <span>
          <span className="text-quiet">execution</span> {formatMillis(plan.executionMillis)}
        </span>
      )}
      {shape.counts.map(({ warning, count }) => (
        <span
          key={warning}
          className="chip chip-warning plan-mark"
          title={warningText[warning].says}
        >
          <FontAwesomeIcon icon={warningIcons[warning]} />
          {countedWarning(warning, count)}
        </span>
      ))}
      {isFieldSet(plan, PlanSchema.field.planningMillis) && (
        <span>
          <span className="text-quiet">planning</span> {formatMillis(plan.planningMillis)}
        </span>
      )}
      <span className="text-quiet">{countOf(shape.steps.length, "node")}</span>
      {duration !== undefined && <span className="text-quiet">in {formatDuration(duration)}</span>}
    </p>
  );
  const items: ToolbarItem[] = [
    { id: "tag", slot: tag, grow: true, basis: 5 },
    {
      id: "show",
      slot: (
        <ViewSwitch
          label="Show the plan as"
          view={other ? "" : show}
          views={shape.steps.length === 0 ? shows.filter((s) => s.view === "raw") : shows}
          onChange={choose}
        />
      ),
    },
    {
      id: "compare",
      label: "Compare",
      icon: faScaleBalanced,
      disabled: others.length === 0 || shape.steps.length === 0,
      why:
        others.length === 0
          ? "Explain again, and that plan can be set beside this one. A tab keeps its last ten."
          : "Set this plan beside an earlier one of this tab",
      choices: others.map((k) => ({
        id: k.id,
        label: keptSays(k),
        hint: oneLine(k.sql),
        checked: k.id === other?.id,
        onSelect: () => compare(k.id === other?.id ? undefined : k.id),
      })),
    },
  ];
  if (flamed) {
    items.push({
      id: "export",
      slot: (
        <ExportDropdown onSelect={(value) => void exportPicture(drawing, value as PictureChoice)}>
          <PictureItems pictures={drawingPictures} />
        </ExportDropdown>
      ),
    });
  }
  items.push({
    id: "copy",
    slot: <wa-copy-button value={text} copy-label="Copy the plan"></wa-copy-button>,
  });

  return (
    <div ref={pane} className="plan-view">
      <Toolbar label="Plan" className="result-bar plan-head" items={items} />
      {!other && summary}
      {other && otherShape ? (
        <PlanComparison
          plan={plan}
          shape={shape}
          other={other}
          otherShape={otherShape}
          onStop={() => compare(undefined)}
        />
      ) : show === "raw" ? (
        <pre
          className="plan-raw"
          role="group"
          tabIndex={0}
          aria-label="The plan as the database printed it"
        >
          {text}
        </pre>
      ) : show === "flame" ? (
        <PlanFlame flame={flame} steps={shape.steps} cells={cells} root={root} onZoom={zoom} />
      ) : (
        <PlanTree shape={shape} />
      )}
    </div>
  );
}
