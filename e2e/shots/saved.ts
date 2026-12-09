// The saved queries, charts, and dashboards the photographed instance starts with, in the app's config file's own
// keys. Every statement runs against the demo; a dashboard's tiles name charts here by id. A chart's series take
// the palette's colors in the order its rows first show them, so each ORDER BY is also the legend's order.
import type { Chart, Dashboard, SavedQuery } from "./config.ts";

// Monthly recurring revenue by plan, from the subscriptions each month ended with: the saved query the hero's frames
// run and chart, and the statement of the chart they end on.
const MRR = `SELECT m::date AS month, p.name AS plan, count(*) AS subscriptions, sum(s.mrr_cents) / 100 AS mrr
FROM generate_series(date '2024-11-01', date '2026-10-01', interval '1 month') m
JOIN billing.subscriptions s ON s.started_at < m + interval '1 month'
 AND (s.canceled_at IS NULL OR s.canceled_at >= m + interval '1 month')
JOIN billing.plans p ON p.id = s.plan_id AND p.price_cents > 0
GROUP BY m, p.id
ORDER BY m, p.price_cents`;

export const savedQueries: SavedQuery[] = [
  {
    id: "overdue-invoices",
    name: "Overdue invoices by account",
    connection: "acme-prod",
    sql: `SELECT a.name AS account,
       count(*) AS invoices,
       sum(i.amount_cents) / 100.0 AS owed,
       min(i.due_at)::date AS oldest_due
FROM billing.invoices i
JOIN app.accounts a ON a.id = i.account_id
WHERE i.status = 'overdue'
GROUP BY a.id
ORDER BY owed DESC;`,
  },
  {
    id: "mrr-by-month",
    name: "MRR by month and plan",
    connection: "acme-prod",
    sql: `${MRR};`,
  },
  {
    id: "slowest-monitors",
    name: "Slowest monitors this week",
    connection: "acme-prod",
    sql: `SELECT m.name AS monitor,
       m.region,
       round(avg(r.p95_ms)) AS p95_ms,
       app.uptime(sum(r.checks), sum(r.failures)) AS uptime_pct
FROM app.check_rollups r
JOIN app.monitors m ON m.id = r.monitor_id
WHERE r.day > date '2026-10-24' AND m.kind <> 'cron'
GROUP BY m.id
ORDER BY p95_ms DESC
LIMIT 25;`,
  },
];

const usdShort = { style: "currency", currency: "USD", compact: true } as const;
const share = { style: "percent", decimals: 1 } as const;

export const charts: Chart[] = [
  {
    id: "mrr-by-plan",
    title: "MRR by plan",
    connection: "acme-prod",
    sql: MRR,
    type: "area",
    x: "month",
    y: ["mrr"],
    series: "plan",
    stacked: true,
    columns: [{ column: "mrr", format: usdShort }],
  },
  {
    id: "accounts-by-plan",
    title: "Accounts by plan",
    connection: "acme-prod",
    sql: `SELECT p.name AS plan, count(*) AS accounts
FROM billing.subscriptions s
JOIN billing.plans p ON p.id = s.plan_id
WHERE s.canceled_at IS NULL
GROUP BY p.id
ORDER BY p.price_cents`,
    type: "doughnut",
    x: "plan",
    y: ["accounts"],
  },
  {
    id: "signups-and-churn",
    title: "Signups and churn",
    connection: "acme-prod",
    sql: `SELECT month,
       count(*) FILTER (WHERE joined) AS signups,
       count(*) FILTER (WHERE NOT joined) AS churned
FROM (
  SELECT date_trunc('month', created_at)::date AS month, true AS joined FROM app.accounts
  UNION ALL
  SELECT date_trunc('month', churned_at)::date, false FROM app.accounts WHERE churned_at IS NOT NULL
) moves
GROUP BY month
ORDER BY month`,
    type: "bar",
    x: "month",
    y: ["signups", "churned"],
    columns: [{ column: "churned", type: "line" }],
  },
  {
    id: "overdue-by-age",
    title: "Overdue by age",
    connection: "acme-prod",
    sql: `SELECT CASE
         WHEN late <= 30 THEN '≤30'
         WHEN late <= 60 THEN '≤60'
         WHEN late <= 90 THEN '≤90'
         ELSE '>90'
       END AS "days late",
       sum(amount_cents) / 100 AS owed
FROM (
  SELECT amount_cents, date '2026-10-31' - due_at::date AS late
  FROM billing.invoices
  WHERE status = 'overdue'
) aged
GROUP BY "days late"
ORDER BY min(late)`,
    type: "bar",
    x: "days late",
    y: ["owed"],
    columns: [{ column: "owed", format: usdShort }],
  },
  {
    id: "uptime-by-region",
    title: "Uptime by region",
    connection: "acme-prod",
    sql: `SELECT day, region, uptime_pct AS uptime
FROM app.region_daily
ORDER BY day, region`,
    type: "line",
    x: "day",
    y: ["uptime"],
    series: "region",
    columns: [{ column: "uptime", format: { style: "unit", unit: "percent", decimals: 1 } }],
    leftAxis: { min: 98, max: 100 },
    references: [{ label: "SLA 99.5%", value: 99.5 }],
  },
  {
    id: "incidents-weekly",
    title: "Incidents a week",
    connection: "acme-prod",
    sql: `SELECT date_trunc('week', started_at)::date AS week, count(*) AS incidents
FROM app.incidents
WHERE started_at >= date '2026-05-04'
GROUP BY week
ORDER BY week`,
    type: "bar",
    x: "week",
    y: ["incidents"],
  },
  {
    id: "p95-by-region",
    title: "p95 latency by region",
    connection: "acme-prod",
    sql: `SELECT day, region, p95_ms
FROM app.region_daily
ORDER BY day, region`,
    type: "line",
    x: "day",
    y: ["p95_ms"],
    series: "region",
    columns: [{ column: "p95_ms", format: { style: "unit", unit: "millisecond", decimals: 0 } }],
    references: [{ label: "Objective: under 700 ms", value: 0, to: 700 }],
  },
  {
    id: "incidents-by-severity",
    title: "Incidents a week by severity",
    connection: "acme-prod",
    sql: `SELECT to_char(week, 'FMMM/FMDD') AS week, severity, incidents
FROM (
  SELECT date_trunc('week', started_at) AS week, severity, count(*) AS incidents
  FROM app.incidents
  WHERE started_at >= date '2026-08-10'
  GROUP BY 1, 2
) weekly
ORDER BY weekly.week, severity`,
    type: "bar",
    x: "week",
    y: ["incidents"],
    series: "severity",
    stacked: true,
  },
  {
    id: "least-reliable-monitors",
    title: "Least reliable monitors, 30 days",
    connection: "acme-prod",
    sql: `SELECT a.name || ', ' || m.name AS monitor,
       sum(r.failures)::float / sum(r.checks) AS "failed checks"
FROM app.check_rollups r
JOIN app.monitors m ON m.id = r.monitor_id
JOIN app.accounts a ON a.id = m.account_id
WHERE r.day > date '2026-10-01'
GROUP BY m.id, a.name
HAVING sum(r.checks) > 1000
ORDER BY "failed checks" DESC
LIMIT 6`,
    type: "bar",
    x: "monitor",
    y: ["failed checks"],
    horizontal: true,
    columns: [{ column: "failed checks", format: share }],
  },
  {
    id: "alerts-by-channel",
    title: "Alerts by channel",
    connection: "acme-prod",
    sql: `SELECT channel, count(*) AS alerts
FROM app.alerts
GROUP BY channel
ORDER BY alerts DESC`,
    type: "doughnut",
    x: "channel",
    y: ["alerts"],
  },
  {
    id: "open-incidents",
    title: "Open incidents by region",
    connection: "acme-prod",
    sql: `SELECT region, severity, count(*) AS open
FROM app.open_incidents
GROUP BY region, severity
ORDER BY severity, sum(count(*)) OVER (PARTITION BY region) DESC, region`,
    type: "bar",
    x: "region",
    y: ["open"],
    series: "severity",
    stacked: true,
    horizontal: true,
  },
  {
    id: "monitors-by-kind",
    title: "Monitors by kind",
    connection: "acme-prod",
    sql: `SELECT kind, count(*) AS monitors
FROM app.monitors
GROUP BY kind
ORDER BY monitors DESC`,
    type: "pie",
    x: "kind",
    y: ["monitors"],
  },
  {
    id: "failed-payments",
    title: "Payment failure rate",
    connection: "acme-prod",
    sql: `SELECT method, count(*) FILTER (WHERE status = 'failed')::float / count(*) AS failed
FROM billing.payments
GROUP BY method
ORDER BY failed DESC`,
    type: "polarArea",
    x: "method",
    y: ["failed"],
    columns: [{ column: "failed", format: { style: "percent", decimals: 0 } }],
    leftAxis: { max: 0.09 },
  },
  {
    id: "latency-then-and-now",
    title: "p95 by region, then and now",
    connection: "acme-prod",
    sql: `SELECT region,
       round(avg(p95_ms) FILTER (WHERE day BETWEEN '2026-09-14' AND '2026-09-20')) AS "Sep 14-20",
       round(avg(p95_ms) FILTER (WHERE day BETWEEN '2026-10-25' AND '2026-10-31')) AS "Oct 25-31"
FROM app.region_daily
GROUP BY region
ORDER BY region`,
    type: "radar",
    x: "region",
    y: ["Sep 14-20", "Oct 25-31"],
  },
  {
    id: "latency-and-failures",
    title: "Latency and failed checks",
    connection: "acme-prod",
    sql: `SELECT p95_ms,
       failures::float / checks AS failed,
       CASE WHEN region = 'eu-west' THEN region ELSE 'other regions' END AS region
FROM app.region_daily
ORDER BY region <> 'eu-west', day`,
    type: "scatter",
    x: "p95_ms",
    y: ["failed"],
    series: "region",
    columns: [{ column: "failed", format: share }],
  },
  {
    id: "cohort-retention",
    title: "Retention by signup cohort",
    connection: "acme-prod",
    sql: `SELECT (date '2026-11-01' - cohort) / 30 AS "months since signup",
       round(100.0 * count(*) FILTER (WHERE churned_at IS NULL) / count(*), 1) AS retained,
       count(*) AS signups
FROM (
  SELECT date_trunc('month', created_at)::date AS cohort, churned_at
  FROM app.accounts
  WHERE created_at < date '2026-08-01'
) cohorts
GROUP BY cohort
ORDER BY cohort`,
    type: "bubble",
    x: "months since signup",
    y: ["retained"],
    size: "signups",
    columns: [{ column: "retained", format: { style: "unit", unit: "percent", decimals: 0 } }],
    xAxis: { min: 0, max: 25 },
    leftAxis: { min: 40, max: 100 },
  },
];

export const dashboards: Dashboard[] = [
  {
    id: "company-pulse",
    title: "Company pulse",
    connection: "acme-prod",
    tiles: [
      { chart: "mrr-by-plan", size: "wide" },
      { chart: "accounts-by-plan" },
      { chart: "signups-and-churn" },
      { chart: "uptime-by-region", size: "wide" },
      { chart: "incidents-weekly" },
      { chart: "overdue-by-age" },
    ],
  },
  {
    id: "reliability",
    title: "Reliability",
    connection: "acme-prod",
    tiles: [
      { chart: "p95-by-region", size: "wide" },
      { chart: "incidents-by-severity", size: "wide" },
      { chart: "least-reliable-monitors", size: "wide" },
      { chart: "alerts-by-channel" },
      { chart: "open-incidents" },
    ],
  },
  {
    id: "monthly-review",
    title: "Monthly review",
    connection: "acme-prod",
    tiles: [
      { chart: "mrr-by-plan", size: "wide" },
      { chart: "p95-by-region", size: "wide" },
      { chart: "incidents-by-severity" },
      { chart: "accounts-by-plan" },
      { chart: "monitors-by-kind" },
      { chart: "failed-payments" },
      { chart: "cohort-retention", size: "wide" },
      { chart: "latency-and-failures" },
      { chart: "latency-then-and-now" },
    ],
  },
];
