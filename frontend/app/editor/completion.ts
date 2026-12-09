import type { SQLNamespace } from "@codemirror/lang-sql";

import type { Schema } from "~/gen/dbselect/v1/catalog_pb";

/**
 * completionSchema shapes the catalog for lang-sql; the default schema's relations also complete unqualified, and
 * where the schemas are only filed (filedSchemas) every relation does, alone.
 */
export function completionSchema(
  schemas: Schema[] | undefined,
  defaultSchema: string,
  filed = false,
): SQLNamespace {
  const out: Record<string, SQLNamespace> = {};
  for (const schema of schemas ?? []) {
    const relations: Record<string, string[]> = {};
    for (const rel of schema.relations) {
      relations[rel.name] = rel.columns;
    }
    if (!filed) {
      out[schema.name] = relations;
    }
    if (filed || schema.name === defaultSchema) {
      for (const rel of schema.relations) {
        out[rel.name] = rel.columns;
      }
    }
  }
  return out;
}
