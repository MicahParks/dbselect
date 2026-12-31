import type { Completion, CompletionContext, CompletionResult } from "@codemirror/autocomplete";
import { LanguageSupport, StreamLanguage, type StringStream } from "@codemirror/language";

import { RelationKind, type Schema } from "~/gen/dbselect/v1/catalog_pb";

/**
 * The MongoDB console's language: mongosh's shape, db.<collection>.<method>(…) with Extended JSON arguments and
 * mongosh's constructors, a command document alone, use, show, and a transaction's calls. The server reads it
 * (internal/engine/mongodb/shell.go); this highlights and completes it.
 */

const constructors = [
  "ObjectId",
  "ISODate",
  "Date",
  "NumberLong",
  "NumberInt",
  "NumberDecimal",
  "Double",
  "UUID",
  "BinData",
  "Timestamp",
  "MinKey",
  "MaxKey",
  "RegExp",
];
const words = ["db", "use", "show", "new"];

interface State {
  /** comment is a block comment that runs past a line. */
  comment: boolean;
}

function token(stream: StringStream, state: State): string | null {
  if (state.comment) {
    state.comment = !stream.skipTo("*/");
    if (state.comment) {
      stream.skipToEnd();
    } else {
      stream.next();
      stream.next();
    }
    return "comment";
  }
  if (stream.eatSpace()) {
    return null;
  }
  if (stream.match("//")) {
    stream.skipToEnd();
    return "comment";
  }
  if (stream.match("/*")) {
    state.comment = true;
    return token(stream, state) ?? "comment";
  }
  const quote = stream.peek();
  if (quote === '"' || quote === "'") {
    stream.next();
    let escaped = false;
    for (let c = stream.next(); c !== undefined; c = stream.next()) {
      if (c === quote && !escaped) {
        break;
      }
      escaped = !escaped && c === "\\";
    }
    return "string";
  }
  if (stream.match(/^\/(?:[^/\\\n[]|\\.|\[(?:[^\]\\\n]|\\.)*\])+\/[a-z]*/)) {
    return "string.special";
  }
  if (
    stream.match(/^-?(?:0x[0-9a-fA-F]+|\d[\d_]*(?:\.\d*)?(?:[eE][+-]?\d+)?|\.\d+(?:[eE][+-]?\d+)?)/)
  ) {
    return "number";
  }
  if (stream.match(/^\$[\w$]*/)) {
    return "keyword";
  }
  const word = stream.match(/^[A-Za-z_][\w$]*/) as RegExpMatchArray | null;
  if (word) {
    const w = word[0];
    if (["true", "false"].includes(w)) {
      return "bool";
    }
    if (["null", "undefined", "NaN", "Infinity"].includes(w)) {
      return "null";
    }
    if (words.includes(w)) {
      return "keyword";
    }
    if (constructors.includes(w)) {
      return "typeName";
    }
    return stream.peek() === "("
      ? "function(propertyName)"
      : stream.peek() === ":"
        ? "propertyName"
        : "name";
  }
  stream.next();
  return "punctuation";
}

const language = StreamLanguage.define<State>({
  name: "mongodb",
  startState: () => ({ comment: false }),
  copyState: (s) => ({ ...s }),
  token,
  languageData: { commentTokens: { line: "//", block: { open: "/*", close: "*/" } } },
});

const dbMethods = [
  "getCollection",
  "getSiblingDB",
  "runCommand",
  "adminCommand",
  "getCollectionNames",
  "getCollectionInfos",
  "createCollection",
  "createView",
  "dropDatabase",
  "aggregate",
  "stats",
  "version",
  "getName",
];
const collectionMethods = [
  "find",
  "findOne",
  "aggregate",
  "countDocuments",
  "estimatedDocumentCount",
  "distinct",
  "insertOne",
  "insertMany",
  "updateOne",
  "updateMany",
  "replaceOne",
  "deleteOne",
  "deleteMany",
  "findOneAndUpdate",
  "findOneAndReplace",
  "findOneAndDelete",
  "createIndex",
  "dropIndex",
  "dropIndexes",
  "getIndexes",
  "drop",
  "renameCollection",
  "stats",
];
const cursorMethods = [
  "sort",
  "limit",
  "skip",
  "projection",
  "hint",
  "collation",
  "batchSize",
  "maxTimeMS",
  "comment",
  "allowDiskUse",
  "count",
  "toArray",
  "explain",
];
const operators = [
  // Query operators.
  "$eq",
  "$ne",
  "$gt",
  "$gte",
  "$lt",
  "$lte",
  "$in",
  "$nin",
  "$and",
  "$or",
  "$nor",
  "$not",
  "$exists",
  "$type",
  "$regex",
  "$options",
  "$elemMatch",
  "$size",
  "$all",
  "$expr",
  "$text",
  "$search",
  "$mod",
  "$jsonSchema",
  "$near",
  "$geoWithin",
  // Update operators.
  "$set",
  "$unset",
  "$inc",
  "$mul",
  "$rename",
  "$min",
  "$max",
  "$currentDate",
  "$setOnInsert",
  "$push",
  "$pull",
  "$pullAll",
  "$addToSet",
  "$pop",
  "$each",
  "$position",
  "$slice",
  // Aggregation stages.
  "$match",
  "$group",
  "$project",
  "$sort",
  "$limit",
  "$skip",
  "$unwind",
  "$lookup",
  "$addFields",
  "$count",
  "$facet",
  "$bucket",
  "$bucketAuto",
  "$sortByCount",
  "$replaceRoot",
  "$replaceWith",
  "$sample",
  "$out",
  "$merge",
  "$unionWith",
  "$setWindowFields",
  "$densify",
  "$fill",
  "$documents",
  "$collStats",
  "$indexStats",
  "$currentOp",
  "$graphLookup",
  "$redact",
  "$geoNear",
  "$searchMeta",
  "$vectorSearch",
  "$rankFusion",
  "$scoreFusion",
  "$score",
  "$changeStream",
  "$changeStreamSplitLargeEvent",
  "$planCacheStats",
  "$listSearchIndexes",
  "$listCatalog",
  "$listClusterCatalog",
  "$listLocalSessions",
  "$listSessions",
  "$listSampledQueries",
  "$querySettings",
  "$queryStats",
  "$shardedDataDistribution",
  "$listExtensions",
  // Expressions and accumulators.
  "$sum",
  "$avg",
  "$first",
  "$last",
  "$push",
  "$cond",
  "$ifNull",
  "$switch",
  "$concat",
  "$substr",
  "$toLower",
  "$toUpper",
  "$toString",
  "$toInt",
  "$toDouble",
  "$toDate",
  "$dateToString",
  "$dateTrunc",
  "$year",
  "$month",
  "$dayOfMonth",
  "$hour",
  "$add",
  "$subtract",
  "$multiply",
  "$divide",
  "$round",
  "$arrayElemAt",
  "$filter",
  "$map",
  "$reduce",
  "$size",
  "$getField",
  "$literal",
  "$mergeObjects",
  "$objectToArray",
];
const statementWords = [
  "db",
  "use",
  "show",
  "startTransaction()",
  "commitTransaction()",
  "abortTransaction()",
];

/** MongoCatalog is what completion offers names from: the databases, and the console's default one. */
export interface MongoCatalog {
  schemas: Schema[];
  defaultSchema: string;
}

function collections(catalog: MongoCatalog, database: string): Completion[] {
  const schema = catalog.schemas.find((s) => s.name === database);
  return (schema?.relations ?? []).map((r) => ({
    label: r.name,
    type: "class",
    detail: r.kind === RelationKind.VIEW ? "view" : "collection",
    apply: /^[A-Za-z_$][\w$]*$/.test(r.name) ? r.name : `getCollection(${JSON.stringify(r.name)})`,
  }));
}

function fields(catalog: MongoCatalog, database: string, collection: string): Completion[] {
  const schema = catalog.schemas.find((s) => s.name === database);
  const relation = schema?.relations.find((r) => r.name === collection);
  return (relation?.columns ?? []).map((name) => ({ label: name, type: "property" }));
}

const named = (labels: string[], type: string): Completion[] =>
  labels.map((label) => ({ label, type }));

/** operatorOptions are the operators, each once: a few are of two kinds. */
const operatorOptions = named([...new Set(operators)], "keyword");

/** statementBefore is the statement the cursor is in: the text since the last semicolon or blank line. */
function statementBefore(text: string): string {
  const cut = Math.max(text.lastIndexOf(";"), text.lastIndexOf("\n\n"));
  return text.slice(cut + 1);
}

/** where reads a statement's database and collection: db.getSiblingDB("x").name, db.getCollection("name"). */
function where(statement: string, catalog: MongoCatalog): { database: string; collection: string } {
  let database = catalog.defaultSchema;
  const sibling = /db\s*\.\s*getSiblingDB\(\s*["']([^"']+)["']\s*\)/.exec(statement);
  if (sibling) {
    database = sibling[1]!;
  }
  const rest = statement.replace(/db\s*\.\s*getSiblingDB\(\s*["'][^"']+["']\s*\)/, "db");
  const byName = /db\s*\.\s*getCollection\(\s*["']([^"']+)["']\s*\)/.exec(rest);
  const byDot = /db\s*\.\s*([A-Za-z_][\w$.]*?)\s*\.\s*[A-Za-z_]\w*\s*\(/.exec(rest);
  return { database, collection: byName?.[1] ?? byDot?.[1] ?? "" };
}

/**
 * mongoCompletion offers what the cursor may take: a collection after db., a method after it, an operator after $, and
 * a collection's fields at a key. lead is the statement before a document that holds only a part of it.
 */
export function mongoCompletion(catalog: MongoCatalog | undefined, lead?: () => string) {
  return (context: CompletionContext): CompletionResult | null => {
    const cat = catalog ?? { schemas: [], defaultSchema: "" };
    const line = context.state.sliceDoc(0, context.pos);
    const statement = statementBefore(line);
    const word = context.matchBefore(/[$\w]*$/);
    const from = word ? word.from : context.pos;
    const before = statement.slice(0, statement.length - (context.pos - from)).replace(/\s+$/, "");
    const typed = word?.text ?? "";
    if (typed === "" && !context.explicit && !before.endsWith(".")) {
      return null;
    }
    if (typed.startsWith("$")) {
      return { from, options: operatorOptions, validFor: /^\$\w*$/ };
    }
    const sibling = /db\s*\.\s*getSiblingDB\(\s*["']([^"']+)["']\s*\)\s*\.$/.exec(before);
    if (/(^|[^\w$.])db\s*\.$/.test(before) || sibling) {
      const database = sibling ? sibling[1]! : cat.defaultSchema;
      return {
        from,
        options: [...collections(cat, database), ...named(dbMethods, "method")],
        validFor: /^\w*$/,
      };
    }
    if (/\)\s*\.$/.test(before) && /\.\s*(find|aggregate)\s*\(/.test(before)) {
      return { from, options: named(cursorMethods, "method"), validFor: /^\w*$/ };
    }
    if (
      /(^|[^\w$])db\s*\.\s*(getCollection\(\s*["'][^"']+["']\s*\)|[A-Za-z_][\w$.]*)\s*\.$/.test(
        before,
      )
    ) {
      return { from, options: named(collectionMethods, "method"), validFor: /^\w*$/ };
    }
    if (/[{,]\s*$/.test(before)) {
      const { database, collection } = where(lead?.() ?? statement, cat);
      return {
        from,
        options: [...fields(cat, database, collection), ...operatorOptions],
        validFor: /^[$\w]*$/,
      };
    }
    if (/^\s*$/.test(before)) {
      return {
        from,
        options: [...named(statementWords, "keyword"), ...named(constructors, "type")],
      };
    }
    return { from, options: named(constructors, "type"), validFor: /^\w*$/ };
  };
}

/** mongodb is the language with its completion over the catalog. */
export function mongodb(catalog: MongoCatalog | undefined, lead?: () => string): LanguageSupport {
  return new LanguageSupport(
    language,
    language.data.of({ autocomplete: mongoCompletion(catalog, lead) }),
  );
}
