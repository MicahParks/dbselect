import { execFile } from "node:child_process";
import { join } from "node:path";
import { promisify } from "node:util";

/**
 * redisKeys are logical database 1's keys on Redis and on Valkey, the database emptied first: a key of each type, a
 * hash a customer, and one key with a TTL, which the specs browse and query, and the edit: keys, which Redis's spec
 * changes, inserting edit:new.
 */
const redisKeys = [
  "FLUSHDB",
  "SET note:1 hello",
  "SET session:1 signed-in EX 3600",
  ...["Ada", "Grace", "Linus"].map(
    (name, i) => `HSET customer:${i + 1} name ${name} email ${name.toLowerCase()}@example.com`,
  ),
  "RPUSH queue first second third",
  "SADD tags red green blue",
  "ZADD scores 1 alice 2 bob 3 carol",
  "SET edit:string before",
  "HSET edit:hash plan free seats 1",
  "SET edit:ttl lasting",
  "SET edit:doomed gone",
];

/**
 * seedRedis writes redisKeys through the app's own Redis engine (dev/seed), a command a line, as its query editor
 * parts them: Node has no Redis client the specs use.
 */
export async function seedRedis(url: string) {
  const run = promisify(execFile)("go", ["run", "./dev/seed", url], {
    cwd: join(import.meta.dirname, "..", ".."),
  });
  run.child.stdin?.end(redisKeys.join("\n"));
  await run;
}
