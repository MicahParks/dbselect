import { afterEach, describe, expect, it } from "vitest";

import { Misplacement } from "~/gen/dbselect/v1/dbselect_service_pb";
import { ParameterType } from "~/gen/dbselect/v1/result_pb";
import {
  answered,
  askedOf,
  forgetParameters,
  mayHold,
  parametersOf,
  placeholder,
  requested,
  setParameter,
  stillAsked,
} from "./parameters";
import { tabPlace } from "./tab-place";

const t = tabPlace("c1", "t");

afterEach(() => forgetParameters("t"));

describe("a tab's parameters", () => {
  it("sends what is filled, each by its type", () => {
    setParameter(t, "a", { text: " it's " });
    setParameter(t, "b", { type: ParameterType.NUMBER });
    setParameter(t, "c", { type: ParameterType.DATE, blank: "null" });
    setParameter(t, "d", { type: ParameterType.NUMBER, blank: "empty" });
    expect(requested(parametersOf(t))).toEqual([
      { name: "a", type: ParameterType.AUTO, text: " it's ", isNull: false },
      { name: "c", type: ParameterType.DATE, text: "", isNull: true },
      { name: "d", type: ParameterType.TEXT, text: "", isNull: false },
    ]);
  });
  it("keeps a run's values from what is typed after it", () => {
    setParameter(t, "a", { text: "1" });
    const run = parametersOf(t);
    setParameter(t, "a", { text: "2" });
    expect(run.get("a")?.text).toBe("1");
  });
  it("are one connection's, and go with the tab on every one", () => {
    const other = tabPlace("c2", "t");
    setParameter(t, "a", { text: "staging" });
    expect(parametersOf(other).size).toBe(0);
    setParameter(other, "a", { text: "production" });
    forgetParameters("t");
    expect([parametersOf(t).size, parametersOf(other).size]).toEqual([0, 0]);
  });
});

describe("askedOf", () => {
  it("names each once, where it is first used, with why it may be refused anywhere", () => {
    const at = (name: string, misplacement = Misplacement.UNSPECIFIED) => ({ name, misplacement });
    expect(askedOf([at("b"), at("a"), at("b", Misplacement.NAME)])).toEqual([
      at("b", Misplacement.NAME),
      at("a"),
    ]);
  });
});

describe("mayHold", () => {
  it("passes over a text without a name after a colon", () => {
    for (const [sql, want] of [
      ["SELECT 1", false],
      ["SELECT a[1:2], '12:30'", false],
      ["SELECT :a", true],
      ["SELECT :ñ", true],
      [`SELECT :'a', :"b"`, true],
      ["SELECT &a", true],
      ["SELECT a & 1 & b[1]", false],
    ] as const) {
      expect(mayHold(sql), sql).toBe(want);
    }
  });
});

describe("placeholder", () => {
  it("writes a name as the text does", () => {
    expect([placeholder("a"), placeholder("&a")]).toEqual([":a", "&a"]);
  });
});

describe("answered", () => {
  it("drops the parameter seen to, and the refusal with its last", () => {
    const needs = { missing: ["a"], unreadable: ["b"], round: 1 };
    const left = answered(needs, "a");
    expect(left).toEqual({ missing: [], unreadable: ["b"], round: 1 });
    expect(answered(left, "c")).toBe(left);
    expect(answered(left, "b")).toBeNull();
  });
  it("drops the ones the text no longer names", () => {
    const needs = { missing: ["a", "b"], unreadable: [], round: 1 };
    const named = [{ name: "b", misplacement: Misplacement.UNSPECIFIED }];
    expect(stillAsked(needs, named)?.missing).toEqual(["b"]);
    expect(stillAsked(needs, [])).toBeNull();
    expect(stillAsked(null, named)).toBeNull();
  });
});
