// The demo's small MongoDB and Redis seeds, about the same accounts as the PostgreSQL database: demo.ts reads a few
// of its customers and hands them here. Every value comes from noise, an md5 of a fixed key, so a reload writes
// the same documents and keys.
import { createHash } from "node:crypto";

export type Account = {
  id: number;
  name: string;
  slug: string;
  plan: string;
  users: { id: number; name: string; email: string; role: string }[];
  monitors: { id: number; name: string; kind: string; region: string; url: string }[];
};

const END = Date.UTC(2026, 9, 31, 23, 40);
const WINDOW = END / 60_000;
const REGIONS = ["us-east", "us-west", "eu-west", "eu-central", "ap-south", "ap-northeast"];

function hex(key: string): string {
  return createHash("md5").update(key).digest("hex");
}

function noise(key: string): number {
  return parseInt(hex(key).slice(0, 8), 16) / 2 ** 32;
}

function pick<T>(choices: readonly T[], key: string): T {
  return choices[Math.floor(noise(key) * choices.length)]!;
}

function whole(key: string, from: number, to: number): number {
  return from + Math.floor(noise(key) * (to - from + 1));
}

function date(at: number) {
  return { $date: new Date(at).toISOString().replace(".000Z", "Z") };
}

function objectId(at: number, key: string) {
  return { $oid: Math.floor(at / 1000).toString(16) + hex(key).slice(0, 16) };
}

function address(key: string): string {
  return `203.0.113.${whole(key, 1, 254)}`;
}

function events(accounts: Account[]) {
  return Array.from({ length: 240 }, (_, i) => {
    const key = `event ${i}`;
    const at = END - (239 - i) * 660_000 - whole(key, 0, 600) * 1000;
    const account = pick(accounts, `${key} account`);
    const user = pick(account.users, `${key} user`);
    const monitor = pick(account.monitors, `${key} monitor`);
    const incident = whole(`${key} incident`, 9200, 9750);
    const system = { type: "system", service: "prober" };
    const person = { type: "user", id: user.id, email: user.email };
    const [name, actor, payload] = pick(
      [
        [
          "check.failed",
          system,
          {
            error: pick(
              [
                "upstream timed out",
                "connection refused",
                "HTTP 502",
                "HTTP 503",
                "TLS handshake failed",
              ],
              `${key} error`,
            ),
            latency_ms: whole(`${key} latency`, 1800, 9900),
            attempt: whole(`${key} attempt`, 1, 3),
            probe: { region: monitor.region, ip: address(`${key} probe`) },
          },
        ],
        [
          "check.recovered",
          system,
          {
            status: monitor.kind === "http" ? 200 : "open",
            latency_ms: whole(`${key} latency`, 40, 320),
            downtime_seconds: whole(`${key} downtime`, 30, 2400),
          },
        ],
        [
          "incident.opened",
          system,
          {
            incident_id: incident,
            severity: pick(["minor", "minor", "major", "critical"], `${key} severity`),
            cause: pick(
              ["HTTP 502 from upstream", "Connection timed out", "Response time above threshold"],
              `${key} cause`,
            ),
          },
        ],
        [
          "incident.resolved",
          person,
          {
            incident_id: incident,
            duration_seconds: whole(`${key} duration`, 90, 14_000),
            postmortem: null,
          },
        ],
        [
          "alert.sent",
          { type: "system", service: "notifier" },
          {
            incident_id: incident,
            channel: pick(["slack", "pagerduty", "email", "sms"], `${key} channel`),
            target: pick(["#ops-alerts", "#incidents", "on-call primary"], `${key} target`),
          },
        ],
        [
          "monitor.updated",
          person,
          {
            changes: {
              interval_seconds: { from: 60, to: 30 },
              regions: { added: [pick(REGIONS, `${key} region`)] },
            },
          },
        ],
        [
          "user.signed_in",
          person,
          {
            method: pick(["password", "sso", "passkey"], `${key} method`),
            ip: address(`${key} ip`),
            device: pick(
              [
                { browser: "Chrome 141", os: "macOS" },
                { browser: "Firefox 144", os: "Linux" },
                { browser: "Safari 19", os: "iOS" },
                { browser: "Edge 141", os: "Windows" },
              ],
              `${key} device`,
            ),
          },
        ],
      ] as const,
      `${key} name`,
    );
    return {
      _id: objectId(at, key),
      name,
      account: { id: account.id, slug: account.slug, plan: account.plan },
      payload,
      actor,
      // A sign-in is about no monitor: the field is absent, which the grid shows apart from null.
      ...(name === "user.signed_in"
        ? {}
        : { monitor: { id: monitor.id, name: monitor.name, region: monitor.region } }),
      tags: [account.plan, ...(name === "user.signed_in" ? [] : [monitor.kind, monitor.region])],
      occurred_at: date(at),
    };
  });
}

function auditLog(accounts: Account[]) {
  return Array.from({ length: 120 }, (_, i) => {
    const key = `audit ${i}`;
    const at = END - (119 - i) * 5_400_000 - whole(key, 0, 3000) * 1000;
    const account = pick(accounts, `${key} account`);
    const user = pick(account.users, `${key} user`);
    const monitor = pick(account.monitors, `${key} monitor`);
    const prefix = `ak_live_${hex(`${key} api key`).slice(0, 8)}`;
    const [action, target, changes, request] = pick(
      [
        [
          "monitor.updated",
          { type: "monitor", id: monitor.id, label: monitor.name },
          [{ field: "interval_seconds", from: 60, to: 30 }],
          { method: "PATCH", path: `/v1/monitors/${monitor.id}` },
        ],
        [
          "monitor.paused",
          { type: "monitor", id: monitor.id, label: monitor.name },
          [{ field: "paused", from: false, to: true }],
          { method: "POST", path: `/v1/monitors/${monitor.id}/pause` },
        ],
        [
          "api_key.revoked",
          { type: "api_key", id: prefix, label: "Terraform" },
          [{ field: "revoked_at", from: null, to: date(at) }],
          { method: "DELETE", path: `/v1/api-keys/${prefix}` },
        ],
        [
          "user.role_changed",
          { type: "user", id: user.id, label: user.email },
          [{ field: "role", from: "member", to: "admin" }],
          { method: "PATCH", path: `/v1/users/${user.id}` },
        ],
        [
          "billing.plan_changed",
          { type: "account", id: account.id, label: account.name },
          [
            { field: "plan", from: "team", to: account.plan },
            { field: "seats", from: 5, to: whole(`${key} seats`, 6, 40) },
          ],
          { method: "POST", path: "/v1/billing/subscription" },
        ],
      ] as const,
      `${key} action`,
    );
    return {
      _id: objectId(at, key),
      at: date(at),
      account: account.slug,
      actor: { id: user.id, email: user.email, ip: address(`${key} ip`) },
      action,
      target,
      changes,
      request: { id: `req_${hex(`${key} request`).slice(0, 12)}`, ...request },
    };
  });
}

function statusPages(accounts: Account[]) {
  return accounts.map((account) => ({
    _id: account.slug,
    title: `${account.name} Status`,
    host: `status.${account.slug}.example.com`,
    published: noise(`page ${account.id} published`) < 0.85,
    theme: {
      mode: pick(["light", "dark", "auto"], `page ${account.id} mode`),
      accent: `#${hex(`page ${account.id} accent`).slice(0, 6)}`,
    },
    components: account.monitors.slice(0, 5).map((monitor) => ({
      name: monitor.name,
      status: pick(
        ["operational", "operational", "operational", "operational", "degraded"],
        `page ${monitor.id} status`,
      ),
    })),
    subscribers: whole(`page ${account.id} subscribers`, 12, 900),
    updated_at: date(END - whole(`page ${account.id} updated`, 0, 2_000_000) * 1000),
  }));
}

function webhookDeliveries(accounts: Account[]) {
  return Array.from({ length: 160 }, (_, i) => {
    const key = `delivery ${i}`;
    const at = END - (159 - i) * 900_000 - whole(key, 0, 800) * 1000;
    const account = pick(accounts, `${key} account`);
    const failed = noise(`${key} failed`) < 0.12;
    return {
      _id: objectId(at, key),
      endpoint: `https://hooks.${account.slug}.example.com/acme`,
      event: pick(
        ["incident.opened", "incident.resolved", "check.failed", "monitor.paused"],
        `${key} event`,
      ),
      attempt: failed ? whole(`${key} attempt`, 2, 5) : 1,
      response: failed
        ? { status: pick([500, 502, 504], `${key} status`), ms: whole(`${key} ms`, 3000, 10_000) }
        : { status: 200, ms: whole(`${key} ms`, 60, 480) },
      delivered_at: failed ? null : date(at),
    };
  });
}

// mongosh's text, run inside demo.ts's script, which has made the handle acme.
export function mongoScript(accounts: Account[]): string {
  const collections = {
    events: events(accounts),
    audit_log: auditLog(accounts),
    status_pages: statusPages(accounts),
    webhook_deliveries: webhookDeliveries(accounts),
  };
  return `
    for (const [name, documents] of Object.entries(EJSON.parse(${JSON.stringify(JSON.stringify(collections))}))) {
      acme.getCollection(name).insertMany(documents);
    }
    acme.events.createIndex({ "account.id": 1, occurred_at: -1 });
    acme.events.createIndex({ name: 1 });
    acme.audit_log.createIndex({ at: -1 });
    acme.webhook_deliveries.createIndex({ delivered_at: -1 });
  `;
}

function quoted(value: unknown): string {
  const text = typeof value === "string" ? value : JSON.stringify(value);
  return `"${text.replaceAll("\\", "\\\\").replaceAll('"', '\\"')}"`;
}

type Key = { key: string; make: string[]; seconds?: number };

function redisKeys(accounts: Account[]): Key[] {
  const [first, ...rest] = accounts as [Account, ...Account[]];
  const people = accounts.flatMap((account) =>
    account.users.slice(0, 1).map((user) => ({ account, user })),
  );
  return [
    ...first.monitors.slice(0, 2).map((monitor) => ({
      key: `cache:monitor:${monitor.id}`,
      make: [
        `SET cache:monitor:${monitor.id} ${quoted({
          status: noise(`cache ${monitor.id}`) < 0.8 ? "up" : "down",
          p95_ms: whole(`cache ${monitor.id} p95`, 90, 640),
          region: monitor.region,
          checked_at: new Date(END - whole(`cache ${monitor.id} at`, 0, 50) * 1000).toISOString(),
        })}`,
      ],
      seconds: 3600,
    })),
    ...accounts.slice(0, 1).map((account) => ({
      key: `cache:page:${account.id}`,
      make: [
        `SET cache:page:${account.id} ${quoted({
          title: `${account.name} Status`,
          overall: "operational",
          components: account.monitors.length,
        })}`,
      ],
      seconds: 3600,
    })),
    {
      key: "config:feature-flags",
      make: [
        "HSET config:feature-flags incident_timeline on status_page_v2 on sso_enforced off bulk_import beta maintenance_windows on",
      ],
    },
    {
      key: "leaderboard:uptime",
      make: [
        `ZADD leaderboard:uptime ${accounts
          .slice(0, 8)
          .map(
            (account) =>
              `${(99.5 + noise(`uptime ${account.id}`) * 0.499).toFixed(3)} ${account.slug}`,
          )
          .join(" ")}`,
      ],
    },
    { key: "lock:nightly-rollup", make: ["SET lock:nightly-rollup worker-7f3a"], seconds: 3600 },
    {
      key: "queue:alerts",
      make: [
        `RPUSH queue:alerts ${rest
          .slice(0, 5)
          .map(
            (account, i) =>
              `incident:${9740 + i * 3}:${pick(["slack", "pagerduty", "email"], `queued ${account.id}`)}`,
          )
          .join(" ")}`,
      ],
    },
    ...accounts.slice(0, 2).map((account) => ({
      key: `ratelimit:${account.id}:${WINDOW}`,
      make: [`SET ratelimit:${account.id}:${WINDOW} ${whole(`ratelimit ${account.id}`, 40, 4800)}`],
      seconds: 3600,
    })),
    { key: "regions:active", make: [`SADD regions:active ${REGIONS.join(" ")}`] },
    ...people.slice(0, 3).map(({ account, user }) => {
      const key = `session:${hex(`session ${user.id}`).slice(0, 12)}`;
      return {
        key,
        make: [
          `HSET ${key} user_id ${user.id} email ${user.email} account ${account.slug} role ${user.role} ip ${address(key)}`,
        ],
        seconds: 86_400,
      };
    }),
    {
      key: "stats:checks:20261031",
      make: [
        `HSET stats:checks:20261031 ${REGIONS.map((region) => `${region} ${whole(`checks ${region}`, 900_000, 4_200_000)}`).join(" ")}`,
      ],
    },
    {
      key: "stream:incidents",
      make: rest.slice(0, 4).map((account, i) => {
        const monitor = account.monitors[0]!;
        return `XADD stream:incidents ${END - (4 - i) * 1_260_000}-0 account ${account.slug} monitor ${quoted(monitor.name)} region ${monitor.region} state ${i % 2 === 0 ? "opened" : "resolved"}`;
      }),
    },
  ];
}

export function redisCommands(accounts: Account[]): string[] {
  return redisKeys(accounts).flatMap((key) => key.make);
}

export function redisExpiries(accounts: Account[]): string[] {
  return redisKeys(accounts).flatMap(({ key, seconds }) =>
    seconds === undefined ? [] : [`EXPIRE ${key} ${seconds}`],
  );
}
