import { clone } from "@bufbuild/protobuf";

import type { DatabaseTool } from "~/gen/dbselect/v1/database_tools_pb";
import { SettingsSchema, type Settings } from "~/gen/dbselect/v1/settings_pb";
import { durationText, parseDurationText } from "~/lib/duration";

type NumberKey = "poolSize" | "defaultPageSize" | "maxPageSize" | "maxQueryRows";
type CountKey = "exactCountThreshold";
type DurationKey =
  | "sessionIdleTimeout"
  | "sessionSweepInterval"
  | "connectTimeout"
  | "queryTimeout"
  | "transactionIdleTimeout"
  | "shutdownTimeout";
type SwitchKey = "completeSnippets" | "completeStar" | "completeJoins" | "confirmNoWhere";

interface Described {
  label: string;
  hint: string;
  /** startOnly is a setting dbSelect reads when it starts: a saved change waits for a restart. */
  startOnly?: boolean;
}

/** PathField is a database tool's path, a line of text: empty leaves the tool to the search. */
export type PathField = Described & {
  kind: "path";
  /** key is the setting as the config file's rules name it, "toolPaths pg_dump": a refusal that begins with it is the field's. */
  key: string;
  /** tool is the tool as the search found it, under the saved path where there is one. */
  tool: DatabaseTool;
};

/** Field is one setting on a settings page: which control it gets and what it is told. */
export type Field =
  | (Described &
      (
        | { kind: "number"; key: NumberKey | CountKey }
        | { kind: "duration"; key: DurationKey }
        | { kind: "switch"; key: SwitchKey }
      ))
  | PathField;

/**
 * toolField is the field of one database tool's path. Its hint says what the search found, or under a saved path
 * what that path is, or what is wrong and how to get the tool.
 */
export function toolField(tool: DatabaseTool): PathField {
  const version = tool.version === "" ? "" : `, version ${tool.version}`;
  return {
    kind: "path",
    key: `toolPaths ${tool.name}`,
    label: tool.name,
    hint:
      tool.problem !== ""
        ? tool.problem
        : tool.overridden
          ? `The path saved here${version}.`
          : `Found at ${tool.path}${version}.`,
    tool,
  };
}

/** Values are what the controls hold, by setting: text as typed, a switch as "true" or "false". */
export type Values = Record<string, string>;

export function valuesOf(fields: Field[], settings: Settings): Values {
  const values: Values = {};
  for (const field of fields) {
    values[field.key] =
      field.kind === "path"
        ? (settings.toolPaths[field.tool.name] ?? "")
        : field.kind === "duration"
          ? durationText(settings[field.key])
          : String(settings[field.key]);
  }
  return values;
}

/**
 * canonical is a control's text as the config file would write it, so that 120s and 2m are one value; text that
 * cannot be read stays as typed.
 */
export function canonical(field: Field, value: string): string {
  const text = value.trim();
  if (field.kind === "path") {
    return text;
  }
  if (field.kind === "duration") {
    const parsed = parseDurationText(text);
    return parsed ? durationText(parsed) : text;
  }
  return /^\d+$/.test(text) ? String(BigInt(text)) : text;
}

/**
 * differing are the settings whose control holds another value than `from` has: the unsaved ones against what is
 * saved, the ones off their default against the defaults.
 */
export function differing(fields: Field[], values: Values, from: Values): string[] {
  return fields
    .filter(
      (field) => canonical(field, values[field.key] ?? "") !== canonical(field, from[field.key]!),
    )
    .map((field) => field.key);
}

/** Problems are what is wrong with the controls that cannot be read, each by its setting. */
export type Problems = Record<string, string>;

/** applied is the settings with the controls' values in them, or what is wrong with each that cannot be read. */
export function applied(
  fields: Field[],
  values: Values,
  settings: Settings,
): { settings: Settings; problems?: undefined } | { problems: Problems } {
  const next = clone(SettingsSchema, settings);
  const problems: Problems = {};
  for (const field of fields) {
    const value = values[field.key] ?? "";
    if (field.kind === "path") {
      // An empty path is no path: the tool is searched for.
      if (value.trim() === "") {
        delete next.toolPaths[field.tool.name];
      } else {
        next.toolPaths[field.tool.name] = value.trim();
      }
      continue;
    }
    if (field.kind === "switch") {
      next[field.key] = value === "true";
      continue;
    }
    if (field.kind === "number") {
      const text = value.trim();
      if (!/^\d+$/.test(text)) {
        problems[field.key] = `${field.label} must be a whole number.`;
      } else if (field.key === "exactCountThreshold") {
        next[field.key] = BigInt(text);
      } else {
        next[field.key] = Number(text);
      }
      continue;
    }
    const parsed = parseDurationText(value);
    if (!parsed) {
      problems[field.key] = `${field.label} must be a duration such as 30s, 5m, or 1h.`;
    } else {
      next[field.key] = parsed;
    }
  }
  return Object.keys(problems).length > 0 ? { problems } : { settings: next };
}

/**
 * blamed is the setting a refusal of the server names: the config file's rules begin with the key they hold
 * ("poolSize must be at least 1, got 0"), so the refusal is shown under that setting's own field.
 */
export function blamed<T extends { key: string }>(fields: T[], message: string): T | undefined {
  return fields.find((field) => message.startsWith(`${field.key} `));
}
