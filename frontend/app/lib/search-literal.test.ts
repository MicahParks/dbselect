import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { Engine } from "~/gen/dbselect/v1/connection_pb";
import { TypeCategory } from "~/gen/dbselect/v1/result_pb";
import { storedLiteral } from "./sql-literal";

interface Shown {
  engine: "ELASTICSEARCH" | "OPENSEARCH";
  dataType: string;
  category: keyof typeof TypeCategory;
  value: string;
  literal: string;
}

/**
 * The file holds cells as the servers show them, and the literal that the page copies each as, by which the engine's
 * integration test finds the cell's row again. UPDATE_PARITY=1 rewrites the literals from the page's.
 */
const file = join(
  import.meta.dirname,
  "../../../internal/engine/elasticsearch/testdata/literals.json",
);

function literalOf({ engine, dataType, category, value }: Shown): string {
  return storedLiteral(
    Engine[engine],
    { dataType, category: TypeCategory[category] },
    { text: value },
  ).sql;
}

describe("a value as the literal of a search engine's SQL", () => {
  const read = () => JSON.parse(readFileSync(file, "utf8")) as Shown[];
  if (process.env.UPDATE_PARITY) {
    const shown = read().map((c) => ({ ...c, literal: literalOf(c) }));
    writeFileSync(file, JSON.stringify(shown, null, 2) + "\n");
  }
  it.each(read())("$engine $dataType $value", (c) => {
    expect(literalOf(c)).toBe(c.literal);
  });
});
