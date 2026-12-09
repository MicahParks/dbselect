import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  ChoiceSchema,
  CreateOptionSchema,
  type CreateOption,
} from "~/gen/dbselect/v1/table_change_pb";
import {
  chosen,
  defaultsReason,
  full,
  keyReason,
  optionValues,
  picked,
  shownOptions,
  type OptionInputs,
} from "./create-options";

const choice = (id: string, label: string, rules: { key?: boolean; noDefaults?: boolean } = {}) =>
  create(ChoiceSchema, {
    id,
    label,
    keyRequired: rules.key ?? false,
    noColumnDefaults: rules.noDefaults ?? false,
  });

/** options are one of each kind: a choice whose choices hold rules, columns, and text. */
const options: CreateOption[] = [
  create(CreateOptionSchema, {
    id: "stored_as",
    label: "Stored as",
    kind: {
      case: "choice",
      value: {
        choices: [
          choice("plain", "Plain", { noDefaults: true }),
          choice("keyed", "Keyed", { key: true }),
          choice("columnar", "Columnar"),
        ],
      },
    },
  }),
  create(CreateOptionSchema, {
    id: "hash_by",
    label: "Hash partitions",
    kind: { case: "columns", value: { max: 2 } },
    shownWhen: { optionId: "stored_as", choiceIds: ["keyed"] },
  }),
  create(CreateOptionSchema, {
    id: "buckets",
    label: "Buckets",
    kind: { case: "text", value: { placeholder: "16" } },
    shownWhen: { optionId: "hash_by", choiceIds: ["x"] },
  }),
  create(CreateOptionSchema, {
    id: "order_by",
    label: "Order by",
    kind: { case: "text", value: { placeholder: "tuple()", suggestions: ["id"] } },
  }),
];

const columns = [
  { id: 1, name: "id" },
  { id: 2, name: " label " },
  { id: 3, name: "" },
];

const inputs = (entries: [string, string | number[]][]): OptionInputs => new Map(entries);

describe("chosen", () => {
  it("is the choice picked, else the first", () => {
    expect(chosen(options[0]!, inputs([]))?.id).toBe("plain");
    expect(chosen(options[0]!, inputs([["stored_as", "keyed"]]))?.id).toBe("keyed");
    expect(chosen(options[0]!, inputs([["stored_as", "orc"]]))?.id).toBe("plain");
    expect(chosen(options[3]!, inputs([["order_by", "id"]]))).toBeUndefined();
  });
});

describe("shownOptions", () => {
  const ids = (held: OptionInputs) => shownOptions(options, held).map((o) => o.id);

  it("shows an option while the choice it names is one of its own", () => {
    expect(ids(inputs([]))).toEqual(["stored_as", "order_by"]);
    expect(ids(inputs([["stored_as", "keyed"]]))).toEqual(["stored_as", "hash_by", "order_by"]);
    expect(ids(inputs([["stored_as", "columnar"]]))).toEqual(["stored_as", "order_by"]);
  });

  it("hides an option whose condition names one that is not a choice", () => {
    expect(
      ids(
        inputs([
          ["stored_as", "keyed"],
          ["hash_by", [1]],
        ]),
      ),
    ).not.toContain("buckets");
  });
});

describe("optionValues", () => {
  it("leaves out what the dialog holds nothing for, empty text, and no columns", () => {
    expect(optionValues(options, inputs([]), columns)).toEqual([]);
    expect(
      optionValues(
        options,
        inputs([
          ["stored_as", "keyed"],
          ["hash_by", []],
          ["order_by", "  "],
        ]),
        columns,
      ),
    ).toEqual([{ optionId: "stored_as", value: { case: "choice", value: "keyed" } }]);
  });

  it("sends a choice, trimmed text, and columns by their names now, in the order picked", () => {
    expect(
      optionValues(
        options,
        inputs([
          ["stored_as", "keyed"],
          ["hash_by", [2, 9, 3, 1]],
          ["order_by", " (id, label) "],
        ]),
        columns,
      ),
    ).toEqual([
      { optionId: "stored_as", value: { case: "choice", value: "keyed" } },
      { optionId: "hash_by", value: { case: "columns", value: { names: ["label", "id"] } } },
      { optionId: "order_by", value: { case: "text", value: "(id, label)" } },
    ]);
  });

  it("leaves out a hidden option and a choice not in its list", () => {
    expect(
      optionValues(
        options,
        inputs([
          ["stored_as", "columnar"],
          ["hash_by", [1]],
        ]),
        columns,
      ),
    ).toEqual([{ optionId: "stored_as", value: { case: "choice", value: "columnar" } }]);
    expect(optionValues(options, inputs([["stored_as", "orc"]]), columns)).toEqual([]);
  });
});

describe("picked and full", () => {
  it("reads the columns picked and stops at the option's most", () => {
    const held = inputs([["hash_by", [1]]]);
    expect(picked(options[1]!, held, columns)).toEqual(["id"]);
    expect(full(options[1]!, held)).toBe(false);
    expect(full(options[1]!, inputs([["hash_by", [1, 2]]]))).toBe(true);
    const any = create(CreateOptionSchema, { id: "any", kind: { case: "columns", value: {} } });
    expect(full(any, inputs([["any", [1, 2, 3]]]))).toBe(false);
    expect(picked(options[3]!, inputs([["order_by", "id"]]), columns)).toEqual([]);
  });
});

describe("keyReason and defaultsReason", () => {
  it("say why the choice in effect holds the table back, and only while its option is shown", () => {
    expect(defaultsReason(options, inputs([]))).toBe("Stored as Plain takes no column defaults.");
    expect(keyReason(options, inputs([]), false)).toBe("");

    const keyed = inputs([["stored_as", "keyed"]]);
    expect(defaultsReason(options, keyed)).toBe("");
    expect(keyReason(options, keyed, false)).toBe(
      "Stored as Keyed needs a primary key: mark a column Key.",
    );
    expect(keyReason(options, keyed, true)).toBe("");

    const hidden = [
      create(CreateOptionSchema, {
        id: "kind",
        label: "Kind",
        kind: { case: "choice", value: { choices: [choice("a", "A"), choice("b", "B")] } },
      }),
      create(CreateOptionSchema, {
        id: "format",
        label: "Format",
        kind: { case: "choice", value: { choices: [choice("strict", "Strict", { key: true })] } },
        shownWhen: { optionId: "kind", choiceIds: ["b"] },
      }),
    ];
    expect(keyReason(hidden, inputs([]), false)).toBe("");
    expect(keyReason(hidden, inputs([["kind", "b"]]), false)).toBe(
      "Format Strict needs a primary key: mark a column Key.",
    );
  });
});
