/** Field is one value of a CSV row. An empty field that was not quoted is null: the file gave it no value. */
export type Field = string | null;

export const DELIMITERS = [",", ";", "\t", "|"];

/** CsvParser reads CSV text given to it in pieces of any size, a quoted field or a line ending cut anywhere. */
export class CsvParser {
  private field = "";
  private quoted = false;
  private inQuotes = false;
  /** quote is a quote met inside a quoted field: the next character says whether it ends the field. */
  private quote = false;
  private afterReturn = false;
  private row: Field[] = [];
  private rows: Field[][] = [];

  constructor(private readonly delimiter: string) {}

  /** push takes the next text and returns the rows it completed. A blank line is no row. */
  push(text: string): Field[][] {
    // from is where the characters not yet added to the field begin.
    let from = 0;
    for (let i = 0; i < text.length; i++) {
      const c = text[i];
      if (this.quote) {
        this.quote = false;
        if (c === '"') {
          // A doubled quote is one quote of the value: this one.
          from = i;
          continue;
        }
        this.inQuotes = false;
      }
      if (this.inQuotes) {
        if (c === '"') {
          this.field += text.slice(from, i);
          from = i + 1;
          this.quote = true;
        }
        continue;
      }
      if (this.afterReturn) {
        this.afterReturn = false;
        if (c === "\n") {
          from = i + 1;
          continue;
        }
      }
      if (c === '"' && !this.quoted && this.field === "" && from === i) {
        this.inQuotes = true;
        this.quoted = true;
        from = i + 1;
      } else if (c === this.delimiter) {
        this.field += text.slice(from, i);
        from = i + 1;
        this.endField();
      } else if (c === "\n" || c === "\r") {
        this.field += text.slice(from, i);
        from = i + 1;
        this.endRow();
        this.afterReturn = c === "\r";
      }
    }
    this.field += text.slice(from);
    const done = this.rows;
    this.rows = [];
    return done;
  }

  /** end returns the last row, which no line ending closed. */
  end(): Field[][] {
    if (this.inQuotes && !this.quote) {
      throw new Error("The file ends inside a quoted value.");
    }
    this.afterReturn = false;
    if (this.field !== "" || this.quoted || this.row.length > 0) {
      this.endRow();
    }
    const done = this.rows;
    this.rows = [];
    return done;
  }

  private endField() {
    this.row.push(this.quoted || this.field !== "" ? this.field : null);
    this.field = "";
    this.quoted = false;
    this.inQuotes = false;
    this.quote = false;
  }

  private endRow() {
    this.endField();
    if (this.row.length > 1 || this.row[0] !== null) {
      this.rows.push(this.row);
    }
    this.row = [];
  }
}

/** parseCsv reads a file's text as rows, some each time text arrives. */
export async function* parseCsv(
  text: AsyncIterable<string>,
  delimiter: string,
): AsyncGenerator<Field[][]> {
  const parser = new CsvParser(delimiter);
  for await (const piece of text) {
    const rows = parser.push(piece);
    if (rows.length > 0) {
      yield rows;
    }
  }
  const rows = parser.end();
  if (rows.length > 0) {
    yield rows;
  }
}

/**
 * detectDelimiter picks the delimiter that splits a file's first rows into the most fields, the same number in
 * each. Text no delimiter splits evenly is taken as comma's.
 */
export function detectDelimiter(sample: string): string {
  let best = ",";
  let most = 1;
  for (const delimiter of DELIMITERS) {
    const rows = new CsvParser(delimiter).push(sample).slice(0, 10);
    const fields = rows[0]?.length ?? 0;
    if (fields > most && rows.every((row) => row.length === fields)) {
      best = delimiter;
      most = fields;
    }
  }
  return best;
}
