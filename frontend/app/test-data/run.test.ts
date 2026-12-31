import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { FillTestDataResponseSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import { TestDataRefusalSchema, TestDataStage } from "~/gen/dbselect/v1/test_data_pb";
import { idleRun, outcomeOf, refusedColumn, standingOf, told, tookOf, type Run } from "./run";

const event = (init: MessageInitShape<typeof FillTestDataResponseSchema>) =>
  create(FillTestDataResponseSchema, init);
const started = event({
  event: {
    case: "started",
    value: {
      fillId: "f1",
      tables: [
        { table: "customers", heldRows: 3n, rows: 100n },
        { table: "orders", rows: 200n },
      ],
    },
  },
});
const at = (stage: TestDataStage, table: number, rows = 0n) =>
  event({ event: { case: "progress", value: { stage, table, rows } } });
const running: Run = { ...idleRun, phase: "running", startTime: 1000 };
const standings = (run: Run) => run.tables.map((_, place) => standingOf(run, place));

describe("a fill", () => {
  it("tries every table, then writes each in turn, and says none is done before the end", () => {
    let run = told(running, [started], 1000);
    expect(standings(run)).toEqual(["waiting", "waiting"]);
    run = told(run, [at(TestDataStage.TRYING, 1)], 1100);
    expect(standings(run)).toEqual(["waiting", "trying"]);
    run = told(run, [at(TestDataStage.ROWS, 0, 50n), at(TestDataStage.ROWS, 0, 100n)], 2000);
    expect(standings(run)).toEqual(["filling", "waiting"]);
    run = told(run, [at(TestDataStage.ROWS, 1, 20n)], 2500);
    expect(standings(run)).toEqual(["written", "filling"]);
    expect(run.written).toEqual({ 0: 100, 1: 20 });
    expect(tookOf(run, 0)).toBe(500);
    expect(tookOf(run, 1)).toBeUndefined();
    expect(outcomeOf(run)).toBeUndefined();
    expect(standings(told(run, [at(TestDataStage.COMMITTING, 1)], 3000))).toEqual([
      "written",
      "written",
    ]);
  });

  it("ends as its last word says, and is lost where it had none", () => {
    const ends = (value: object | undefined, from = told(running, [started], 1000)) =>
      outcomeOf({
        ...(value ? told(from, [event({ event: { case: "done", value } })], 2000) : from),
        phase: "done",
      });
    expect(ends({ tables: [{ table: "customers", rows: 100n }] })).toBe("filled");
    expect(ends({ canceled: true })).toBe("canceled");
    expect(ends({ refusal: { table: "orders", trying: true } })).toBe("trial");
    expect(ends({ refusal: { table: "orders" } })).toBe("refused");
    expect(ends({ refusal: { unknown: true } })).toBe("lost");
    expect(ends(undefined)).toBe("lost");
    // A fill the server never began wrote nothing, which is known.
    expect(ends(undefined, running)).toBe("unstarted");
  });

  it("names the refused column only where the database names one alone", () => {
    const refusal = (message: string) =>
      refusedColumn(
        create(TestDataRefusalSchema, {
          message,
          values: [{ column: "status" }, { column: "total" }, { column: "id" }],
        }),
      );
    expect(refusal('violates check constraint on "Status"')).toBe("status");
    expect(refusal("invalid value")).toBe("");
    expect(refusal("status and total disagree")).toBe("");
  });
});
