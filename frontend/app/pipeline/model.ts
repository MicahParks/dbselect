import { isFieldSet } from "@bufbuild/protobuf";

import {
  PipelinePreviewSchema,
  PipelineRefusal,
  PipelineSample,
  type Pipeline,
  type PipelinePreview,
  type PipelineStage,
} from "~/gen/dbselect/v1/pipeline_pb";
import { changeBetween, countOf, formatCount, utf16Index, type Change } from "~/lib/text";

/** Range is a place in the query's text, in UTF-16 units. */
interface Range {
  from: number;
  to: number;
}

/**
 * shownAt is where the pipeline each tab shows begins, for a tab left and come back to: its editor is made again, the
 * cursor at the text's start.
 */
export const shownAt = new Map<string, number>();

/** Card is one stage as the page draws it: where its text is now, and what the server read there last. */
export interface Card extends Range {
  /** id stays the stage's own while it is edited and moved. */
  id: number;
  /** operator is as the server read it, empty for an entry that is no stage or cannot be read. */
  operator: string;
  off: boolean;
  /** braces is the stage itself without its comments, as places in the text that was read. */
  braces: Range;
  fault?: string;
  writes: boolean;
  writesInto: string;
  reads: string[];
}

/** Broken is a card whose text, as it is typed, leaves a pipeline that cannot be read. */
interface Broken {
  id: number;
  message: string;
}

/**
 * Live is a pipeline and the text it is in. The text runs ahead of the reading: the cards' places go along with each
 * change, and settle when the server has read it.
 */
export interface Live {
  text: string;
  cards: Card[];
  /** read is the text the cards were read from. */
  read: string;
  pipeline?: Pipeline;
  /** statement and array are the statement's place and that between its brackets, in read. */
  statement: Range;
  array: Range;
  broken?: Broken;
  /** refused is why there are no cards. */
  refused?: { kind: PipelineRefusal; message: string; at: number };
  /** touched is the card typed in since the last reading. */
  touched?: number;
}

const nowhere: Range = { from: 0, to: 0 };

export function liveOf(text: string): Live {
  return { text, cards: [], read: "", statement: nowhere, array: nowhere };
}

/** carried is a pipeline whose text changed elsewhere than in a card: each card keeps the part of it left. */
export function carried(live: Live, text: string): Live {
  const change = changeBetween(live.text, text);
  const grown = change.insert.length - (change.to - change.from);
  const moved = (at: number, end: boolean) =>
    at < change.from || (at === change.from && !end)
      ? at
      : at >= change.to
        ? at + grown
        : end
          ? change.from + change.insert.length
          : change.from;
  return {
    ...live,
    text,
    cards: live.cards.map((card) => ({
      ...card,
      from: moved(card.from, false),
      to: Math.max(moved(card.from, false), moved(card.to, true)),
    })),
  };
}

/**
 * typed is a pipeline after a card's own text was changed, and the change to the query's text that does it. A line
 * comment typed at a card's end is given its line's end, or it would take the comma after it.
 */
export function typed(
  live: Live,
  id: number,
  next: string,
  endsInLineComment: boolean,
): { live: Live; change: Change } | undefined {
  const index = live.cards.findIndex((c) => c.id === id);
  const card = live.cards[index];
  if (!card) {
    return undefined;
  }
  const before = live.text.slice(card.from, card.to);
  if (before === next) {
    return undefined;
  }
  const inside = changeBetween(before, next);
  const after = live.text.slice(card.to);
  const guard = endsInLineComment && !/^[ \t]*(\r?\n|$)/.test(after) ? "\n" : "";
  const change = guard
    ? { from: card.from + inside.from, to: card.to, insert: next.slice(inside.from) + guard }
    : { from: card.from + inside.from, to: card.from + inside.to, insert: inside.insert };
  const text = live.text.slice(0, change.from) + change.insert + live.text.slice(change.to);
  const grown = text.length - live.text.length;
  return {
    change,
    live: {
      ...live,
      text,
      touched: id,
      cards: live.cards.map((c, i) =>
        i < index
          ? c
          : i === index
            ? { ...c, to: c.from + next.length }
            : { ...c, from: c.from + grown, to: c.to + grown },
      ),
    },
  };
}

const bare = (text: string) => text.replace(/^\s*\/\/ ?|[\s,]/gm, "");

let made = 0;

/**
 * adopted is the pipeline as the server read it from text, the one there is now or an edit's. A card that is still there keeps its id,
 * whatever place it has. A text that cannot be read while a card is typed in leaves the cards, that one marked.
 */
export function adopted(live: Live, pipeline: Pipeline, text = live.text): Live {
  const at = (codePoints: number) => utf16Index(text, codePoints);
  const range = (offset: number, length: number) => {
    const from = at(offset);
    return { from, to: from + utf16Index(text.slice(from), length) };
  };
  if (pipeline.refusal !== PipelineRefusal.UNSPECIFIED) {
    const message = pipeline.fault?.message ?? "";
    const shown = live.cards.find((c) => c.id === live.touched);
    if (shown && pipeline.refusal === PipelineRefusal.UNREADABLE) {
      return { ...live, broken: { id: shown.id, message } };
    }
    return {
      ...liveOf(text),
      read: text,
      pipeline,
      refused: { kind: pipeline.refusal, message, at: at(pipeline.fault?.offset ?? 0) },
    };
  }
  const read = pipeline.stages.map((stage) => cardOf(stage, range));
  const left = new Set(live.cards);
  const ids = new Array<number | undefined>(read.length);
  const take = (i: number, card: Card | undefined) => {
    if (card && left.delete(card)) {
      ids[i] = card.id;
    }
  };
  const words = (card: Range, of: string) => bare(of.slice(card.from, card.to));
  const old = new Map(live.cards.map((card) => [card, words(card, live.text)]));
  read.forEach((card, i) => {
    const there = live.cards[i];
    if (there && old.get(there) === words(card, text)) {
      take(i, there);
    }
  });
  read.forEach((card, i) => {
    if (ids[i] === undefined) {
      take(
        i,
        [...left].find((c) => old.get(c) === words(card, text)),
      );
    }
  });
  if (read.length === live.cards.length) {
    read.forEach((_, i) => ids[i] === undefined && take(i, [...left][0]));
  }
  return {
    text,
    read: text,
    pipeline,
    statement: range(pipeline.offset, pipeline.length),
    array: range(pipeline.stagesOffset, pipeline.stagesLength),
    cards: read.map((card, i) => ({ ...card, id: ids[i] ?? ++made })),
  };
}

function cardOf(
  stage: PipelineStage,
  range: (offset: number, length: number) => Range,
): Omit<Card, "id"> {
  return {
    ...range(stage.offset, stage.length),
    braces: range(stage.bracesOffset, stage.bracesLength),
    operator: stage.operator,
    off: stage.off,
    fault: stage.fault?.message,
    writes: stage.writes,
    writesInto: stage.writesInto,
    reads: stage.reads,
  };
}

/** without is the text with a card's stage taken out, for a pipeline the server cannot read to do it. */
export function without(live: Live, id: number): string {
  const card = live.cards.find((c) => c.id === id);
  if (!card) {
    return live.text;
  }
  const after = live.text.slice(card.to).replace(/^\s*,/, "");
  return live.text.slice(0, card.from) + after.replace(/^[ \t]*\r?\n[ \t]*/, "");
}

/** throughStage is the statement cut after a card's stage, to run it to there, and its place in the text. */
export function throughStage(live: Live, index: number): { text: string; offset: number } {
  const card = live.cards[index]!;
  return {
    text:
      live.read.slice(live.statement.from, card.braces.to) +
      live.read.slice(live.array.to, live.statement.to),
    offset: live.statement.from,
  };
}

/** blockedBy is the first card that cannot be read, which holds back a change of any other. */
export function blockedBy(live: Live): { index: number; message: string } | undefined {
  const index = live.cards.findIndex((c) => c.id === live.broken?.id || c.fault !== undefined);
  return index < 0
    ? undefined
    : { index, message: live.broken?.message ?? live.cards[index]!.fault ?? "" };
}

/** nameOf is a card's operator, or what it is where it has none. */
export function nameOf(card: Card): string {
  return card.operator || (card.fault === undefined ? "not a stage" : "a stage");
}

/**
 * previewKey is all a stage's preview depends on: the statement around the pipeline, and the stages to it that are
 * on, each with its place, which an answer names it by. A change after a stage leaves what comes out of it as it was,
 * and so does one of a comment.
 */
export function previewKey(live: Live, index: number): string {
  const { read, statement, array } = live;
  return [
    read.slice(statement.from, array.from),
    ...live.cards
      .slice(0, index + 1)
      .flatMap((c, i) => (c.off ? [] : [`${i}:${read.slice(c.braces.from, c.braces.to)}`])),
    read.slice(array.to, statement.to),
  ].join("\u0000");
}

/** drawsAgain says a stage's preview takes a sample of its own: those after it read the same one. */
export function drawsAgain(cards: readonly Card[], index: number): boolean {
  const on = cards.slice(0, index + 1).filter((c) => !c.off);
  return on.length === 1 || on.every((c) => c.operator === "$match");
}

/** State is what a card shows in its documents' place. */
export type State =
  | { is: "off" | "writes" | "unread" | "stopped" | "idle" | "reading" | "timedOut" }
  | { is: "waits"; on: number; why: "reading" | "refused" | "writes" | "unread" | "stopped" }
  | { is: "refused"; preview: PipelinePreview }
  | { is: "failed"; error: unknown }
  | { is: "done"; preview: PipelinePreview };

/** Answer is what is known of a stage's preview: its documents, why there are none, or neither yet. */
export interface Answer {
  preview?: PipelinePreview;
  error?: unknown;
  reading: boolean;
  stopped: boolean;
  /** asked is a preview asked for, where they are not read as the text changes. */
  asked: boolean;
}

/**
 * statesOf is each card's state, and the one whose preview is next. Previews go one at a time and in order, so a
 * stage waits on the first before it that has no answer.
 */
export function statesOf(
  live: Live,
  answers: readonly Answer[],
  auto: boolean,
): { states: State[]; next: number } {
  let next = -1;
  let held: Extract<State, { is: "waits" }> | undefined;
  const states = live.cards.map((card, i): State => {
    if (card.off) {
      return { is: "off" };
    }
    if (held) {
      return held;
    }
    const { preview, error, reading, stopped, asked } = answers[i]!;
    if (card.id === live.broken?.id || card.fault !== undefined) {
      held = { is: "waits", on: i, why: "unread" };
      return { is: "unread" };
    }
    if (card.writes) {
      held = { is: "waits", on: i, why: "writes" };
      return { is: "writes" };
    }
    if (error) {
      held = { is: "waits", on: i, why: "refused" };
      return { is: "failed", error };
    }
    if (preview?.error) {
      const at = isFieldSet(preview, PipelinePreviewSchema.field.stage) ? preview.stage : i;
      held = { is: "waits", on: at, why: "refused" };
      return { is: "refused", preview };
    }
    if (preview?.timedOut) {
      return { is: "timedOut" };
    }
    if (preview) {
      return { is: "done", preview };
    }
    if (stopped) {
      held = { is: "waits", on: i, why: "stopped" };
      return { is: "stopped" };
    }
    if (reading) {
      held = { is: "waits", on: i, why: "reading" };
      return { is: "reading" };
    }
    if (!auto && !asked) {
      return { is: "idle" };
    }
    next = i;
    held = { is: "waits", on: i, why: "reading" };
    return { is: "reading" };
  });
  return { states, next };
}

/** waitText says what a card waits for. */
export function waitText(on: number, why: Extract<State, { is: "waits" }>["why"]): string {
  const stage = `stage ${on + 1}`;
  switch (why) {
    case "refused":
      return `Stage ${on + 1} was refused, so nothing reaches this one.`;
    case "writes":
      return `Stage ${on + 1} writes, so a preview stops before it and nothing reaches this one.`;
    case "stopped":
      return `The preview of ${stage} was stopped, so nothing reaches this one.`;
    default:
      return `Waits on ${stage}.`;
  }
}

/** SAMPLES are what the previews can read, in the words of the bar. */
export const SAMPLES = [
  { value: "first", sample: PipelineSample.FIRST },
  { value: "random", sample: PipelineSample.RANDOM },
  { value: "whole", sample: PipelineSample.WHOLE },
] as const;
export type SampleChoice = (typeof SAMPLES)[number]["value"];

export function sampleOf(choice: SampleChoice | undefined): PipelineSample {
  return SAMPLES.find((s) => s.value === choice)?.sample ?? PipelineSample.FIRST;
}

export function sampleLabel(choice: SampleChoice, size: number): string {
  return choice === "whole"
    ? "The whole collection"
    : choice === "random"
      ? `A random ${formatCount(size)} documents`
      : `The first ${formatCount(size)} documents`;
}

/** ANSWER_NEEDS_ALL are the stages whose answer changes with every document that reaches them. */
const ANSWER_NEEDS_ALL = new Set([
  "$group",
  "$bucket",
  "$bucketAuto",
  "$count",
  "$sortByCount",
  "$facet",
  "$setWindowFields",
  "$sort",
  "$limit",
  "$skip",
  "$densify",
  "$fill",
]);

/** Said is what a card says of its documents: where they came from, and what that means for them. */
export interface Said {
  chip: string;
  /** sample is a part of what there is. */
  sample: boolean;
  line: string;
  notes: string[];
  /** countable offers to read to the end. */
  countable: boolean;
  /** widen offers the whole collection, where a sample gave nothing. */
  widen: boolean;
}

/** saidOf puts a preview's documents in words: a sample is always called one, and no figure of it a count of all. */
export function saidOf(
  preview: PipelinePreview,
  card: Pick<Card, "operator" | "reads">,
  collection: string,
  counted?: bigint,
): Said {
  const shown = preview.documents.length;
  const known =
    counted ?? (isFieldSet(preview, PipelinePreviewSchema.field.out) ? preview.out : undefined);
  const some =
    known === undefined
      ? `The first ${formatCount(shown)} out`
      : `${formatCount(shown)} of ${preview.outCapped ? "more than " : ""}${formatCount(known)} out`;
  const size = isFieldSet(preview, PipelinePreviewSchema.field.sampleSize) ? preview.sampleSize : 0;
  const cut = isFieldSet(preview, PipelinePreviewSchema.field.cut) ? preview.cut : 0;
  if (size === 0) {
    return {
      chip: collection === "" ? "whole" : "whole collection",
      sample: false,
      line: `${some}.`,
      notes: [],
      countable: known === undefined,
      widen: false,
    };
  }
  if (preview.readAll) {
    const all = countOf(preview.read, "document");
    return {
      chip: "whole collection",
      sample: false,
      line: `${
        cut === 0
          ? `${collection} holds ${all}, all read.`
          : `${all} of ${collection} ${preview.read === 1 ? "passes" : "pass"} ${cut === 1 ? "stage 1" : `stages 1 to ${cut}`}, all read.`
      } ${some}.`,
      notes: [],
      countable: false,
      widen: false,
    };
  }
  const drawn = preview.sample === PipelineSample.RANDOM ? "a random" : "the first";
  const passing = cut === 0 ? "" : ` that pass ${cut === 1 ? "stage 1" : `stages 1 to ${cut}`}`;
  const documents = `${formatCount(size)} documents of ${collection}${passing}`;
  const notes: string[] = [];
  if (ANSWER_NEEDS_ALL.has(card.operator)) {
    notes.push(`Worked out from the ${formatCount(size)} read, not from all of ${collection}.`);
  }
  if (card.reads.length > 0) {
    const read = card.reads.join(" and ");
    notes.push(
      `${read} ${card.reads.length === 1 ? "is" : "are"} read whole; only ${collection} is a sample.`,
    );
  }
  if (shown === 0) {
    return {
      chip: "sample",
      sample: true,
      line: `None of ${drawn} ${documents} came out. All of ${collection} may give some.`,
      notes,
      countable: false,
      widen: true,
    };
  }
  return {
    chip: "sample",
    sample: true,
    line: `${some}, from ${drawn} ${documents}.${
      preview.sample === PipelineSample.RANDOM ? " Another read picks others." : ""
    }`,
    notes,
    countable: false,
    widen: false,
  };
}

/** headNote says over the cards what the previews read. */
export function headNote(live: Live, choice: SampleChoice, size: number, seconds: number): string {
  const collection = live.pipeline?.collection ?? "";
  if (collection === "") {
    return `Previews read what the first stage makes, for at most ${seconds} seconds a stage.`;
  }
  if (choice === "whole") {
    return `Previews read all of ${collection}, for at most ${seconds} seconds a stage.`;
  }
  const on = live.cards.filter((c) => !c.off);
  const other = on.findIndex((c) => c.operator !== "$match");
  const lead = other < 0 ? on.length : other;
  const last = lead > 0 ? live.cards.indexOf(on[lead - 1]!) + 1 : 0;
  const passing = last === 0 ? "" : ` that pass ${last === 1 ? "stage 1" : `stages 1 to ${last}`}`;
  const drawn = choice === "random" ? "a random" : "the first";
  return `Previews read ${drawn} ${formatCount(size)} documents of ${collection}${passing}. Run reads all of it.`;
}

/** writeText says what a stage that writes does, and that only Run does it. */
export function writeText(card: Pick<Card, "operator" | "writesInto">): string {
  const into = card.writesInto || "a collection";
  const does =
    card.operator === "$out"
      ? `$out replaces ${into} with what reaches this stage.`
      : card.operator === "$merge"
        ? `$merge writes what reaches this stage into ${into}.`
        : `${card.operator || "This stage"} holds a stage that writes into ${into}.`;
  return `${does} A preview never runs it: only Run does.`;
}

/** collectionCall is a collection as the console names it after db. */
export function collectionCall(name: string): string {
  return /^[A-Za-z_][\w$]*(\.[A-Za-z_][\w$]*)*$/.test(name)
    ? `db.${name}`
    : `db.getCollection(${JSON.stringify(name)})`;
}
