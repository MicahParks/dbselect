// Loads the demo, Acme Inc's uptime-monitoring product, into the compose databases: demo.sql into the PostgreSQL
// database acme; acme_staging, its staging server's database for the schema compare, as a copy of acme that
// demo-staging.sql takes a release ahead; a database for each region, as a copy demo-region.sql cuts down to it; and seeds.ts's documents and keys, drawn from acme, into MongoDB and
// Redis. Each is loaded only when missing or when its source's hash changed, and only over what carries this
// script's mark.
import { execFile } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import pg from "pg";
import { type Account, mongoScript, redisCommands, redisExpiries } from "./seeds.ts";

const MARK = "dbselect just shots";
const ADMIN = "postgres://dbselect:dbselect@localhost:5433/postgres";

export const POSTGRES = {
  host: "localhost",
  port: 5433,
  database: "acme",
  username: "acme",
  password: "acme",
};
export const MONGODB = { ...POSTGRES, port: 27018 };
// Logical database 2: the e2e specs fill 1 and the Go suites 9.
export const REDIS = { ...POSTGRES, port: 6380, database: "2" };
// The staging server's database, on the same PostgreSQL: acme's copy, its app schema a release ahead.
export const STAGING = "acme_staging";
// The regions' databases, copies of acme that each keep its own region's accounts.
export const REGIONS = ["acme_ap", "acme_eu", "acme_us"];

// The mark is a key a real keyspace would hold, since the picture of the keys shows it.
const REDIS_MARK = "deploy:revision";

function hashOf(text: string): string {
  return createHash("sha256").update(text).digest("hex").slice(0, 12);
}

export function owner(application = "just shots", database = POSTGRES.database) {
  return new pg.Client({
    host: POSTGRES.host,
    port: POSTGRES.port,
    database,
    user: POSTGRES.username,
    password: POSTGRES.password,
    application_name: application,
  });
}

// Runs statements in one of the demo's databases as the server's superuser: what its owner, acme, may not do.
export async function asSuperuser(database: string, ...statements: string[]) {
  const client = new pg.Client({ connectionString: ADMIN.replace(/postgres$/, database) });
  await client.connect();
  try {
    for (const statement of statements) await client.query(statement);
  } finally {
    await client.end();
  }
}

async function stateOf(admin: pg.Client, database: string) {
  const found = await admin.query<{
    mark: string | null;
    sessions: string;
    clients: string | null;
  }>(
    `SELECT shobj_description(d.oid, 'pg_database') AS mark,
            (SELECT count(*) FROM pg_stat_activity a WHERE a.datname = d.datname) AS sessions,
            (SELECT string_agg(DISTINCT a.application_name, ', ') FROM pg_stat_activity a WHERE a.datname = d.datname) AS clients
     FROM pg_database d WHERE d.datname = $1`,
    [database],
  );
  return found.rows[0];
}

// A database of the demo, loaded from a file of SQL into a new database, or into a copy of a template database, so
// the file holds only how the copy differs. A copy's mark covers its template's, so it is made again whenever the
// template is.
async function loadPostgres(admin: pg.Client, database: string, file: string, template?: string) {
  const { username, password } = POSTGRES;
  const sql = readFileSync(fileURLToPath(new URL(`./${file}`, import.meta.url)), "utf8");
  const from = template === undefined ? undefined : await stateOf(admin, template);
  const mark = `${MARK} ${hashOf((from?.mark ?? "") + sql)}`;
  const existing = await stateOf(admin, database);
  if (existing) {
    if (existing.mark === mark) return;
    if (!existing.mark?.startsWith(MARK)) {
      throw new Error(
        `the database ${database} at ${POSTGRES.host}:${POSTGRES.port} is not this script's: it is not commented "${MARK}"`,
      );
    }
    if (existing.sessions !== "0") {
      throw new Error(
        `${file} changed, and the database ${database} is open in ${existing.sessions} sessions (${existing.clients}): a reload would drop it under them. Rerun once they have closed`,
      );
    }
  }
  if (from && from.sessions !== "0") {
    throw new Error(
      `${file} or ${template} changed, and ${template}, which ${database} is a copy of, is open in ${from.sessions} sessions (${from.clients}): PostgreSQL copies no database in use. Rerun once they have closed`,
    );
  }
  if (existing) await admin.query(`DROP DATABASE ${database}`);
  const role = await admin.query("SELECT FROM pg_roles WHERE rolname = $1", [username]);
  if (role.rows.length === 0) {
    await admin.query(`CREATE ROLE ${username} LOGIN PASSWORD '${password}'`);
  }
  const copy = template === undefined ? "" : ` TEMPLATE ${template}`;
  await admin.query(`CREATE DATABASE ${database} OWNER ${username}${copy}`);
  await admin.query(`COMMENT ON DATABASE ${database} IS '${MARK} loading'`);
  const client = owner(undefined, database);
  await client.connect();
  try {
    await client.query(sql);
    // A copy is cut down from its template's size: rewritten, its tables are as large as the rows they keep.
    await client.query(template === undefined ? "VACUUM (ANALYZE)" : "VACUUM (FULL, ANALYZE)");
  } finally {
    await client.end();
  }
  await admin.query(`COMMENT ON DATABASE ${database} IS '${mark}'`);
}

async function accounts(): Promise<Account[]> {
  const client = owner();
  await client.connect();
  try {
    const { rows } = await client.query<Account>(
      `SELECT a.id::int, a.name, a.slug, lower(p.plan) AS plan,
              (SELECT json_agg(json_build_object('id', u.id, 'name', u.name, 'email', u.email, 'role', u.role) ORDER BY u.id)
               FROM app.users u WHERE u.account_id = a.id) AS users,
              (SELECT json_agg(json_build_object('id', m.id, 'name', m.name, 'kind', m.kind, 'region', m.region, 'url', m.url) ORDER BY m.id)
               FROM app.monitors m WHERE m.account_id = a.id AND m.kind <> 'cron') AS monitors
       FROM app.accounts a
       JOIN billing.account_plans p ON p.account_id = a.id
       WHERE p.plan IN ('Team', 'Business', 'Enterprise')
       ORDER BY a.id LIMIT 12`,
    );
    return rows;
  } finally {
    await client.end();
  }
}

async function inContainer(root: string, service: string, command: string[], input: string) {
  const run = promisify(execFile)(
    "docker",
    ["compose", "-f", join(root, "docker-compose.yml"), "exec", "-T", service, ...command],
    { maxBuffer: 16 * 1024 * 1024 },
  );
  run.child.stdin?.end(input);
  try {
    return (await run).stdout;
  } catch (cause) {
    throw new Error(
      `the compose service ${service} did not take its seed: is it up? Run \`just db mongodb,redis\` in ${root}`,
      { cause },
    );
  }
}

async function loadMongo(root: string, seed: Account[]) {
  const { database, username } = MONGODB;
  const mongosh = (script: string) =>
    inContainer(
      root,
      "mongodb",
      [
        "mongosh",
        "--quiet",
        "--port",
        String(MONGODB.port),
        "-u",
        "dbselect",
        "-p",
        "dbselect",
        "--authenticationDatabase",
        "admin",
        "--file",
        "/dev/stdin",
      ],
      script,
    );
  const body = mongoScript(seed);
  const hash = hashOf(body);
  const state = JSON.parse(
    await mongosh(
      `print(EJSON.stringify({
         held: db.getSiblingDB("admin").getUser("${username}")?.customData ?? {},
         exists: db.getMongo().getDBNames().includes("${database}"),
       }));`,
    ),
  ) as { held: { mark?: string; hash?: string }; exists: boolean };
  if (state.held.mark === MARK && state.held.hash === hash) return;
  if (state.exists && state.held.mark !== MARK) {
    throw new Error(
      `the MongoDB database ${database} at ${MONGODB.host}:${MONGODB.port} is not this script's: its user ${username} is not marked "${MARK}"`,
    );
  }
  await mongosh(`
    const admin = db.getSiblingDB("admin");
    const acme = db.getSiblingDB("${database}");
    acme.dropDatabase();
    if (admin.getUser("${username}")) admin.dropUser("${username}");
    admin.createUser({
      user: "${username}",
      pwd: "${MONGODB.password}",
      roles: [{ role: "readWrite", db: "${database}" }],
      customData: { mark: "${MARK}", hash: "loading" },
    });
    ${body}
    admin.runCommand({ fsync: 1 });
    admin.updateUser("${username}", { customData: { mark: "${MARK}", hash: "${hash}" } });
  `);
}

async function loadRedis(root: string, seed: Account[]) {
  const cli = async (commands: string[]) =>
    inContainer(
      root,
      "redis",
      [
        "redis-cli",
        "--user",
        "dbselect",
        "--pass",
        "dbselect",
        "--no-auth-warning",
        "-n",
        REDIS.database,
      ],
      commands.join("\n") + "\n",
    );
  const keys = redisCommands(seed);
  const hash = hashOf(keys.join("\n"));
  // Redis keeps nothing across a restart, its ACL users included, so the login is made on every run.
  const [, mark, size] = (
    await cli([
      `ACL SETUSER ${REDIS.username} on >${REDIS.password} ~* &* +@all`,
      "ECHO mark",
      `GET ${REDIS_MARK}`,
      "ECHO size",
      "DBSIZE",
    ])
  ).match(/^mark\n(.*)\nsize\n(\d+)$/m) ?? ["", "", ""];
  if (mark === "" && size !== "0") {
    throw new Error(
      `logical database ${REDIS.database} of the Redis at ${REDIS.host}:${REDIS.port} holds ${size} keys that are not this script's: it has no ${REDIS_MARK}`,
    );
  }
  // A key with a time to live is gone once it runs out, and EXPIRE cannot bring it back: the keyspace is written
  // again every run, so no shot finds one missing.
  await cli(["FLUSHDB", ...keys, `SET ${REDIS_MARK} ${hash}`, ...redisExpiries(seed)]);
}

// loadDemo answers what ends the run's hold on the demo: a session open on the database for as long as the run
// lasts, since a run that finds one refuses to reload the database under it.
export async function loadDemo(root: string, run: string): Promise<() => Promise<void>> {
  const admin = new pg.Client({ connectionString: ADMIN });
  try {
    await admin.connect();
  } catch (cause) {
    throw new Error(
      `no PostgreSQL at ${POSTGRES.host}:${POSTGRES.port}: run \`just db\` in ${root}`,
      {
        cause,
      },
    );
  }
  try {
    // One run at a time checks and loads: runs side by side would each find the demo missing and load it.
    await admin.query("SELECT pg_advisory_lock(hashtext($1))", [MARK]);
    await loadPostgres(admin, POSTGRES.database, "demo.sql");
    for (const database of [STAGING, ...REGIONS]) {
      const file = database === STAGING ? "demo-staging.sql" : "demo-region.sql";
      await loadPostgres(admin, database, file, POSTGRES.database);
    }
    const seed = await accounts();
    await loadMongo(root, seed);
    await loadRedis(root, seed);
    const holds = [POSTGRES.database, STAGING, ...REGIONS].map((database) =>
      owner(`just shots ${run}`, database),
    );
    for (const hold of holds) await hold.connect();
    return async () => {
      for (const hold of holds) await hold.end();
    };
  } finally {
    await admin.end();
  }
}
