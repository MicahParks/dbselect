import type { syntaxTree } from "@codemirror/language";

type Tree = ReturnType<typeof syntaxTree>;

/** Token is one piece of a statement outside its comments, as the dialect's own tokenizer divides it. */
export interface Token {
  /** word is a bare word, a keyword or a name, a variable's @ with it; mark is punctuation or an operator. */
  kind: "word" | "quoted" | "literal" | "mark";
  text: string;
  /** upper is a word in upper case, and empty for any other kind. */
  upper: string;
  from: number;
  to: number;
  /** depth counts the parentheses open around it; a parenthesis has the depth outside it. */
  depth: number;
}

/** Statement is one statement's tokens, without the semicolon that ends it. */
export interface Statement {
  tokens: Token[];
  /** from and to are where a position is this statement's: past the one before it, to its own end. */
  from: number;
  to: number;
  /** program is a statement within the definition of a trigger, a procedure, or a function. */
  program: boolean;
}

/** Slice reads the document: a string's slice, or a CodeMirror Text's sliceString. */
export type Slice = (from: number, to: number) => string;

const KINDS: Record<string, Token["kind"] | "skip"> = {
  LineComment: "skip",
  BlockComment: "skip",
  String: "literal",
  Number: "literal",
  Bits: "literal",
  Bytes: "literal",
  QuotedIdentifier: "quoted",
  Identifier: "word",
  Keyword: "word",
  Type: "word",
  Builtin: "word",
  Bool: "word",
  Null: "word",
  SpecialVar: "word",
};

/** tokensOf are the tokens between two positions, comments left out. A `;` closes every parenthesis left open. */
export function tokensOf(tree: Tree, slice: Slice, from: number, to: number): Token[] {
  const out: Token[] = [];
  let depth = 0;
  tree.iterate({
    from,
    to,
    enter: (node) => {
      if (node.node.firstChild) {
        return;
      }
      const kind = KINDS[node.name] ?? "mark";
      if (kind === "skip" || node.from === node.to || node.from < from || node.to > to) {
        return;
      }
      const text = slice(node.from, node.to);
      const last = out.at(-1);
      // A temporary table's # is no token of the dialect's: it is the name's first letter.
      if (last && last.text === "#" && last.to === node.from && kind === "word") {
        out[out.length - 1] = {
          ...last,
          kind: "word",
          text: `#${text}`,
          upper: `#${text.toUpperCase()}`,
          to: node.to,
        };
        return;
      }
      // A quote doubled within a quoted name ends one token and begins the next.
      if (kind === "quoted" && last?.kind === "quoted" && last.to === node.from) {
        out[out.length - 1] = { ...last, text: last.text + text, to: node.to };
        return;
      }
      if (text === ")") {
        depth = Math.max(depth - 1, 0);
      }
      if (text === ";") {
        depth = 0;
      }
      out.push({
        kind,
        text,
        upper: kind === "word" ? text.toUpperCase() : "",
        from: node.from,
        to: node.to,
        depth,
      });
      if (text === "(") {
        depth++;
      }
    },
  });
  return out;
}

const DEFINES = new Set(["CREATE", "ALTER", "RECREATE", "REPLACE"]);
const PROGRAMS = new Set(["TRIGGER", "PROCEDURE", "PROC", "FUNCTION", "EVENT", "PACKAGE", "TYPE"]);

/** aloneOnLine is a token its line holds nothing beside, as sqlcmd's GO and SQL*Plus's /. */
function aloneOnLine(token: Token, slice: Slice, length: number): boolean {
  const before = slice(Math.max(token.from - 200, 0), token.from);
  const after = slice(token.to, Math.min(token.to + 200, length));
  return /(^|\n)[ \t]*$/.test(before) && /^[ \t\r]*(\n|--|$)/.test(after);
}

/** statementsOf divides a document's tokens into statements: at semicolons, at T-SQL's GO, and at Oracle's lone /. */
export function statementsOf(tokens: Token[], slice: Slice, length: number): Statement[] {
  const out: Statement[] = [];
  let start = 0;
  let current: Token[] = [];
  let program = false;
  const end = (at: number, next: number, batch: boolean) => {
    if (current.length > 0) {
      const defines =
        DEFINES.has(current[0]!.upper) && current.slice(1, 8).some((t) => PROGRAMS.has(t.upper));
      program ||= defines;
      out.push({ tokens: current, from: start, to: at, program });
      // A program's body ends at the END of its own statement, or at its batch's end.
      if (batch || (current.length === 1 && current[0]!.upper === "END")) {
        program = false;
      }
    } else if (batch) {
      program = false;
    }
    start = next;
    current = [];
  };
  for (const token of tokens) {
    if (token.text === ";" && token.kind === "mark") {
      end(token.from, token.to, false);
    } else if (
      (token.upper === "GO" || (token.text === "/" && token.kind === "mark")) &&
      aloneOnLine(token, slice, length)
    ) {
      end(token.from, token.to, true);
    } else {
      current.push(token);
    }
  }
  end(length, length, false);
  return out;
}

/** statementAt is the statement a position is in or just after, before the next one's text. */
export function statementAt(statements: Statement[], pos: number): Statement | undefined {
  return statements.find((s) => s.from <= pos && pos <= s.to);
}
