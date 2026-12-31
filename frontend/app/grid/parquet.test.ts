import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { ParquetLossesSchema } from "~/gen/dbselect/v1/dbselect_service_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { encodeRequest, lostTypes } from "./parquet";

describe("encodeRequest", () => {
  it("sends each cell's text, and a NULL apart from an empty string", () => {
    const columns = [
      { name: "id", category: TypeCategory.NUMBER, dataType: "numeric", precision: 10, scale: 2 },
      { name: "note", category: TypeCategory.TEXT, dataType: "text" },
    ];
    const rows = [
      { __i: 0, c0: "1.50", c1: "" },
      { __i: 1, c0: "2.00", c1: null },
    ];
    expect(encodeRequest(Engine.POSTGRESQL, columns, rows)).toEqual({
      engine: Engine.POSTGRESQL,
      columns: [columns[0], { ...columns[1], precision: undefined, scale: undefined }],
      rows: [
        {
          cells: [
            { text: "1.50", isNull: false },
            { text: "", isNull: false },
          ],
        },
        {
          cells: [
            { text: "2.00", isNull: false },
            { text: "", isNull: true },
          ],
        },
      ],
    });
  });
});

describe("lostTypes", () => {
  it("counts the columns the file does not keep the type of", () => {
    const lost = (init: MessageInitShape<typeof ParquetLossesSchema>) =>
      lostTypes(create(ParquetLossesSchema, init));
    expect(lostTypes(undefined)).toBe("");
    expect(lost({})).toBe("");
    expect(lost({ asText: ["a"] })).toBe("1 column written as text, without its own type");
    expect(lost({ asText: ["a", "b"], nested: ["c"] })).toBe(
      "2 columns written as text, without their own types. 1 nested column written as JSON text",
    );
  });
});
