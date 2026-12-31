import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DatabaseToolSchema } from "~/gen/dbselect/v1/database_tools_pb";
import { SettingsSchema } from "~/gen/dbselect/v1/settings_pb";
import { durationMs } from "~/lib/duration";
import { applied, blamed, canonical, differing, toolField, valuesOf, type Field } from "./fields";

const settings = create(SettingsSchema, {
  poolSize: 4,
  maxQueryRows: 10000,
  exactCountThreshold: 100000n,
  queryTimeout: { seconds: 120n },
});

const pool: Field = {
  kind: "number",
  key: "poolSize",
  label: "Connections per database",
  hint: "",
};
const timeout: Field = {
  kind: "duration",
  key: "queryTimeout",
  label: "Request timeout",
  hint: "",
};
const fields: Field[] = [
  pool,
  { kind: "number", key: "exactCountThreshold", label: "Exact count threshold", hint: "" },
  timeout,
];

describe("valuesOf", () => {
  it("shows each setting as its control holds it", () => {
    expect(valuesOf(fields, settings)).toEqual({
      poolSize: "4",
      exactCountThreshold: "100000",
      queryTimeout: "2m",
    });
  });
});

describe("canonical", () => {
  it.each([
    [timeout, "120s", "2m"],
    [timeout, " 90s ", "1m30s"],
    [timeout, "soon", "soon"],
    [timeout, "", ""],
    [pool, " 08 ", "8"],
    [pool, "many", "many"],
    [pool, "1.5", "1.5"],
  ])("writes %o's %j as %j", (field, typed, written) => {
    expect(canonical(field, typed)).toBe(written);
  });
});

describe("differing", () => {
  const saved = valuesOf(fields, settings);

  it("is nothing while the controls hold what is saved, however it is written", () => {
    expect(differing(fields, saved, saved)).toEqual([]);
    expect(differing(fields, { ...saved, queryTimeout: "120s", poolSize: "04" }, saved)).toEqual(
      [],
    );
  });

  it("names each setting whose control holds another value, one that cannot be read included", () => {
    expect(differing(fields, { ...saved, poolSize: "8", queryTimeout: "soon" }, saved)).toEqual([
      "poolSize",
      "queryTimeout",
    ]);
  });
});

describe("applied", () => {
  it("puts the controls' values into the settings and leaves the rest", () => {
    const result = applied(
      fields,
      { poolSize: " 8 ", exactCountThreshold: "0", queryTimeout: "90s" },
      settings,
    );
    expect(result.problems).toBeUndefined();
    const next = result.problems === undefined ? result.settings : settings;
    expect(next).toMatchObject({ poolSize: 8, exactCountThreshold: 0n, maxQueryRows: 10000 });
    expect(next.queryTimeout && durationMs(next.queryTimeout)).toBe(90_000);
    expect(settings.poolSize).toBe(4);
  });

  it("is what valuesOf showed when nothing was typed", () => {
    const result = applied(fields, valuesOf(fields, settings), settings);
    expect(result.problems === undefined && result.settings).toEqual(settings);
  });

  it.each([
    [{ poolSize: "many" }, { poolSize: "Connections per database must be a whole number." }],
    [{ poolSize: "" }, { poolSize: "Connections per database must be a whole number." }],
    [{ poolSize: "-1" }, { poolSize: "Connections per database must be a whole number." }],
    [{ poolSize: "1.5" }, { poolSize: "Connections per database must be a whole number." }],
    [
      { exactCountThreshold: "1e6" },
      { exactCountThreshold: "Exact count threshold must be a whole number." },
    ],
    [
      { queryTimeout: "30" },
      { queryTimeout: "Request timeout must be a duration such as 30s, 5m, or 1h." },
    ],
    [
      { queryTimeout: "" },
      { queryTimeout: "Request timeout must be a duration such as 30s, 5m, or 1h." },
    ],
  ])("names what is wrong with %j", (typed, problems) => {
    expect(applied(fields, { ...valuesOf(fields, settings), ...typed }, settings)).toEqual({
      problems,
    });
  });

  it("names every control that cannot be read, not the first alone", () => {
    expect(
      applied(fields, { poolSize: "x", exactCountThreshold: "7", queryTimeout: "y" }, settings),
    ).toEqual({
      problems: {
        poolSize: "Connections per database must be a whole number.",
        queryTimeout: "Request timeout must be a duration such as 30s, 5m, or 1h.",
      },
    });
  });
});

describe("blamed", () => {
  it("is the setting whose key a refusal begins with", () => {
    expect(blamed(fields, "poolSize must be at least 1, got 0")).toBe(pool);
    expect(blamed(fields, "queryTimeout must be positive, got 0s")).toBe(timeout);
  });

  it("is none for a refusal that names no setting of the page, or names one inside its words", () => {
    expect(blamed(fields, "maxPageSize must be at least 1, got 0")).toBeUndefined();
    expect(blamed(fields, "the config file changed: poolSize is 0")).toBeUndefined();
    expect(blamed(fields, "poolSizes are odd")).toBeUndefined();
  });
});

describe("a switch", () => {
  const star: Field = {
    kind: "switch",
    key: "completeStar",
    label: "Expand * to columns",
    hint: "",
  };
  const ask: Field = { kind: "switch", key: "confirmNoWhere", label: "Ask", hint: "" };
  const saved = create(SettingsSchema, { completeStar: true, confirmNoWhere: false });
  const held = valuesOf([star, ask], saved);

  it("is held as true or false, and one never sent is off", () => {
    expect(held).toEqual({ completeStar: "true", confirmNoWhere: "false" });
    expect(valuesOf([star], create(SettingsSchema))).toEqual({ completeStar: "false" });
  });

  it("differs once it is turned, and not when it is turned back", () => {
    expect(differing([star, ask], { ...held, completeStar: "false" }, held)).toEqual([
      "completeStar",
    ]);
    expect(differing([star, ask], { ...held, completeStar: "true" }, held)).toEqual([]);
  });

  it("is saved as it is turned, and the settings given are left as they were", () => {
    const result = applied([star, ask], { completeStar: "false", confirmNoWhere: "true" }, saved);
    expect(result.problems === undefined && result.settings).toMatchObject({
      completeStar: false,
      confirmNoWhere: true,
    });
    expect(saved).toMatchObject({ completeStar: true, confirmNoWhere: false });
  });
});

describe("a database tool's path", () => {
  const found = create(DatabaseToolSchema, {
    name: "pg_dump",
    path: "/usr/lib/postgresql/18/bin/pg_dump",
    version: "18.4",
  });
  const named = create(DatabaseToolSchema, {
    name: "mysqldump",
    path: "/opt/mysql/bin/mysqldump",
    version: "8.4.3",
    overridden: true,
  });
  const missing = create(DatabaseToolSchema, {
    name: "gbak",
    problem: "gbak was not found. It comes with Firebird's server.",
  });
  const tools = [found, named, missing].map(toolField);
  const saved = create(SettingsSchema, {
    poolSize: 4,
    toolPaths: { mysqldump: "/opt/mysql/bin/mysqldump" },
  });

  it("is a field keyed as the config file's rules name it, saying what the search found", () => {
    expect(tools.map((f) => [f.key, f.label, f.hint])).toEqual([
      [
        "toolPaths pg_dump",
        "pg_dump",
        "Found at /usr/lib/postgresql/18/bin/pg_dump, version 18.4.",
      ],
      ["toolPaths mysqldump", "mysqldump", "The path saved here, version 8.4.3."],
      ["toolPaths gbak", "gbak", "gbak was not found. It comes with Firebird's server."],
    ]);
  });

  it("holds the saved path, or nothing while the tool is searched for", () => {
    expect(valuesOf(tools, saved)).toEqual({
      "toolPaths pg_dump": "",
      "toolPaths mysqldump": "/opt/mysql/bin/mysqldump",
      "toolPaths gbak": "",
    });
    expect(canonical(tools[0]!, "  /usr/bin/pg_dump ")).toBe("/usr/bin/pg_dump");
  });

  it("is saved trimmed, and an empty one goes back to the search", () => {
    const result = applied(
      [pool, ...tools],
      {
        poolSize: "4",
        "toolPaths pg_dump": " /opt/homebrew/opt/libpq/bin/pg_dump ",
        "toolPaths mysqldump": "  ",
        "toolPaths gbak": "",
      },
      saved,
    );
    expect(result.problems === undefined && result.settings.toolPaths).toEqual({
      pg_dump: "/opt/homebrew/opt/libpq/bin/pg_dump",
    });
    // The settings the form was given are left as they were.
    expect(saved.toolPaths).toEqual({ mysqldump: "/opt/mysql/bin/mysqldump" });
  });

  it("takes the refusal that names it", () => {
    const refusal = 'toolPaths pg_dump is "bin/pg_dump", which is not a full path';
    expect(blamed([pool, ...tools], refusal)).toBe(tools[0]);
    expect(
      blamed([pool, ...tools], 'toolPaths names "pg_dumpall", which is none of the tools'),
    ).toBe(undefined);
  });
});
