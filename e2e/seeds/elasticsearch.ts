import { readFileSync } from "node:fs";
import { request as httpRequest } from "node:http";
import { request as httpsRequest } from "node:https";
import { join } from "node:path";

import { tlsDir } from "../playwright.config";
import { customers } from "./shared";

/**
 * searchCall sends one request of Elasticsearch's or OpenSearch's REST API, over HTTPS trusting the test CA, as the
 * URL's user. A status in ok passes as well as a success.
 */
function searchCall(url: string, method: string, path: string, body = "", ok: number[] = []) {
  const u = new URL(url);
  const https = u.protocol === "https:";
  const headers: Record<string, string> = {
    "Content-Type": path.includes("_bulk") ? "application/x-ndjson" : "application/json",
  };
  if (u.username) {
    const user = `${decodeURIComponent(u.username)}:${decodeURIComponent(u.password)}`;
    headers.Authorization = `Basic ${Buffer.from(user).toString("base64")}`;
  }
  const options = {
    method,
    host: u.hostname,
    port: u.port,
    path,
    headers,
    ...(https && { ca: readFileSync(join(tlsDir, "ca.pem")) }),
  };
  return new Promise<void>((resolve, reject) => {
    const req = (https ? httpsRequest : httpRequest)(options, (res) => {
      let answer = "";
      res.on("data", (chunk: Buffer) => (answer += chunk.toString()));
      res.on("end", () => {
        const status = res.statusCode ?? 0;
        if ((status >= 200 && status < 300) || ok.includes(status)) {
          resolve();
        } else {
          reject(new Error(`${method} ${path}: ${status} ${answer}`));
        }
      });
    });
    req.on("error", reject);
    req.end(body);
  });
}

/**
 * seedSearch makes the index Elasticsearch's and OpenSearch's specs browse, through the REST API: their SQL cannot
 * write. e2e_slow is what a statement runs over long enough to list and cancel: Elasticsearch's has a runtime field
 * that loops before each value; OpenSearch's SQL reads none, so its holds 12,000 numbers in eight segments, which one
 * search thread reads in turn, checking for a cancel before each.
 */
export async function seedSearch(url: string, openSearch: boolean) {
  await searchCall(url, "DELETE", "/e2e_customers,e2e_slow?ignore_unavailable=true");
  await searchCall(
    url,
    "PUT",
    "/e2e_customers",
    JSON.stringify({
      settings: { number_of_shards: 1 },
      mappings: {
        properties: {
          id: { type: "long" },
          name: { type: "keyword" },
          email: { type: "keyword" },
          note: { type: "keyword" },
          active: { type: "boolean" },
        },
      },
    }),
  );
  const docs = customers.flatMap((c, n) => [
    JSON.stringify({ index: { _id: String(n + 1) } }),
    JSON.stringify({ id: n + 1, ...c }),
  ]);
  await searchCall(url, "POST", "/e2e_customers/_bulk?refresh=true", docs.join("\n") + "\n");
  if (openSearch) {
    await searchCall(
      url,
      "PUT",
      "/e2e_slow",
      JSON.stringify({
        settings: { "index.search.concurrent_segment_search.mode": "none" },
        mappings: { properties: { n: { type: "long" } } },
      }),
    );
    for (let part = 0; part < 8; part++) {
      const rows = Array.from(
        { length: 1500 },
        (_, i) => `{"index":{}}\n{"n":${part * 1500 + i + 1}}`,
      );
      await searchCall(url, "POST", "/e2e_slow/_bulk?refresh=true", rows.join("\n") + "\n");
    }
    return;
  }
  const loop = "long x = 0; for (int i = 0; i < 900000; i++) { x += i; } emit(x);";
  await searchCall(
    url,
    "PUT",
    "/e2e_slow",
    JSON.stringify({ mappings: { runtime: { slow: { type: "long", script: { source: loop } } } } }),
  );
  const rows = Array.from({ length: 12000 }, () => '{"index":{}}\n{}').join("\n");
  await searchCall(url, "POST", "/e2e_slow/_bulk?refresh=true", rows + "\n");
}
