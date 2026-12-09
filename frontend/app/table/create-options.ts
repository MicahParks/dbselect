import type { MessageInitShape } from "@bufbuild/protobuf";

import type {
  Choice,
  CreateOption,
  CreateOptionValueSchema,
} from "~/gen/dbselect/v1/table_change_pb";

/**
 * OptionInputs are what New table holds for its engine's create options, by id: a choice's id, text as typed, or
 * columns, each the id of one of the dialog's columns, in the order picked. An option it holds nothing for is left
 * out, and the server takes its default.
 */
export type OptionInputs = ReadonlyMap<string, string | readonly number[]>;

export interface NamedColumn {
  id: number;
  name: string;
}

/** chosen is a choice option's choice in effect: the one picked, else its first. */
export function chosen(option: CreateOption, inputs: OptionInputs): Choice | undefined {
  if (option.kind.case !== "choice") {
    return undefined;
  }
  const choices = option.kind.value.choices;
  return choices.find((c) => c.id === inputs.get(option.id)) ?? choices[0];
}

/**
 * shownOptions are the options whose condition holds, in declaration order. A condition names an earlier option, so
 * an option hidden hides those that name it.
 */
export function shownOptions(
  options: readonly CreateOption[],
  inputs: OptionInputs,
): CreateOption[] {
  const shown = new Map<string, CreateOption>();
  for (const option of options) {
    const when = option.shownWhen;
    const on = when && shown.get(when.optionId);
    if (!when || (on && when.choiceIds.includes(chosen(on, inputs)?.id ?? ""))) {
      shown.set(option.id, option);
    }
  }
  return [...shown.values()];
}

/** picked are a columns option's columns as the table has them now: renamed ones by their names, removed ones gone. */
export function picked(
  option: CreateOption,
  inputs: OptionInputs,
  columns: readonly NamedColumn[],
): string[] {
  const ids = inputs.get(option.id);
  if (option.kind.case !== "columns" || !Array.isArray(ids)) {
    return [];
  }
  return ids.flatMap((id) => {
    const name = columns.find((c) => c.id === id)?.name.trim() ?? "";
    return name === "" ? [] : [name];
  });
}

/** full reports a columns option that takes no more columns than those picked. */
export function full(option: CreateOption, inputs: OptionInputs): boolean {
  const ids = inputs.get(option.id);
  const max = option.kind.case === "columns" ? option.kind.value.max : 0;
  return max > 0 && Array.isArray(ids) && ids.length >= max;
}

type OptionValue = MessageInitShape<typeof CreateOptionValueSchema>;

/**
 * optionValues are the shown options the dialog holds a value for, as TableSpec.options takes them. Text left empty
 * and no columns are left out, as a hidden option is.
 */
export function optionValues(
  options: readonly CreateOption[],
  inputs: OptionInputs,
  columns: readonly NamedColumn[],
): OptionValue[] {
  return shownOptions(options, inputs).flatMap((option): OptionValue[] => {
    const input = inputs.get(option.id);
    switch (option.kind.case) {
      case "choice":
        return typeof input === "string" && option.kind.value.choices.some((c) => c.id === input)
          ? [{ optionId: option.id, value: { case: "choice", value: input } }]
          : [];
      case "text":
        return typeof input === "string" && input.trim() !== ""
          ? [{ optionId: option.id, value: { case: "text", value: input.trim() } }]
          : [];
      case "columns": {
        const names = picked(option, inputs, columns);
        return names.length > 0
          ? [{ optionId: option.id, value: { case: "columns", value: { names } } }]
          : [];
      }
    }
    return [];
  });
}

/** ruling is the first shown option whose choice in effect has the rule, with that choice. */
function ruling(
  options: readonly CreateOption[],
  inputs: OptionInputs,
  rule: (c: Choice) => boolean,
): [CreateOption, Choice] | undefined {
  for (const option of shownOptions(options, inputs)) {
    const choice = chosen(option, inputs);
    if (choice && rule(choice)) {
      return [option, choice];
    }
  }
  return undefined;
}

/** keyReason says why Create waits for a primary key, or "" when the table has one or needs none. */
export function keyReason(options: readonly CreateOption[], inputs: OptionInputs, hasKey: boolean) {
  const found = hasKey ? undefined : ruling(options, inputs, (c) => c.keyRequired);
  return found ? `${found[0].label} ${found[1].label} needs a primary key: mark a column Key.` : "";
}

/** defaultsReason says why the columns take no default, or "" when they may. */
export function defaultsReason(options: readonly CreateOption[], inputs: OptionInputs) {
  const found = ruling(options, inputs, (c) => c.noColumnDefaults);
  return found ? `${found[0].label} ${found[1].label} takes no column defaults.` : "";
}
