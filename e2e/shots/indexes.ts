// The shots of what a database's indexes lack: the index report of Acme's database for Europe, with its slowest queries
// and the indexes their plans would use, over a day's queries each scene runs first.
import { indexReport } from "../tests/screens.ts";
import { withConnection } from "./config.ts";
import { asSuperuser, owner, POSTGRES } from "./demo.ts";
import { closeUp } from "./editor.ts";
import { closeShop, openShop, shopConnections } from "./shop.ts";
import { type Shot, type Stage, unfocus } from "./stage.ts";

type Page = Stage["page"];

const EUROPE = "acme_eu";
export const europe = withConnection({
  name: "acme-eu",
  engine: "postgresql",
  ...POSTGRES,
  database: EUROPE,
});

// What Acme's product asks its database all day, slow and quick, run from here by the login the app signs in as: each
// statement, how often, and its values, a number under 40 where it says none.
type Workload = [statement: string, times: number, values?: (i: number) => unknown[]][];
const WORKLOAD: Workload = [
  [
    `SELECT monitor_id, day, p95_ms FROM app.check_rollups WHERE region = $1 AND p95_ms > $2 ORDER BY p95_ms DESC LIMIT 20`,
    90,
    (i) => [["eu-west", "eu-central", "us-east"][i % 3], 1500],
  ],
  [
    `SELECT monitor_id, failures FROM app.check_rollups WHERE day = $1 AND region = $2 AND failures > $3`,
    400,
    (i) => [`2026-10-${10 + (i % 20)}`, "eu-west", 200],
  ],
  [
    `SELECT name, occurred_at FROM app.events WHERE user_id = $1 ORDER BY occurred_at DESC LIMIT 50`,
    500,
    (i) => [1 + i * 7],
  ],
  [
    `SELECT a.name, count(e.id) AS events, max(e.occurred_at) AS last_seen
FROM app.accounts a LEFT JOIN app.events e ON e.user_id IN (SELECT id FROM app.users WHERE account_id = a.id)
WHERE a.churned_at IS NULL AND a.id % 40 = $1
GROUP BY a.id ORDER BY events DESC`,
    3,
  ],
  [
    `SELECT day, sum(checks) AS checks, sum(failures) AS failures
FROM app.check_rollups WHERE monitor_id % 1000 = $1 GROUP BY day ORDER BY day`,
    40,
  ],
  [
    `SELECT properties->>'method' AS method, count(*)
FROM app.events WHERE properties->>'ip' LIKE '203.0.113.' || $1 GROUP BY 1`,
    120,
  ],
  [`SELECT * FROM billing.invoices WHERE subscription_id = $1 ORDER BY issued_at DESC`, 600],
  [
    `SELECT m.name, avg(r.p95_ms) AS p95 FROM app.monitors m JOIN app.check_rollups r ON r.monitor_id = m.id
WHERE m.account_id % 40 = $1 GROUP BY m.id ORDER BY p95 DESC LIMIT 20`,
    40,
  ],
  [`SELECT count(*) FROM app.alerts WHERE acknowledged_at IS NULL AND id % 40 <> $1`, 300],
  [`SELECT name, last_seen_at FROM app.users WHERE last_seen_at IS NULL AND id % 40 = $1`, 400],
  [
    `SELECT severity, count(*) FROM app.incidents WHERE resolved_at - started_at > make_interval(hours => $1) GROUP BY severity`,
    200,
  ],
  [`SELECT name, prefix FROM app.api_keys WHERE revoked_at IS NULL AND id % 40 = $1`, 300],
  [`SELECT method, sum(amount_cents) FROM billing.payments WHERE id % 40 = $1 GROUP BY method`, 60],
];

const STATISTICS = "monitoring";

// The extension that lists the slowest queries, in a schema the scene makes and drops, over the day's queries.
async function workload(more: Workload) {
  await forgetWorkload();
  await asSuperuser(
    EUROPE,
    `CREATE SCHEMA ${STATISTICS}`,
    `GRANT USAGE ON SCHEMA ${STATISTICS} TO ${POSTGRES.username}`,
    `GRANT pg_read_all_stats TO ${POSTGRES.username}`,
    `CREATE EXTENSION pg_stat_statements SCHEMA ${STATISTICS}`,
    `CREATE EXTENSION hypopg SCHEMA ${STATISTICS}`,
    `SELECT ${STATISTICS}.pg_stat_statements_reset(0, (SELECT oid FROM pg_database WHERE datname = '${EUROPE}'), 0)`,
  );
  const client = owner("acme-api", EUROPE);
  await client.connect();
  try {
    for (const [statement, times, values = (i: number) => [i % 40]] of [...WORKLOAD, ...more]) {
      for (let i = 0; i < times; i++) await client.query(statement, values(i));
    }
  } finally {
    await client.end();
  }
}

const forgetWorkload = () =>
  asSuperuser(
    EUROPE,
    `DROP SCHEMA IF EXISTS ${STATISTICS} CASCADE`,
    `REVOKE pg_read_all_stats FROM ${POSTGRES.username}`,
  );

async function report(stage: Stage, more: Workload = []) {
  const { page } = stage;
  await workload(more);
  await stage.workspace("acme-eu");
  await indexReport(page);
  await page.getByRole("button", { name: "Run report" }).click();
  await page.getByRole("heading", { name: "What was read" }).waitFor();
  await unfocus(page);
}

const sidebarAway = (page: Page) =>
  page.getByRole("button", { name: "Sidebar", exact: true }).click();

async function goTo(stage: Stage, section: RegExp) {
  const { page } = stage;
  await page.getByRole("button", { name: "Go to" }).click();
  await page.getByRole("menuitem", { name: section }).click();
  await stage.settled();
  await unfocus(page);
}

// The report at its duplicates and its foreign keys, two of each checked.
async function checkedReport(stage: Stage) {
  await report(stage);
  await sidebarAway(stage.page);
  await goTo(stage, /Duplicate/);
  for (const index of ["index_incidents_on_monitor_id", "index_events_on_account_id"]) {
    await stage.page.getByRole("checkbox", { name: new RegExp(`^${index}`) }).press("Space");
  }
  for (const index of ["events_user_id_idx", "invoices_subscription_id_idx"]) {
    await stage.page.getByRole("checkbox", { name: new RegExp(`^${index}`) }).press("Space");
  }
  await unfocus(stage.page);
}

// What the demo has no case of: an index a wider one would take the place of, and page views loaded so lately that the
// server has no statistics of them yet.
const WIDENED = "check_rollups_region_idx";
const VIEWS = "app.status_page_views";
const VIEWED = `SELECT path, count(*) AS views FROM ${VIEWS} WHERE account_id = $1 GROUP BY path ORDER BY views DESC`;

async function forgetMissing() {
  await forgetWorkload();
  await asSuperuser(
    EUROPE,
    `DROP INDEX IF EXISTS app.${WIDENED}`,
    `DROP TABLE IF EXISTS ${VIEWS}`,
    "VACUUM (FULL, ANALYZE) app.check_rollups",
  );
}

const suggestions = (page: Page) => page.getByRole("region", { name: "Missing indexes" });

// The report with its slowest queries planned, every one of them or the one that reads as named.
async function missing(
  stage: Stage,
  { named, widened = false, views = false }: { named?: string; widened?: boolean; views?: boolean },
) {
  const { page } = stage;
  await forgetMissing();
  if (widened) await asSuperuser(EUROPE, `CREATE INDEX ${WIDENED} ON app.check_rollups (region)`);
  await asSuperuser(
    EUROPE,
    "UPDATE app.check_rollups SET checks = checks WHERE day >= '2026-10-25'",
    "VACUUM ANALYZE app.check_rollups",
  );
  if (views) {
    await asSuperuser(
      EUROPE,
      `CREATE TABLE ${VIEWS} (account_id bigint NOT NULL, path text NOT NULL, viewed_on date NOT NULL) WITH (autovacuum_enabled = false)`,
      `INSERT INTO ${VIEWS} SELECT 1 + i % 900, '/incidents/' || i % 400, date '2026-10-31' - (i % 60) FROM generate_series(1, 60000) i`,
      `GRANT SELECT ON ${VIEWS} TO ${POSTGRES.username}`,
    );
  }
  await report(stage, views ? [[VIEWED, 200]] : []);
  const section = suggestions(page);
  if (named === undefined) {
    await section.getByRole("button", { name: /^Plan the \d+ slowest/ }).click();
  } else {
    await page
      .getByRole("table", { name: "Slowest queries" })
      .getByRole("row")
      .filter({ hasText: named })
      .getByRole("button", { name: "Suggest indexes" })
      .click();
  }
  await section.getByText(/^Planned \d+ quer/).waitFor({ timeout: 60_000 });
  await goTo(stage, /Missing/);
  return section;
}

// A missing index found for a query of billing's on MySQL, where none can be tried without being made.
async function notTried(stage: Stage) {
  const { page } = stage;
  await openShop();
  await stage.workspace("billing");
  await indexReport(page);
  await page.getByRole("button", { name: "Run report" }).click();
  await page.getByRole("heading", { name: "What was read" }).waitFor();
  const section = suggestions(page);
  await section
    .getByRole("textbox", { name: "A query to plan" })
    .fill(
      "SELECT order_no, amount, issued_on FROM invoices WHERE customer_id = 4127 ORDER BY issued_on DESC",
    );
  await section.getByRole("button", { name: "Suggest indexes" }).click();
  await section.getByText(/^Planned 1 query/).waitFor({ timeout: 60_000 });
  await unfocus(page);
  return section.getByRole("list", { name: "Missing indexes" });
}

// A window whose pane, beside the sidebar, is as wide as a docs page's picture.
const PANE = { width: 1008, height: 1800 };

export const shots: Shot[] = [
  {
    name: "missing-indexes-window",
    viewport: { width: 1280, height: 980 },
    config: europe,
    scene: async (stage) => {
      const { page } = stage;
      await missing(stage, { widened: true });
      await sidebarAway(page);
      await page.getByRole("checkbox", { name: /^check_rollups_region_p95/ }).press("Space");
      await unfocus(page);
    },
    pins: {
      plan: (page) => suggestions(page).getByRole("button", { name: /^Plan the/ }),
      finding: (page) => suggestions(page).getByText("The plan now").first(),
      save: (page) => page.getByRole("button", { name: /^Save as SQL/ }),
    },
    after: forgetMissing,
  },
  Object.assign(
    closeUp("missing-index-finding", PANE, 0, async (stage) => {
      const { page } = stage;
      const section = await missing(stage, { named: "ORDER BY p95_ms" });
      const found = section.getByRole("list", { name: "Missing indexes" });
      await found.getByRole("button", { name: /^Show SQL/ }).click();
      await unfocus(page);
      return [found];
    }),
    { config: europe, after: forgetMissing },
  ),
  Object.assign(
    closeUp("missing-index-not-tried", PANE, 0, async (stage) => [await notTried(stage)]),
    { engines: ["mysql"], config: shopConnections, after: closeShop },
  ),
  Object.assign(
    closeUp("missing-index-passed-over", PANE, 0, async (stage) => {
      const section = await missing(stage, { views: true });
      const fold = section.locator("wa-details");
      await fold.getByText(/passed over, and why/).click();
      await unfocus(stage.page);
      return [fold];
    }),
    { config: europe, after: forgetMissing },
  ),
  {
    name: "unused-indexes-window",
    viewport: { width: 1280, height: 760 },
    config: europe,
    scene: async (stage) => {
      await report(stage);
      await sidebarAway(stage.page);
      await goTo(stage, /Unused/);
    },
    after: forgetWorkload,
  },
  {
    name: "index-report-window",
    viewport: { width: 1280, height: 804 },
    config: europe,
    scene: checkedReport,
    after: forgetWorkload,
  },
  {
    name: "index-report",
    viewport: { width: 1024, height: 860 },
    config: europe,
    scene: checkedReport,
    after: forgetWorkload,
  },
  {
    name: "slowest-queries-window",
    viewport: { width: 1280, height: 725 },
    config: europe,
    scene: async (stage) => {
      await report(stage);
      await sidebarAway(stage.page);
      await goTo(stage, /[Ss]low/);
    },
    after: forgetWorkload,
  },
];
