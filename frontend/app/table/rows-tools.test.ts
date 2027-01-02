import { describe, expect, it, vi } from "vitest";

import type { Tool, ToolbarItem } from "~/components/toolbar";
import { fileTools, type RowsActions, rowsCommands, tableTools } from "./rows-tools";

const commit = (undoId: string) => ({
  undoId,
  why: "",
  at: new Date(),
  count: 2,
  parts: "",
  rows: "",
  missing: [],
  triggers: false,
  dropped: 0,
});

function actionsOf(why: string, more?: Partial<RowsActions>): RowsActions {
  const action = () => ({ why, run: vi.fn() });
  return {
    insert: action(),
    remove: { ...action(), rows: 0 },
    refresh: { why: "", run: vi.fn() },
    import: action(),
    fill: action(),
    undo: {
      undoable: [],
      stage: { isPending: false, mutate: vi.fn() },
    } as unknown as RowsActions["undo"],
    export: { id: "export", label: "Export", choices: [] },
    ...more,
  };
}

const toolsOf = (items: ToolbarItem[]) => items.filter((i): i is Tool => !("slot" in i));

describe("the tools over a table's rows", () => {
  it("turns off what the rows do not take, each with why, and leaves it out of the palette", () => {
    const actions = actionsOf("This session is read-only.");
    const off = toolsOf(tableTools(actions, { undoes: true })).filter((t) => t.disabled);
    expect(off.map((t) => [t.id, t.why])).toEqual([
      ["insert", "This session is read-only."],
      ["delete", "This session is read-only."],
      ["import", "This session is read-only."],
      ["test-data", "This session is read-only."],
      ["undo-commit", "Nothing committed here since you connected"],
    ]);
    expect(rowsCommands(actions, "app.orders").map((c) => c.id)).toEqual(["rows:refresh"]);
  });

  it("offers nothing that writes over a data file, and says why over a dump's", () => {
    const actions = actionsOf("It is a file.");
    const of = (dumped: boolean) =>
      toolsOf(fileTools(actions, { search: null, dumped })).map((t) => [t.id, t.disabled === true]);
    expect(of(false)).toEqual([
      ["refresh", false],
      ["export", false],
    ]);
    expect(of(true)).toEqual([
      ["insert", true],
      ["delete", true],
      ["refresh", false],
      ["export", false],
    ]);
  });

  it("undoes the last commit, or the one picked of several", () => {
    const mutate = vi.fn();
    const undoOf = (ids: string[]) => {
      const undo = { undoable: ids.map(commit), stage: { isPending: false, mutate } };
      const actions = actionsOf("", { undo: undo as unknown as RowsActions["undo"] });
      return toolsOf(tableTools(actions, { undoes: true })).find((t) => t.id === "undo-commit");
    };
    undoOf(["newest"])?.onSelect?.();
    expect(mutate).toHaveBeenLastCalledWith(expect.objectContaining({ undoId: "newest" }));
    const several = undoOf(["newest", "older"]);
    expect(several?.onSelect).toBeUndefined();
    several?.choices?.at(1)?.onSelect();
    expect(mutate).toHaveBeenLastCalledWith(expect.objectContaining({ undoId: "older" }));
  });
});
