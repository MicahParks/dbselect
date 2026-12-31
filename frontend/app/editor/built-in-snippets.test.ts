import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { SnippetSchema } from "~/gen/dbselect/v1/snippet_pb";
import { builtInSnippets, offeredSnippets } from "./built-in-snippets";

const lettersOn = (engine: Engine) => builtInSnippets(engine).map((s) => s.letters);
const sqlOn = (engine: Engine, letters: string) =>
  builtInSnippets(engine).find((s) => s.letters === letters)?.sql;

describe("builtInSnippets", () => {
  it.each<[string, Engine, string]>([
    ["LIMIT", Engine.POSTGRESQL, "SELECT * FROM ${table} LIMIT ${100};"],
    ["LIMIT on MySQL", Engine.MYSQL, "SELECT * FROM ${table} LIMIT ${100};"],
    ["TOP", Engine.SQLSERVER, "SELECT TOP (${100}) * FROM ${table};"],
    ["FETCH FIRST", Engine.ORACLE, "SELECT * FROM ${table} FETCH FIRST ${100} ROWS ONLY;"],
    [
      "FETCH FIRST on Firebird",
      Engine.FIREBIRD,
      "SELECT * FROM ${table} FETCH FIRST ${100} ROWS ONLY;",
    ],
  ])("takes the first rows by %s", (_, engine, sql) => {
    expect(sqlOn(engine, "ssf")).toBe(sql);
  });

  it("offers only what the engine's language takes", () => {
    expect(lettersOn(Engine.POSTGRESQL)).toEqual(["sel", "ssf", "cnt", "ins", "upd", "del", "cte"]);
    expect(lettersOn(Engine.DYNAMODB)).toEqual(["sel", "ins", "upd", "del"]);
    expect(lettersOn(Engine.ELASTICSEARCH)).toEqual(["sel", "ssf", "cnt"]);
    expect(lettersOn(Engine.OPENSEARCH)).toEqual(["sel", "ssf", "cnt"]);
    expect(lettersOn(Engine.MONGODB)).toEqual([]);
    expect(lettersOn(Engine.REDIS)).toEqual([]);
  });

  it("never updates or deletes without a WHERE", () => {
    for (const engine of Object.values(Engine).filter((e) => typeof e === "number")) {
      for (const letters of ["upd", "del"]) {
        expect(sqlOn(engine, letters) ?? " WHERE ${condition};").toMatch(
          / WHERE \$\{condition\};$/,
        );
      }
    }
  });
});

describe("offeredSnippets", () => {
  const own = (letters: string, engines: Engine[] = [], name = "Mine") =>
    create(SnippetSchema, { id: letters, letters, name, engines, sql: "SELECT 1" });

  it("puts the customer's own before the built-in ones", () => {
    const offered = offeredSnippets(Engine.POSTGRESQL, [own("mine")], []);
    expect(offered.map((s) => `${s.letters}${s.own ? "*" : ""}`)).toEqual([
      "mine*",
      "sel",
      "ssf",
      "cnt",
      "ins",
      "upd",
      "del",
      "cte",
    ]);
  });

  it("replaces a built-in whose letters one of theirs takes, in any case", () => {
    const offered = offeredSnippets(Engine.POSTGRESQL, [own("SEL")], []);
    expect(offered.filter((s) => s.letters.toLowerCase() === "sel")).toEqual([
      { letters: "SEL", name: "Mine", sql: "SELECT 1", own: true },
    ]);
  });

  it("offers one narrowed to other databases nowhere else, and leaves the built-in there", () => {
    const narrowed = [own("sel", [Engine.ORACLE])];
    expect(offeredSnippets(Engine.POSTGRESQL, narrowed, [])[0]).toMatchObject({
      letters: "sel",
      own: false,
    });
    expect(offeredSnippets(Engine.ORACLE, narrowed, [])[0]).toMatchObject({
      letters: "sel",
      own: true,
    });
  });

  it("leaves out the built-in ones turned off, never the customer's own", () => {
    const offered = offeredSnippets(Engine.MYSQL, [own("upd")], ["upd", "del"]);
    expect(offered.map((s) => s.letters)).toEqual(["upd", "sel", "ssf", "cnt", "ins", "cte"]);
  });

  it("calls one without a name by its letters", () => {
    expect(offeredSnippets(Engine.MYSQL, [own("x", [], "")], [])[0]!.name).toBe("x");
  });
});
