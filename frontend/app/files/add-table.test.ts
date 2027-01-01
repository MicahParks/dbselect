import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { DataFileSchema, JsonRows } from "~/gen/dbselect/v1/files_pb";
import { addedNameProblem, nameFor, withAdded, withoutAdded } from "./add-table";

describe("tables added to a file", () => {
  const book = create(DataFileSchema, {
    path: "/d/orders.xlsx",
    workbook: { sheets: [{ name: "Q1", headerRow: 3 }] },
  });
  const range = (cells: string) =>
    create(DataFileSchema, { workbook: { sheets: [{ name: "Q1", range: cells }] } });

  it("keeps how the file's own tables are read, and replaces one of the same name", () => {
    const one = withAdded(withAdded(book, "rates", range("K1:L9")), "codes", range("N1:O9"));
    expect(one.workbook).toEqual(book.workbook);
    expect(one.added.map((a) => a.name)).toEqual(["rates", "codes"]);
    const again = withAdded(one, "rates", range("K2:L9"));
    expect(again.added.map((a) => a.layout.case === "sheet" && a.layout.value.range)).toEqual([
      "K2:L9",
      "N1:O9",
    ]);
    expect(withoutAdded(again, "rates").added.map((a) => a.name)).toEqual(["codes"]);
  });

  it("adds an array inside a JSON file", () => {
    const file = create(DataFileSchema, { path: "/d/shop.json" });
    const inside = create(DataFileSchema, { json: { rows: JsonRows.INSIDE, path: "a.b" } });
    expect(withAdded(file, "b", inside).added[0]?.layout.case).toBe("json");
  });

  it("names a table by its range, and refuses a name that is taken", () => {
    expect(nameFor("$K$1:$L$9")).toBe("K1_L9");
    expect(nameFor("data.items")).toBe("data_items");
    const file = withAdded(book, "rates", range("K1:L9"));
    expect(addedNameProblem(file, " Rates")).toBe(
      "A table Rates is already read from orders.xlsx.",
    );
    expect(addedNameProblem(file, "codes")).toBe("");
    expect(addedNameProblem(file, " ")).not.toBe("");
  });
});
