// The shots of a query tab doing more than one statement's work: a query with named parameters, a script written for
// psql run as it is, and a MongoDB pipeline taken apart into its stages. Each only reads.
import { drag, split } from "./charts.ts";
import { closeUp } from "./editor.ts";
import { type Shot, type Stage, unfocus } from "./stage.ts";

// A support question asked again and again: which of an account's monitors were down since a day.
const INCIDENTS = `SELECT m.name AS monitor, m.region, i.severity, i.cause, i.started_at,
       i.resolved_at - i.started_at AS lasted
FROM app.incidents i
JOIN app.monitors m ON m.id = i.monitor_id
JOIN app.accounts a ON a.id = m.account_id
WHERE a.slug = :account
  AND i.started_at >= :since::date
ORDER BY i.started_at DESC;`;

async function parameters(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "app");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await stage.query(INCIDENTS, false);
  const strip = page.getByRole("group", { name: "Parameters" });
  const value = (name: string) =>
    strip.getByRole("textbox", { name: `Value of :${name}`, exact: true });
  await value("account").fill("hartwell-freight");
  await value("since").fill("2026-06-01");
  await value("since").press("Enter");
  await page.getByRole("gridcell").first().waitFor();
  await stage.settled();
  await split(page, 230);
  await unfocus(page);
}

// The script a new hire is given, as it was written for psql: settings, a variable, commands that describe, and the
// query it was written for.
const SCRIPT = `\\set ON_ERROR_STOP on
\\set team billing
\\echo Checking the :team schema
\\timing on

\\dt :team.*
\\d billing.invoices

SELECT status, count(*) AS invoices, sum(amount_cents) / 100 AS usd
FROM :"team".invoices
WHERE issued_at >= date '2026-10-01'
GROUP BY status
ORDER BY usd DESC;`;

async function psqlScript(stage: Stage) {
  const { page } = stage;
  await stage.workspace("acme-prod", "billing");
  await stage.query(SCRIPT);
  const results = page.getByRole("region", { name: "Results" });
  await results
    .getByRole("tablist", { name: "Statements" })
    .getByRole("tab", { name: /^1 / })
    .click();
  await page.getByRole("gridcell").first().waitFor();
  await split(page, 300);
  await unfocus(page);
}

// How often each event's webhook fails, a pipeline whose every stage puts out few documents.
const PIPELINE = `db.webhook_deliveries.aggregate([
  {$group: {
    _id: "$event",
    sent: {$sum: 1},
    failed: {$sum: {$cond: [
      {$gte: ["$response.status", 500]}, 1, 0
    ]}}
  }},
  {$set: {percent: {$round: [
    {$multiply: [100, {$divide: ["$failed", "$sent"]}]}, 1
  ]}}},
  {$sort: {percent: -1}}
])`;

// The pipeline run, then taken apart, the results' pane as tall as its rows want.
async function stages(stage: Stage, results: number) {
  const { page } = stage;
  await stage.workspace("events", "acme");
  await page.getByRole("button", { name: "Sidebar", exact: true }).click();
  await stage.query(PIPELINE);
  await page.getByRole("button", { name: "Stages", exact: true }).click();
  await page
    .locator(".stage-card")
    .nth(2)
    .locator(".stage-out")
    .getByText(/ out\b/)
    .waitFor();
  const panel = page.locator("wa-split-panel.query-split");
  const frame = (await panel.boundingBox())!;
  const divider = panel.locator("[part~='divider']");
  const from = (await divider.boundingBox())!.y;
  await drag(page, divider, 0, frame.y + frame.height - results - from);
  await unfocus(page);
}

export const shots: Shot[] = [
  {
    name: "parameters-window",
    viewport: { width: 1280, height: 720 },
    scene: parameters,
  },
  {
    name: "psql-script-window",
    viewport: { width: 1280, height: 720 },
    scene: psqlScript,
  },
  {
    name: "mongodb-stages-window",
    viewport: { width: 1280, height: 860 },
    scene: (stage) => stages(stage, 170),
  },
  {
    name: "mongodb-stages",
    viewport: { width: 1024, height: 860 },
    scene: (stage) => stages(stage, 170),
  },
  closeUp("query-parameters", { width: 1024, height: 640 }, 0, async (stage) => {
    await parameters(stage);
    return [
      stage.page.getByRole("navigation", { name: "Open tabs" }),
      stage.page.locator(".query-pane"),
    ];
  }),
  {
    name: "psql-script",
    viewport: { width: 1024, height: 704 },
    scene: psqlScript,
  },
];
