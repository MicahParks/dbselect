import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  type ExportSchemaDocumentRequestSchema,
  type ExportSchemaDocumentResponse,
} from "~/gen/dbselect/v1/dbselect_service_pb";
import {
  type SchemaDocumentDone,
  SchemaDocumentFormat,
  type SchemaDocumentPartSchema,
} from "~/gen/dbselect/v1/schema_document_pb";
import { RelationKind, type Schema } from "~/gen/dbselect/v1/catalog_pb";
import { DRAW_ALL, type Layout } from "~/diagram/layout";
import type { Extension } from "~/lib/desktop";
import { fileNameOf } from "~/lib/download";
import { reducer, type Lifecycle } from "./lifecycle";
import { nameOf, type Table } from "./model";

/** DocumentFormat is a format a schema document is written in, shaped as a dump's format is for the same field. */
export interface DocumentFormat {
  id: string;
  label: string;
  extension: Extension;
  format: SchemaDocumentFormat;
}

export const documentFormats: [DocumentFormat, DocumentFormat] = [
  { id: "html", label: "HTML", extension: ".html", format: SchemaDocumentFormat.HTML },
  { id: "markdown", label: "Markdown", extension: ".md", format: SchemaDocumentFormat.MARKDOWN },
];

/** Documented is what the dialog opens on: a schema, or one table of it. */
export interface Documented {
  schema: string;
  table?: string;
}

/** Scope is what a document is of: the schema the dialog was opened on, or the schemas or tables picked. */
export type Scope = "schema" | "schemas" | "tables";

/** Options are what the dialog's form holds. */
export interface Options {
  scope: Scope;
  schema: string;
  schemas: string[];
  tables: Table[];
  format: DocumentFormat;
  path: string;
  /** chosen is the path the OS save dialog gave, which asked before replacing a file there. */
  chosen: string;
}

/** Part is one schema of a document: the tables and views named, every one where none is. */
export interface Part {
  schema: string;
  relations: string[];
}

/** partsOf is the schemas a form's options document, each once, in the order they were picked. */
export function partsOf({ scope, schema, schemas, tables }: Options): Part[] {
  if (scope !== "tables") {
    return (scope === "schema" ? [schema] : schemas).map((s) => ({ schema: s, relations: [] }));
  }
  return [...new Set(tables.map((t) => t.schema))].map((s) => ({
    schema: s,
    relations: tables.filter((t) => t.schema === s).map((t) => t.name),
  }));
}

/** Holds counts what a document will hold. */
export interface Holds {
  tables: number;
  views: number;
  sequences: number;
  enumTypes: number;
  /** large is whether a schema has more tables than one drawing holds. */
  large: boolean;
}

/** holdsOf counts what parts hold of a catalog: tables picked bring no sequence or type with them. */
export function holdsOf(parts: Part[], catalog: Schema[]): Holds {
  const holds: Holds = { tables: 0, views: 0, sequences: 0, enumTypes: 0, large: false };
  for (const { schema, relations } of parts) {
    const found = catalog.find((s) => s.name === schema);
    if (!found) {
      continue;
    }
    const named = new Set(relations);
    const kept = found.relations.filter((r) => named.size === 0 || named.has(r.name));
    const views = kept.filter(
      (r) => r.kind === RelationKind.VIEW || r.kind === RelationKind.MATERIALIZED_VIEW,
    ).length;
    holds.tables += kept.length - views;
    holds.views += views;
    holds.large ||= kept.length - views > DRAW_ALL;
    if (named.size === 0) {
      holds.sequences += found.sequences.length;
      holds.enumTypes += found.enumTypes.length;
    }
  }
  return holds;
}

/**
 * documentName is the name a document's file is offered: its schema's, or the database's for several. It holds no
 * date, so the next export is the same file, and version control shows what changed.
 */
export function documentName(database: string, parts: Part[], extension: string): string {
  const [only] = parts;
  const named =
    parts.length === 1 && only ? only.schema : nameOf(database).replace(/\.[A-Za-z0-9]+$/, "");
  return `${fileNameOf(`${named}-schema`, "schema")}${extension}`;
}

/** waitsFor is what a document still waits for before it can start, or nothing. */
export function waitsFor(options: Options, holds: Holds): string {
  const { scope, schema, schemas, tables, path } = options;
  if (scope === "schemas" && schemas.length === 0) {
    return "Pick the schemas to document.";
  }
  if (scope === "tables" && tables.length === 0) {
    return "Pick the tables to document.";
  }
  if (holds.tables + holds.views === 0) {
    return scope === "schema"
      ? `${schema} has no table to document.`
      : "There is no table to document.";
  }
  return path.trim() === "" ? "Choose the file to write." : "";
}

/**
 * planOf is a layout's places alone: the file's boxes and keys are drawn by the binary from what it reads, so the
 * window sends numbers and names, never markup.
 */
export function planOf(
  layout: Layout,
): MessageInitShape<typeof SchemaDocumentPartSchema>["diagram"] {
  if (layout.edges.length === 0 || layout.nodes.filter((n) => n.table).length > DRAW_ALL) {
    return undefined;
  }
  return {
    width: layout.width,
    height: layout.height,
    boxes: layout.nodes.map(({ schema, name, x, y, width, height }) => ({
      schema,
      table: name,
      x,
      y,
      width,
      height,
    })),
    lines: layout.edges.map(({ key, points }) => ({
      table: key.table,
      name: key.name,
      columns: key.columns,
      points: points.map(({ x, y }) => ({ x, y })),
    })),
  };
}

/** requestOf is a document by the form's options: only the path the save dialog gave replaces a file. */
export function requestOf(
  connectionId: string,
  options: Options,
  layouts: ReadonlyMap<string, Layout>,
): MessageInitShape<typeof ExportSchemaDocumentRequestSchema> {
  const path = options.path.trim();
  return {
    connectionId,
    schemas: partsOf(options).map(({ schema, relations }) => {
      const layout = layouts.get(schema);
      return { schema, relations, diagram: layout && planOf(layout) };
    }),
    format: options.format.format,
    path,
    overwrite: options.chosen !== "" && path === options.chosen,
  };
}

/** Run is one document, as its events have told it so far. */
export interface Run extends Lifecycle {
  /** read and total count the tables, views, and sequences read, total being 0 until it is known. */
  read: number;
  total: number;
  done?: SchemaDocumentDone;
}

export const idle: Run = { phase: "idle", read: 0, total: 0, startTime: 0, endTime: 0 };

function told(run: Run, events: readonly ExportSchemaDocumentResponse[]): Run {
  let next = run;
  for (const { event } of events) {
    if (event.case === "progress") {
      next = { ...next, read: event.value.read, total: event.value.total };
    } else if (event.case === "done") {
      next = { ...next, done: event.value };
    }
  }
  return next;
}

/** reduce moves a document on by one step: once its file is in place it is done, whatever its stream ends with. */
export const reduce = reducer<Run, ExportSchemaDocumentResponse>({
  idle,
  told,
  clean: (run) => run.done !== undefined,
});
