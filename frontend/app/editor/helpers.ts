import {
  clearSnippet,
  completionStatus,
  hasNextSnippetField,
  hasPrevSnippetField,
  nextSnippetField,
  selectedCompletion,
  acceptCompletion,
  snippet as insertable,
  startCompletion,
  type Completion,
  type CompletionContext,
  type CompletionResult,
  type CompletionSource,
} from "@codemirror/autocomplete";
import { ensureSyntaxTree, syntaxTree } from "@codemirror/language";
import {
  Facet,
  Prec,
  StateEffect,
  EditorState,
  StateField,
  type Extension,
  type Text,
} from "@codemirror/state";
import {
  Decoration,
  EditorView,
  hoverTooltip,
  keymap,
  ViewPlugin,
  type DecorationSet,
  type ViewUpdate,
} from "@codemirror/view";
import { highlightCode } from "@lezer/highlight";

import type { OfferedSnippet } from "./built-in-snippets";
import { sqlDialect } from "./dialects";
import {
  expandStar,
  joinOffers,
  joinSchemas,
  knownFrom,
  laidOut,
  unknownIn,
  type Expansion,
  type ForeignKey,
  type Known,
} from "./expand";
import { saysNoWhere, withoutWhere, type NoWhere } from "./no-where";
import { joinAt, starAt, type Star } from "./resolve";
import { offeredAt, placeOf, templateOf } from "./snippets";
import { sqlHighlightStyle } from "./theme";
import { statementAt, statementsOf, tokensOf, type Statement } from "./tokens";

/** Helpers are what the SQL editor offers beside the names it completes, each on or off by a setting. */
export interface Helpers {
  /** dialect names CodeMirror's SQL dialect: EngineTraits'. */
  dialect: string;
  known: Known;
  /** star offers a *'s columns in its place. */
  star: boolean;
  /** foreignKeys reads the foreign keys of some schemas; undefined offers no joins. */
  foreignKeys?: (schemas: string[]) => Promise<ForeignKey[]>;
  snippets: readonly OfferedSnippet[];
  /** noWhere marks an UPDATE or a DELETE with no WHERE. */
  noWhere: boolean;
}

/** HelperStatus is what the editor tells of the cursor's place, for the bar and the palette. */
export interface HelperStatus {
  /** places is a snippet whose places are still to be filled in. */
  places: boolean;
  /** noWhere says what the statement at the cursor does without a WHERE. */
  noWhere?: string;
  /** star is a cursor right after a * that stands for columns, known or not. */
  star: boolean;
  /** selected is a selection to keep. */
  selected: boolean;
}

/** MOST_TEXT is the longest document whose statements are read as it is typed in. */
const MOST_TEXT = 200_000;

const helpersOf = Facet.define<Helpers, Helpers | undefined>({ combine: (values) => values[0] });

const read = new WeakMap<Text, Statement[]>();

/** statementsIn are the document's statements, or undefined for one too long to read, or not parsed yet. */
function statementsIn(state: EditorState): Statement[] | undefined {
  const { doc } = state;
  if (doc.length > MOST_TEXT) {
    return undefined;
  }
  const known = read.get(doc);
  if (known) {
    return known;
  }
  const tree = ensureSyntaxTree(state, doc.length, 50);
  if (!tree) {
    return undefined;
  }
  const slice = (from: number, to: number) => doc.sliceString(from, to);
  const statements = statementsOf(tokensOf(tree, slice, 0, doc.length), slice, doc.length);
  read.set(doc, statements);
  return statements;
}

/** statementText is the statement at a position, or the last one before it, without the semicolon that ends it. */
export function statementText(state: EditorState, pos: number): string {
  const statements = statementsIn(state) ?? [];
  const at = statementAt(statements, pos) ?? statements.findLast((s) => s.from <= pos);
  const [first, last] = [at?.tokens[0], at?.tokens.at(-1)];
  return first && last ? state.sliceDoc(first.from, last.to) : state.doc.toString();
}

/** starIn is the * the cursor is right after, with what is known in the document. */
function starIn(state: EditorState, pos: number): { star: Star; known: Known } | undefined {
  const helpers = state.facet(helpersOf);
  if (!helpers?.star || state.sliceDoc(pos - 1, pos) !== "*") {
    return undefined;
  }
  const statements = statementsIn(state);
  const statement = statements && statementAt(statements, pos);
  const star = statement && starAt(statement.tokens, pos);
  return star && { star, known: knownFrom(helpers.known, statements) };
}

/** expansionIn is the columns of the * the cursor is right after, where every one is known. */
function expansionIn(state: EditorState, pos: number): Expansion | undefined {
  const found = starIn(state, pos);
  return found && expandStar(found.known, found.star);
}

function writtenColumns(state: EditorState, { from, columns }: Expansion): string {
  return laidOut(columns, state.sliceDoc(state.doc.lineAt(from).from, from));
}

function writeColumns(view: EditorView, expansion: Expansion): void {
  const insert = writtenColumns(view.state, expansion);
  view.dispatch({
    changes: { from: expansion.from, to: expansion.to, insert },
    selection: { anchor: expansion.from + insert.length },
    scrollIntoView: true,
    userEvent: "input.complete",
  });
}

/** Offer is a completion of these helpers', which Tab accepts as Enter does. */
interface Offer extends Completion {
  helper: true;
}

/** sqlPanel is SQL in a completion's info panel, colored as the editor colors it. */
function sqlPanel(text: string, dialect: string, note = ""): Node {
  const panel = document.createElement("div");
  const code = panel.appendChild(document.createElement("pre"));
  code.className = "cm-helper-sql";
  highlightCode(
    text,
    sqlDialect(dialect).language.parser.parse(text),
    sqlHighlightStyle,
    (part, classes) => {
      const span = code.appendChild(document.createElement("span"));
      span.className = classes;
      span.textContent = part;
    },
    () => code.append("\n"),
  );
  if (note !== "") {
    panel.appendChild(document.createElement("p")).textContent = note;
  }
  return panel;
}

const starSource: CompletionSource = ({ state, pos }) => {
  const expansion = expansionIn(state, pos);
  if (!expansion) {
    return null;
  }
  const { columns, of } = expansion;
  const helpers = state.facet(helpersOf)!;
  const offer: Offer = {
    helper: true,
    label: "Expand * to columns",
    detail: `${columns.length} ${columns.length === 1 ? "column" : "columns"} of ${of}`,
    type: "property",
    info: () => sqlPanel(writtenColumns(state, expansion), helpers.dialect),
    apply: (view) => {
      const now = expansionIn(view.state, view.state.selection.main.head);
      if (now) {
        writeColumns(view, now);
      }
    },
  };
  return { from: pos, options: [offer], filter: false };
};

/** elsewhere is a source of names, which has nothing to say at a * that has columns to offer. */
export function elsewhere(source: CompletionSource): CompletionSource {
  return (context) => (expansionIn(context.state, context.pos) ? null : source(context));
}

const joinSource = async (context: CompletionContext): Promise<CompletionResult | null> => {
  const { state, pos } = context;
  const helpers = state.facet(helpersOf);
  const statements = helpers?.foreignKeys && statementsIn(state);
  const statement = statements && statementAt(statements, pos);
  const joining = statement && joinAt(statement.tokens, pos);
  if (!joining || inText(state, pos)) {
    return null;
  }
  const known = knownFrom(helpers!.known, statements);
  const schemas = joinSchemas(known, joining);
  if (schemas.length === 0) {
    return null;
  }
  const offers = joinOffers(known, joining, await helpers!.foreignKeys!(schemas));
  if (offers.length === 0) {
    return null;
  }
  return {
    from: joining.from,
    options: offers.map((offer, i): Offer => ({
      helper: true,
      label: offer.text,
      detail: `foreign key · ${offer.key}`,
      type: "type",
      boost: 99 - i,
      info: () => sqlPanel(offer.text, helpers!.dialect, `${offer.key}: ${offer.pairs}`),
    })),
    validFor: /^\w*$/,
  };
};

const TEXT = new Set(["String", "LineComment", "BlockComment", "QuotedIdentifier"]);

function inText(state: EditorState, pos: number): boolean {
  return TEXT.has(syntaxTree(state).resolveInner(pos, -1).name);
}

function snippetsAt(state: EditorState, from: number): readonly OfferedSnippet[] {
  const helpers = state.facet(helpersOf);
  if (!helpers || helpers.snippets.length === 0 || inText(state, from + 1)) {
    return [];
  }
  const statements = statementsIn(state);
  if (!statements) {
    return [];
  }
  const before = state.sliceDoc(Math.max(from - 200, 0), from);
  return offeredAt(helpers.snippets, placeOf(statementAt(statements, from), from, before));
}

const snippetSource: CompletionSource = (context) => {
  const { state } = context;
  const typed = context.matchBefore(/\w+/);
  if (!typed && !context.explicit) {
    return null;
  }
  const letters = typed?.text.toLowerCase() ?? "";
  const from = typed?.from ?? context.pos;
  const options = snippetsAt(state, from).map((offered): Offer => {
    const whole = offered.letters.toLowerCase() === letters;
    return {
      helper: true,
      label: offered.letters,
      detail: `snippet · ${offered.name}`,
      type: "text",
      boost: whole ? 99 : -1,
      info: () => sqlPanel(offered.sql, state.facet(helpersOf)!.dialect),
      apply: insertable(templateOf(offered.sql)),
    };
  });
  // Asked again at each letter: the one typed whole goes first.
  return options.length === 0 ? null : { from, options };
};

/** acceptWithTab takes the list's helper, or the snippet whose letters are typed whole; elsewhere Tab indents. */
function acceptWithTab(view: EditorView): boolean {
  const { state } = view;
  const selected = selectedCompletion(state) as Partial<Offer> | null;
  if (selected && (!selected.helper || acceptCompletion(view))) {
    return selected.helper === true;
  }
  // A list just opened takes no key yet, but letters typed whole need none.
  const { main } = state.selection;
  if (!main.empty || state.selection.ranges.length > 1 || state.readOnly) {
    return false;
  }
  const line = state.doc.lineAt(main.head);
  const typed = /\w+$/.exec(line.text.slice(0, main.head - line.from))?.[0];
  if (!typed || /^\w/.test(line.text.slice(main.head - line.from))) {
    return false;
  }
  const from = main.head - typed.length;
  const whole = snippetsAt(state, from).find(
    (s) => s.letters.toLowerCase() === typed.toLowerCase(),
  );
  if (!whole) {
    return false;
  }
  insertable(templateOf(whole.sql))(view, null, from, main.head);
  return true;
}

const RESTS = 200;

/** starOpener opens the list once the cursor has come to rest after a * whose columns are known, once a visit. */
const starOpener = ViewPlugin.fromClass(
  class {
    private timer = 0;
    private visited = -1;

    constructor(private readonly view: EditorView) {}

    update(update: ViewUpdate) {
      const { state } = update;
      const { main } = state.selection;
      const learned = update.startState.facet(helpersOf) !== state.facet(helpersOf);
      if (!update.docChanged && !update.selectionSet && !update.focusChanged && !learned) {
        return;
      }
      window.clearTimeout(this.timer);
      if (!main.empty || state.sliceDoc(main.head - 1, main.head) !== "*") {
        this.visited = -1;
        return;
      }
      if (this.visited === main.head) {
        return;
      }
      this.timer = window.setTimeout(() => {
        const { state: now, hasFocus } = this.view;
        if (hasFocus && completionStatus(now) === null && expansionIn(now, main.head)) {
          this.visited = main.head;
          startCompletion(this.view);
        }
      }, RESTS);
    }

    destroy() {
      window.clearTimeout(this.timer);
    }
  },
);

interface Marks {
  found: { from: number; to: number; mark: NoWhere }[];
  decorations: DecorationSet;
}

const setMarks = StateEffect.define<Marks["found"]>();

const underline = Decoration.mark({ class: "cm-no-where" });

const marksField = StateField.define<Marks>({
  create: () => ({ found: [], decorations: Decoration.none }),
  update(marks, tr) {
    for (const effect of tr.effects) {
      if (effect.is(setMarks)) {
        return {
          found: effect.value,
          decorations: Decoration.set(
            effect.value.map(({ mark }) => underline.range(mark.from, mark.to)),
          ),
        };
      }
    }
    if (!tr.docChanged || marks.found.length === 0) {
      return marks;
    }
    const moved = (at: number, assoc: number) => tr.changes.mapPos(at, assoc);
    return {
      found: marks.found.map(({ from, to, mark }) => ({
        from: moved(from, -1),
        to: moved(to, 1),
        mark: { ...mark, from: moved(mark.from, 1), to: moved(mark.to, -1) },
      })),
      decorations: marks.decorations.map(tr.changes),
    };
  },
  provide: (field) => EditorView.decorations.from(field, (marks) => marks.decorations),
});

const SETTLES = 300;

/** marker reads which statements have no WHERE once the typing has paused, so one being typed is not marked at each key. */
const marker = ViewPlugin.fromClass(
  class {
    private timer = 0;

    constructor(private readonly view: EditorView) {
      this.later(0);
    }

    update(update: ViewUpdate) {
      if (
        update.docChanged ||
        update.startState.facet(helpersOf) !== update.state.facet(helpersOf)
      ) {
        this.later(SETTLES);
      }
    }

    private later(ms: number) {
      window.clearTimeout(this.timer);
      this.timer = window.setTimeout(() => {
        const { state } = this.view;
        const helpers = state.facet(helpersOf);
        const statements = (helpers?.noWhere && statementsIn(state)) || [];
        const found = statements.flatMap((s) =>
          withoutWhere(s, helpers!.dialect).map((mark) => ({
            from: s.tokens[0]!.from,
            to: s.tokens.at(-1)!.to,
            mark,
          })),
        );
        if (found.length > 0 || state.field(marksField).found.length > 0) {
          this.view.dispatch({ effects: setMarks.of(found) });
        }
      }, ms);
    }

    destroy() {
      window.clearTimeout(this.timer);
    }
  },
);

const noWhereHover = hoverTooltip((view, pos) => {
  const found = view.state
    .field(marksField)
    .found.find(({ mark }) => mark.from <= pos && pos <= mark.to);
  return found
    ? {
        pos: found.mark.from,
        end: found.mark.to,
        create: () => {
          const dom = document.createElement("div");
          dom.className = "cm-no-where-says";
          dom.textContent = saysNoWhere(found.mark);
          return { dom };
        },
      }
    : null;
});

const inPlaces = (state: EditorState): boolean =>
  hasNextSnippetField(state) || hasPrevSnippetField(state);

function statusOf(state: EditorState): HelperStatus {
  const { main } = state.selection;
  const at = state
    .field(marksField)
    .found.filter(({ from, to }) => from <= main.head && main.head <= to);
  return {
    places: inPlaces(state),
    noWhere: at.length > 0 ? at.map(({ mark }) => saysNoWhere(mark)).join(" ") : undefined,
    star: main.empty && starIn(state, main.head) !== undefined,
    selected: !main.empty && state.sliceDoc(main.from, main.to).trim() !== "",
  };
}

const same = (a: HelperStatus, b: HelperStatus) =>
  a.places === b.places &&
  a.noWhere === b.noWhere &&
  a.star === b.star &&
  a.selected === b.selected;

/** tellStatus calls tell with each change of what the helpers say of the cursor's place. */
export function tellStatus(tell: (status: HelperStatus) => void): Extension {
  let last: HelperStatus = { places: false, star: false, selected: false };
  return EditorView.updateListener.of(({ state }) => {
    const next = statusOf(state);
    if (!same(last, next)) {
      last = next;
      tell(next);
    }
  });
}

/** oneCursor keeps the editor to one selection but while a snippet's places are open, where a name typed twice has two. */
const oneCursor = EditorState.transactionFilter.of((tr) =>
  tr.newSelection.ranges.length > 1 && !inPlaces(tr.state)
    ? [tr, { selection: tr.newSelection.asSingle(), sequential: true }]
    : tr,
);

/** helperState holds what the helpers keep across a change of what they know: it stands beside the language. */
export const helperState: Extension = [
  EditorState.allowMultipleSelections.of(true),
  oneCursor,
  marksField,
  marker,
  noWhereHover,
  starOpener,
  Prec.high(keymap.of([{ key: "Tab", run: acceptWithTab }])),
];

/** helperSources are the helpers' completions and what they know, which change with the catalog and the settings. */
export function helperSources(helpers: Helpers): Extension {
  const { language } = sqlDialect(helpers.dialect);
  return [
    helpersOf.of(helpers),
    [starSource, joinSource, elsewhere(snippetSource)].map((autocomplete) =>
      language.data.of({ autocomplete }),
    ),
  ];
}

/** expandAtCursor writes the columns of the * at the cursor; else it is the table that is not known, if one is named. */
export function expandAtCursor(view: EditorView): { unknown?: string } | undefined {
  const pos = view.state.selection.main.head;
  const expansion = expansionIn(view.state, pos);
  if (expansion) {
    writeColumns(view, expansion);
    return undefined;
  }
  const found = starIn(view.state, pos);
  return { unknown: found && unknownIn(found.known, found.star) };
}

/** insertSnippet writes a snippet over the selection, its first place selected. */
export function insertSnippet(view: EditorView, snippet: OfferedSnippet): void {
  const { from, to } = view.state.selection.main;
  insertable(templateOf(snippet.sql))(view, null, from, to);
}

export function nextPlace(view: EditorView): void {
  nextSnippetField(view);
}

export function endPlaces(view: EditorView): void {
  clearSnippet(view);
}
