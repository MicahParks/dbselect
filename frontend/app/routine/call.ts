import { create } from "@bufbuild/protobuf";

import { RoutineKind } from "~/gen/dbselect/v1/catalog_pb";
import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import {
  ArgumentMode,
  type ArgumentValue,
  ArgumentValueSchema,
  type RoutineArgument,
  type RoutineDetails,
} from "~/gen/dbselect/v1/routine_pb";
import { quoteIdent, sqlLiteral } from "~/lib/syntax";

/** Fill is what a run gives an argument: a value, NULL, or nothing, which leaves it to its default. */
export interface Fill {
  mode: "value" | "null" | "default";
  value: string;
}

/** takesValue is an argument a run fills: an output only returns one. */
export function takesValue(a: RoutineArgument): boolean {
  return a.mode !== ArgumentMode.OUT;
}

const returnsValue = (a: RoutineArgument) => a.mode !== ArgumentMode.IN;

/** initialFills leaves each argument to its default where it has one, and to be filled where it has none. */
export function initialFills(r: RoutineDetails): Fill[] {
  return r.arguments.map((a) => ({ mode: a.hasDefault ? "default" : "value", value: "" }));
}

/** fillError is why a run cannot send a fill, or empty. Text may be empty: it is an empty string. */
export function fillError(a: RoutineArgument, fill: Fill): string {
  return takesValue(a) &&
    a.unfillable === "" &&
    fill.mode === "value" &&
    fill.value === "" &&
    a.category !== TypeCategory.TEXT
    ? "Give a value, or choose NULL."
    : "";
}

/** valuesOf is what a run sends: each argument given a value or NULL, by its place. */
export function valuesOf(r: RoutineDetails, fills: Fill[]): ArgumentValue[] {
  return r.arguments.flatMap((a, index) => {
    const fill = fills[index];
    return !fill || !takesValue(a) || a.unfillable !== "" || fill.mode === "default"
      ? []
      : [
          create(ArgumentValueSchema, {
            index,
            value: fill.mode === "null" ? { isNull: true } : { text: fill.value },
          }),
        ];
  });
}

/** signatureOf is a routine's name and the types it takes, which tell it from an overload. A package is its name. */
export function signatureOf(r: RoutineDetails): string {
  if (r.kind === RoutineKind.PACKAGE) {
    return r.name;
  }
  return `${r.name}(${r.arguments
    .filter(takesValue)
    .map((a) => a.dataType)
    .join(", ")})`;
}

const modes: Partial<Record<ArgumentMode, string>> = {
  [ArgumentMode.OUT]: "OUT",
  [ArgumentMode.INOUT]: "INOUT",
};

/** argumentMode is the word for how an argument is passed, or empty for one that is only given. */
export function argumentMode(a: RoutineArgument): string {
  return a.variadic ? "VARIADIC" : (modes[a.mode] ?? "");
}

/** factsOf is a routine's arguments and its result on one line. */
export function factsOf(r: RoutineDetails): string {
  const args = r.arguments.map((a) =>
    [argumentMode(a), a.name, a.dataType].filter((word) => word !== "").join(" "),
  );
  return `(${args.join(", ")})${r.returnType === "" ? "" : ` → ${r.returnType}`}`;
}

/** returnsTable is a function whose rows are its result. */
function returnsTable(r: RoutineDetails): boolean {
  return /^(table|setof)\b/i.test(r.returnType);
}

function written(engine: Engine, a: RoutineArgument, fill: Fill): string {
  if (fill.mode === "null") {
    return "NULL";
  }
  const { value } = fill;
  if (a.category === TypeCategory.NUMBER && /^-?\d+(\.\d+)?$/.test(value)) {
    return value;
  }
  if (a.category === TypeCategory.BOOL && /^(true|false)$/i.test(value)) {
    return value;
  }
  if (a.category === TypeCategory.BINARY && /^\\x[\da-f]*$/i.test(value)) {
    const hex = value.slice(2);
    switch (engine) {
      case Engine.MYSQL:
      case Engine.MARIADB:
        return `x'${hex}'`;
      case Engine.SQLSERVER:
        return `0x${hex}`;
      case Engine.ORACLE:
        return `HEXTORAW('${hex}')`;
    }
  }
  return sqlLiteral(engine, value);
}

/**
 * callText writes a run as a statement a query tab runs too, its values in it as literals: what a run sends has
 * them as parameters. pkg is the package that declares the routine.
 */
export function callText(engine: Engine, r: RoutineDetails, fills: Fill[], pkg?: string): string {
  const name = [r.schema, ...(pkg === undefined ? [] : [pkg]), r.name]
    .map((part) => quoteIdent(engine, part))
    .join(".");
  const args = r.arguments.map((a, i) => ({
    a,
    fill: fills[i] ?? { mode: "default" as const, value: "" },
  }));
  const given = args.filter(({ a, fill }) => !takesValue(a) || fill.mode !== "default");
  const procedure = r.kind === RoutineKind.PROCEDURE;
  switch (engine) {
    case Engine.MYSQL:
    case Engine.MARIADB: {
      const outputs = given.filter(({ a }) => returnsValue(a));
      const variable = (a: RoutineArgument) => `@${quoteIdent(engine, a.name)}`;
      const list = given
        .map(({ a, fill }) => (returnsValue(a) ? variable(a) : written(engine, a, fill)))
        .join(", ");
      if (!procedure) {
        return `SELECT ${name}(${list})`;
      }
      return [
        ...outputs
          .filter(({ a }) => takesValue(a))
          .map(({ a, fill }) => `SET ${variable(a)} = ${written(engine, a, fill)};`),
        `CALL ${name}(${list})${outputs.length > 0 ? ";" : ""}`,
        ...(outputs.length > 0 ? [`SELECT ${outputs.map(({ a }) => variable(a)).join(", ")}`] : []),
      ].join("\n");
    }
    case Engine.SQLSERVER: {
      if (!procedure) {
        const list = args
          .map(({ a, fill }) => (fill.mode === "default" ? "DEFAULT" : written(engine, a, fill)))
          .join(", ");
        return `SELECT ${returnsTable(r) ? "* FROM " : ""}${name}(${list})`;
      }
      const outputs = given.filter(({ a }) => returnsValue(a));
      const list = given
        .map(({ a, fill }) =>
          returnsValue(a)
            ? `${a.name} = ${a.name} OUTPUT`
            : `${a.name} = ${written(engine, a, fill)}`,
        )
        .join(", ");
      return [
        ...outputs.map(
          ({ a, fill }) =>
            `DECLARE ${a.name} ${a.dataType}${takesValue(a) ? ` = ${written(engine, a, fill)}` : ""};`,
        ),
        `EXEC ${name}${list === "" ? "" : ` ${list}`}${outputs.length > 0 ? ";" : ""}`,
        ...(outputs.length > 0
          ? [`SELECT ${outputs.map(({ a }) => `${a.name} AS [${a.name.slice(1)}]`).join(", ")}`]
          : []),
      ].join("\n");
    }
    case Engine.ORACLE: {
      const outputs = given.filter(({ a }) => returnsValue(a));
      const list = given
        .map(({ a, fill }) => {
          const local = quoteIdent(engine, a.name);
          return `${local} => ${returnsValue(a) ? local : written(engine, a, fill)}`;
        })
        .join(", ");
      const call = `${name}${list === "" ? "" : `(${list})`}`;
      if (!procedure && outputs.length === 0) {
        return `SELECT ${call} FROM dual`;
      }
      const sized = (type: string) =>
        /^(N?VARCHAR2|N?CHAR|RAW)$/i.test(type) ? `${type}(2000)` : type;
      const declared = [
        ...(procedure ? [] : [`  result ${sized(r.returnType)};`]),
        ...outputs.map(
          ({ a, fill }) =>
            `  ${quoteIdent(engine, a.name)} ${sized(a.dataType)}${takesValue(a) ? ` := ${written(engine, a, fill)}` : ""};`,
        ),
      ];
      return [
        ...(declared.length > 0 ? ["DECLARE", ...declared] : []),
        "BEGIN",
        `  ${procedure ? "" : "result := "}${call};`,
        "END;",
      ].join("\n");
    }
    default: {
      let named = false;
      const list: string[] = [];
      for (const { a, fill } of args) {
        if (!takesValue(a) && !procedure) {
          continue;
        }
        if (takesValue(a) && fill.mode === "default") {
          named = true;
          continue;
        }
        const value = takesValue(a) ? written(engine, a, fill) : "NULL";
        list.push(
          `${a.variadic ? "VARIADIC " : ""}${named && a.name !== "" ? `${quoteIdent(engine, a.name)} => ` : ""}${value}`,
        );
      }
      return `${procedure ? "CALL" : "SELECT * FROM"} ${name}(${list.join(", ")})`;
    }
  }
}
