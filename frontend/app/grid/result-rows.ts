import { CellClass, type Row } from "~/gen/dbselect/v1/result_pb";
import { field, setCell, type GridRow, type Rows } from "./cells";

/** A cell is its text, null for NULL, and undefined for a field its document lacks. */
export type Value = string | null | undefined;

/** RowSort is one column a result's rows are ordered by: as numbers where the column holds them, else as text. */
export interface RowSort {
  col: number;
  desc: boolean;
  numeric: boolean;
}

// A chunk's rows share one array of cells, so no array grows past what the engine keeps packed however many rows
// and columns a result has, and a row arriving copies none before it.
const CHUNK_BITS = 10;
const CHUNK_ROWS = 1 << CHUNK_BITS;
const CHUNK_MASK = CHUNK_ROWS - 1;

/** StoredRows are rows by their index and their columns', which a grid, an export, or a chart reads as it needs them. */
export abstract class StoredRows implements Rows {
  abstract readonly length: number;
  /** moves is a store whose new rows may come before the ones it held, so a row's index is its own only at the end. */
  readonly moves: boolean = false;
  private readonly fields: string[];
  /** lacking is what a cell without a field is called, where its row lacks a column and not a document its field. */
  protected readonly lacking?: string;
  protected sorted?: { key: string; length: number; order: Uint32Array };

  constructor(readonly width: number) {
    this.fields = Array.from({ length: width }, (_, col) => field(col));
  }

  abstract value(row: number, col: number): Value;
  /** classOf is what a value is, where neither its text nor its column tells. */
  abstract classOf(row: number, col: number): CellClass | undefined;
  /** inexactOf is why a value's text, written back, would store another. */
  abstract inexactOf(row: number, col: number): string | undefined;

  /** at is the row at an index of the result, as a grid draws it. */
  at(index: number): GridRow | undefined {
    if (index < 0 || index >= this.length) {
      return undefined;
    }
    const out: GridRow = { __i: index };
    if (this.lacking) {
      out.__lacking = this.lacking;
    }
    for (let col = 0; col < this.width; col++) {
      const value = this.value(index, col);
      if (value !== undefined) {
        out[this.fields[col]!] = value;
      }
      const is = this.classOf(index, col);
      const inexact = this.inexactOf(index, col);
      if (is !== undefined || inexact !== undefined) {
        setCell(out, col, value, is, inexact);
      }
    }
    return out;
  }

  /** page is the rows from start to end, of the result as it came or in an order of it. */
  page(start: number, end: number, order?: Uint32Array): GridRow[] {
    const out: GridRow[] = [];
    for (let i = Math.max(start, 0); i < Math.min(end, order?.length ?? this.length); i++) {
      out.push(this.at(order ? order[i]! : i)!);
    }
    return out;
  }

  /** cells is every row's values, a field its document lacks as NULL: what a chart draws. */
  cells(): (string | null)[][] {
    const out: (string | null)[][] = [];
    for (let row = 0; row < this.length; row++) {
      const values: (string | null)[] = [];
      for (let col = 0; col < this.width; col++) {
        values.push(this.value(row, col) ?? null);
      }
      out.push(values);
    }
    return out;
  }

  /**
   * order is the rows' indexes sorted, undefined for no sort. Text compares without case, by code unit; numbers by
   * value, with text among them as the greatest. NULL is the least value, a field its document lacks is last
   * whichever way, and rows that tie keep the order they came in. The last order is kept until rows arrive or the
   * sort changes.
   */
  order(sort: RowSort[]): Uint32Array | undefined {
    if (sort.length === 0) {
      return undefined;
    }
    const key = sort.map((s) => `${s.col}${s.desc ? "d" : "a"}${s.numeric ? "n" : "t"}`).join(",");
    if (this.sorted?.key === key && this.sorted.length === this.length) {
      return this.sorted.order;
    }
    const compares = sort.map((s) => this.comparer(s));
    const order = new Uint32Array(this.length);
    for (let i = 0; i < order.length; i++) {
      order[i] = i;
    }
    order.sort((a, b) => {
      for (const compare of compares) {
        const by = compare(a, b);
        if (by !== 0) {
          return by;
        }
      }
      return a - b;
    });
    this.sorted = { key, length: this.length, order };
    return order;
  }

  /** comparer reads a column's values once, as what they sort by, and compares two rows by them. */
  private comparer({ col, desc, numeric }: RowSort): (a: number, b: number) => number {
    const absent = new Uint8Array(this.length);
    const texts = new Array<string>(this.length);
    const numbers = numeric ? new Float64Array(this.length) : undefined;
    for (let row = 0; row < this.length; row++) {
      const value = this.value(row, col);
      if (value === undefined) {
        absent[row] = 1;
      }
      texts[row] = value?.toLowerCase() ?? "";
      if (numbers) {
        numbers[row] = value == null ? -Infinity : value.trim() === "" ? NaN : Number(value);
      }
    }
    const way = desc ? -1 : 1;
    return (a, b) => {
      if (absent[a] !== absent[b]) {
        return absent[a]! - absent[b]!;
      }
      if (numbers) {
        const x = numbers[a]!;
        const y = numbers[b]!;
        if (x !== y && !(Number.isNaN(x) && Number.isNaN(y))) {
          return Number.isNaN(x) ? way : Number.isNaN(y) ? -way : x < y ? -way : way;
        }
      }
      const x = texts[a]!;
      const y = texts[b]!;
      return x === y ? 0 : x < y ? -way : way;
    };
  }
}

/**
 * ResultRows holds a result's rows as they arrive, appended in place: a cell is its text and nothing else, so a
 * million rows cost their text.
 */
export class ResultRows extends StoredRows {
  length = 0;
  private readonly chunks: Value[][] = [];
  /** classes are the few cells' whose text does not tell what they are, by their place in the result. */
  private readonly classes = new Map<number, CellClass>();
  private readonly inexact = new Map<number, string>();

  append(rows: Row[]): void {
    for (const row of rows) {
      let chunk = this.chunks[this.length >> CHUNK_BITS];
      if (!chunk) {
        chunk = [];
        this.chunks.push(chunk);
      }
      for (let col = 0; col < this.width; col++) {
        const cell = row.cells[col];
        chunk.push(!cell || cell.absent ? undefined : cell.isNull ? null : cell.text);
        if (cell && cell.class !== CellClass.UNSPECIFIED) {
          this.classes.set(this.length * this.width + col, cell.class);
        }
        if (cell && cell.inexact !== "") {
          this.inexact.set(this.length * this.width + col, cell.inexact);
        }
      }
      this.length++;
    }
  }

  value(row: number, col: number): Value {
    return this.chunks[row >> CHUNK_BITS]?.[(row & CHUNK_MASK) * this.width + col];
  }

  classOf(row: number, col: number): CellClass | undefined {
    return this.classes.size === 0 ? undefined : this.classes.get(row * this.width + col);
  }

  inexactOf(row: number, col: number): string | undefined {
    return this.inexact.size === 0 ? undefined : this.inexact.get(row * this.width + col);
  }
}
