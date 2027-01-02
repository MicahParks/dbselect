import { Code, ConnectError } from "@connectrpc/connect";
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { QueryErrorSchema } from "~/gen/dbselect/v1/result_pb";

import { alteredTitle, stoppedTitle, unchangedTitle } from "./api";

describe("the title of a change that failed", () => {
  const cases: Record<string, { error: unknown; known: boolean }> = {
    "a refusal": { error: new ConnectError("no such column", Code.InvalidArgument), known: true },
    "a time limit": { error: new ConnectError("timed out", Code.DeadlineExceeded), known: true },
    "a connection lost before the commit": {
      error: new ConnectError("unexpected EOF", Code.Unavailable),
      known: true,
    },
    "a commit without an answer": {
      error: new ConnectError("the database did not answer the commit", Code.Unknown),
      known: false,
    },
    "a proxy that gave up": { error: new ConnectError("HTTP 504", Code.Unavailable), known: false },
    "a server that is gone": { error: ConnectError.from(new TypeError("fetch")), known: false },
    "an error of the page's": { error: new TypeError("fetch"), known: false },
  };
  for (const [name, { error, known }] of Object.entries(cases)) {
    it(name, () => {
      expect(unchangedTitle(error, " in staging")).toBe(
        known
          ? "Nothing was changed in staging"
          : "Whether anything was changed in staging is not known",
      );
      expect(stoppedTitle(error, "1 of 2 stay")).toBe(
        `1 of 2 stay. The next was ${known ? "refused" : "not answered"}`,
      );
    });
  }
});

describe("the title of a change to a table, by what of it stays", () => {
  const failed = (code: Code, applied: number) =>
    new ConnectError("refused", code, undefined, [
      { desc: QueryErrorSchema, value: create(QueryErrorSchema, { applied }) },
    ]);
  const cases: Record<string, { error: unknown; title: string }> = {
    "nothing stays": {
      error: failed(Code.InvalidArgument, 0),
      title: "Nothing was changed in staging",
    },
    "the new one stays beside the old": {
      error: failed(Code.InvalidArgument, 1),
      title: "pets was changed in part. The next statement was refused",
    },
    "the new one stays, and the old one may be gone": {
      error: failed(Code.Unknown, 1),
      title: "pets was changed in part. The next statement was not answered",
    },
    "something is gone": {
      error: failed(Code.DataLoss, 1),
      title: "pets may be without something that a change dropped",
    },
  };
  for (const [name, { error, title }] of Object.entries(cases)) {
    it(name, () => {
      expect(alteredTitle(error, "pets", " in staging")).toBe(title);
    });
  }
});
