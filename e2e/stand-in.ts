import { createPrivateKey, sign } from "node:crypto";
import { createServer } from "node:http";

import { create, type JsonValue, toBinary, toJson } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { connectNodeAdapter } from "@connectrpc/connect-node";

import {
  CreateCrashReportRequestSchema,
  CreateSupportMessageRequestSchema,
  CreateUsageReportRequestSchema,
  ReportService,
} from "../frontend/app/gen/dbselect/report/v1/report_service_pb";
import { ManifestSchema, type NoteKind } from "../frontend/app/gen/dbselect/release/v1/release_pb";

/** A StandInSite is one server's path on the stand-in, so each server's specs see only what it sent. */
const standInSites = ["app", "config", "charts", "reporting"] as const;
export type StandInSite = (typeof standInSites)[number];

/**
 * An Answer is how the stand-in answers the site's three calls: taken, a 503, a refusal in the site's words, or
 * the connection dropped as a site that is down drops it.
 */
export type Answer = "ok" | "unavailable" | "refuse" | "down";

/** A Received is a call that reached the stand-in, decoded by the generated TypeScript, and how it was answered. */
export type Received = { method: string; request: JsonValue; answer: Answer };

/** A Release is one version of the list of versions the stand-in serves, released at an RFC 3339 time. */
export type Release = {
  version: string;
  releaseTime: string;
  summary?: string;
  notes?: { kind: NoteKind; text: string }[];
};

type Site = { answer: Answer; refusal: string; received: Received[]; releases: Release[] };

/**
 * devReleaseSeed is the site's development release seed, whose public half `just build` gives every build but a
 * release: a list of versions it signs verifies in a dev build alone.
 */
const devReleaseSeed = "eup5jzqvC7eKW6d2WAS5uHycCkAO6kyqGcw4A6DwfMw=";

/** signReleases is releases, newest first, as the site serves its list of versions. */
function signReleases(releases: Release[]): string {
  const key = createPrivateKey({
    key: Buffer.concat([
      Buffer.from("302e020100300506032b657004220420", "hex"),
      Buffer.from(devReleaseSeed, "base64"),
    ]),
    format: "der",
    type: "pkcs8",
  });
  const payload = Buffer.from(
    toBinary(
      ManifestSchema,
      create(ManifestSchema, {
        releases: releases.map((r) => ({
          version: r.version,
          releaseTime: timestampFromDate(new Date(r.releaseTime)),
          summary: r.summary,
          notes: r.notes,
        })),
      }),
    ),
  );
  const prefix = "DBSELECT-RELEASE-1.";
  const signature = sign(null, Buffer.concat([Buffer.from(prefix), payload]), key);
  return `${prefix}${payload.toString("base64url")}.${signature.toString("base64url")}`;
}

/**
 * startStandIn serves dbselect.app's ReportService and its list of versions, /api/releases, for the e2e servers,
 * each at its own -site (http://localhost:<port>/<site>/api), and its control at /stand-in/<site>: GET what it
 * received, POST {answer, refusal, releases} how to answer, DELETE to take everything and forget it. With no
 * releases the list is a 404, as the site's is before its first release. It resolves to its close.
 */
export async function startStandIn(port: number): Promise<() => Promise<void>> {
  const sites = new Map<StandInSite, Site>(
    standInSites.map((name) => [name, { answer: "ok", refusal: "", received: [], releases: [] }]),
  );
  const adapters = new Map(
    standInSites.map((name) => {
      const site = sites.get(name)!;
      const take = (method: string, request: JsonValue) => {
        site.received.push({ method, request, answer: site.answer });
        if (site.answer === "refuse") throw new ConnectError(site.refusal, Code.InvalidArgument);
      };
      return [
        name,
        connectNodeAdapter({
          requestPathPrefix: `/${name}/api`,
          routes: (router) =>
            router.service(ReportService, {
              createCrashReport(req) {
                take("CreateCrashReport", toJson(CreateCrashReportRequestSchema, req));
                return { name: `crashReports/${req.crashReportId}` };
              },
              createUsageReport(req) {
                take("CreateUsageReport", toJson(CreateUsageReportRequestSchema, req));
                return {};
              },
              createSupportMessage(req) {
                take("CreateSupportMessage", toJson(CreateSupportMessageRequestSchema, req));
                return {
                  name: `supportMessages/${req.supportMessageId}`,
                  identified: req.licenseKey !== "",
                };
              },
            }),
        }),
      ] as const;
    }),
  );

  const server = createServer(async (req, res) => {
    const [, first, name] = (req.url ?? "").split("/") as [string, string, StandInSite];
    if (first === "stand-in" && sites.has(name)) {
      const site = sites.get(name)!;
      if (req.method === "POST") {
        let body = "";
        for await (const chunk of req) body += chunk;
        Object.assign(site, JSON.parse(body) as Partial<Site>);
      } else if (req.method === "DELETE") {
        Object.assign(site, { answer: "ok", refusal: "", received: [], releases: [] });
      }
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ received: site.received }));
      return;
    }
    const site = sites.get(first as StandInSite);
    const adapter = adapters.get(first as StandInSite);
    if (!site || !adapter) {
      res.writeHead(404).end();
      return;
    }
    if (site.answer === "down") {
      req.socket.destroy();
      return;
    }
    if (req.method === "GET" && req.url?.split("?")[0] === `/${first}/api/releases`) {
      site.received.push({
        method: "GetReleases",
        request: {
          url: req.url,
          userAgent: req.headers["user-agent"] ?? "",
          cookie: req.headers.cookie ?? "",
        },
        answer: site.answer,
      });
    }
    if (site.answer === "unavailable") {
      res.writeHead(503, { "content-type": "text/plain" }).end("dbselect.app is down");
      return;
    }
    if (req.method === "GET" && req.url === `/${first}/api/releases`) {
      if (site.releases.length === 0)
        res.writeHead(404, { "content-type": "text/plain" }).end("404 page not found");
      else res.writeHead(200, { "content-type": "text/plain" }).end(signReleases(site.releases));
      return;
    }
    adapter(req, res);
  });
  await new Promise<void>((done, fail) => {
    server.once("error", fail);
    server.listen(port, "localhost", done);
  });
  return () =>
    new Promise<void>((done) => {
      server.closeAllConnections();
      server.close(() => done());
    });
}
