import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { RoutineKind } from "~/gen/dbselect/v1/catalog_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import {
  ArgumentMode,
  type RoutineArgumentSchema,
  RoutineDetailsSchema,
} from "~/gen/dbselect/v1/routine_pb";
import { callText, factsOf, fillError, initialFills, signatureOf, valuesOf } from "./call";

const argument = (
  name: string,
  dataType: string,
  more: MessageInitShape<typeof RoutineArgumentSchema> = {},
) => ({ name, dataType, mode: ArgumentMode.IN, category: TypeCategory.TEXT, ...more });

const number = { category: TypeCategory.NUMBER };

const procedure = (at = "") =>
  create(RoutineDetailsSchema, {
    schema: "app",
    name: "pay",
    kind: RoutineKind.PROCEDURE,
    arguments: [
      argument(`${at}who`, "text"),
      argument(`${at}rate`, "int", { ...number, hasDefault: true }),
      argument(`${at}total`, "int", { ...number, mode: ArgumentMode.INOUT }),
      argument(`${at}n`, "int", { ...number, mode: ArgumentMode.OUT }),
    ],
  });

const fills = [
  { mode: "value" as const, value: "O'Hara" },
  { mode: "default" as const, value: "" },
  { mode: "value" as const, value: "2" },
  { mode: "value" as const, value: "" },
];

describe("callText", () => {
  it.each([
    [Engine.POSTGRESQL, "", `CALL "app"."pay"('O''Hara', "total" => 2, "n" => NULL)`],
    [
      Engine.MYSQL,
      "",
      "SET @`total` = 2;\nCALL `app`.`pay`('O''Hara', @`total`, @`n`);\nSELECT @`total`, @`n`",
    ],
    [
      Engine.SQLSERVER,
      "@",
      "DECLARE @total int = 2;\nDECLARE @n int;\nEXEC [app].[pay] @who = N'O''Hara', @total = @total OUTPUT, @n = @n OUTPUT;\nSELECT @total AS [total], @n AS [n]",
    ],
    [
      Engine.ORACLE,
      "",
      `DECLARE\n  "total" int := 2;\n  "n" int;\nBEGIN\n  "app"."pay"("who" => 'O''Hara', "total" => "total", "n" => "n");\nEND;`,
    ],
  ])("writes engine %i's procedure", (engine, at, want) => {
    expect(callText(engine, procedure(at), fills)).toBe(want);
  });

  it.each([
    [Engine.POSTGRESQL, "integer", `SELECT * FROM "app"."add"(1, NULL)`],
    [Engine.MARIADB, "int", "SELECT `app`.`add`(1, NULL)"],
    [Engine.SQLSERVER, "int", "SELECT [app].[add](1, NULL)"],
    [Engine.SQLSERVER, "TABLE", "SELECT * FROM [app].[add](1, NULL)"],
    [Engine.ORACLE, "NUMBER", `SELECT "app"."pkg"."add"("a" => 1, "b" => NULL) FROM dual`],
  ])("writes engine %i's function returning %s", (engine, returnType, want) => {
    const add = create(RoutineDetailsSchema, {
      schema: "app",
      name: "add",
      kind: RoutineKind.FUNCTION,
      returnType,
      arguments: [argument("a", "int", number), argument("b", "text")],
    });
    const given = [
      { mode: "value" as const, value: "1" },
      { mode: "null" as const, value: "" },
    ];
    expect(callText(engine, add, given, engine === Engine.ORACLE ? "pkg" : undefined)).toBe(want);
  });

  it("writes text that is not a number, and bytes, as the engine's literals", () => {
    const f = create(RoutineDetailsSchema, {
      schema: "s",
      name: "f",
      kind: RoutineKind.PROCEDURE,
      arguments: [
        argument("n", "int", number),
        argument("b", "blob", { category: TypeCategory.BINARY }),
      ],
    });
    const given = [
      { mode: "value" as const, value: "1); DROP TABLE t; --" },
      { mode: "value" as const, value: "\\x00ff" },
    ];
    expect(callText(Engine.MYSQL, f, given)).toBe("CALL `s`.`f`('1); DROP TABLE t; --', x'00ff')");
  });
});

describe("a run's values", () => {
  it("leaves out what has its default and what only returns", () => {
    expect(initialFills(procedure()).map((f) => f.mode)).toEqual([
      "value",
      "default",
      "value",
      "value",
    ]);
    expect(valuesOf(procedure(), fills).map((v) => [v.index, v.value?.text])).toEqual([
      [0, "O'Hara"],
      [2, "2"],
    ]);
  });

  it("asks for a value where empty is none", () => {
    const [who, , total, n] = procedure().arguments;
    const empty = { mode: "value" as const, value: "" };
    expect(fillError(who!, empty)).toBe("");
    expect(fillError(total!, empty)).not.toBe("");
    expect(fillError(total!, { mode: "null", value: "" })).toBe("");
    expect(fillError(n!, empty)).toBe("");
  });
});

it("names a routine by the types it takes", () => {
  expect(signatureOf(procedure())).toBe("pay(text, int, int)");
  expect(factsOf(procedure())).toBe("(who text, rate int, INOUT total int, OUT n int)");
});
