import type { Completion, CompletionSource } from "@codemirror/autocomplete";
import type { SQLNamespace } from "@codemirror/lang-sql";
import { syntaxTree } from "@codemirror/language";

import type { Schema } from "~/gen/dbselect/v1/catalog_pb";
import type { Engine } from "~/gen/dbselect/v1/connection_pb";
import { filedSchemas, qualify } from "~/lib/syntax";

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

/** Below the default schema's relations, which have no boost, and the keywords, which lang-sql boosts by -1. */
const OTHER_SCHEMA_BOOST = -2;

const WORD = /^\w*$/;
const QUOTED_WORD = /^[`'"[]?\w*[`'"\]]?$/;

/** Where a relation's name is not what is typed: after a dot, which is the schema's own list, and in text. */
const NOT_A_NAME = new Set([".", "String", "LineComment", "BlockComment"]);

/**
 * otherSchemas completes a name typed alone from the relations outside the default schema, each named with its
 * schema beside it and inserted with it, quoted as the engine's SQL quotes (qualify). They are a source of their
 * own because lang-sql's list holds one entry a name, and two schemas may each have a table of one name. Nothing
 * where the schemas are only filed: completionSchema offers those relations alone.
 */
export function otherSchemas(
  schemas: Schema[] | undefined,
  defaultSchema: string,
  engine: Engine,
): CompletionSource | undefined {
  if (filedSchemas(engine)) {
    return undefined;
  }
  const options: Completion[] = [];
  for (const schema of schemas ?? []) {
    if (schema.name === defaultSchema) {
      continue;
    }
    for (const rel of schema.relations) {
      options.push({
        label: rel.name,
        detail: schema.name,
        type: "type",
        apply: qualify(engine, schema.name, rel.name),
        boost: OTHER_SCHEMA_BOOST,
      });
    }
  }
  return typedAlone(options);
}

/**
 * typedAlone completes a name typed alone, and not after a dot or in text, from options whose labels are the names
 * and whose apply is what each is written as. Undefined where there are none.
 */
export function typedAlone(options: Completion[]): CompletionSource | undefined {
  if (options.length === 0) {
    return undefined;
  }
  // A name typed inside quotes matches a label that has them.
  const quoted = new Map<string, Completion[]>();
  return (context) => {
    const node = syntaxTree(context.state).resolveInner(context.pos, -1);
    if (node.name !== "Identifier" && node.name !== "QuotedIdentifier" && node.name !== "Keyword") {
      return context.explicit && !NOT_A_NAME.has(node.name)
        ? { from: context.pos, options, validFor: WORD }
        : null;
    }
    if (node.cursor().moveTo(node.from, -1).name === ".") {
      return null;
    }
    if (node.name !== "QuotedIdentifier") {
      return { from: node.from, options, validFor: WORD };
    }
    const open = context.state.sliceDoc(node.from, node.from + 1);
    const close = open === "[" ? "]" : open;
    let within = quoted.get(open);
    if (!within) {
      within = options.map((option) => ({ ...option, label: open + option.label + close }));
      quoted.set(open, within);
    }
    const closed = context.state.sliceDoc(context.pos, context.pos + 1) === close;
    return {
      from: node.from,
      to: closed ? context.pos + 1 : undefined,
      options: within,
      validFor: QUOTED_WORD,
    };
  };
}
