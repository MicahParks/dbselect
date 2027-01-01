import { strToU8, zipSync } from "fflate";

import { TypeCategory, type ResultColumn } from "~/gen/dbselect/v1/result_pb";
import { cellText, type GridRow } from "./cells";

type Column = Pick<ResultColumn, "name" | "category">;

const xlsxMaxRows = 1_048_576;
const xlsxMaxColumns = 16_384;
const xlsxMaxCellLength = 32_767;
const xlsxMaxColumnWidth = 50;

const style = {
  header: 1,
  date: 2,
  dateTime: 3,
  dateTimeFraction: 4,
  time: 5,
  timeFraction: 6,
} as const;

type Value = { kind: "number"; v: number; s?: number } | { kind: "text"; v: string };

const msPerDay = 86_400_000;
const excelEpoch = Date.UTC(1899, 11, 30);
const dateRe = /^(\d{4})-(\d{2})-(\d{2})$/;
const dateTimeRe = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?$/;
const timeRe = /^(\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?$/;
const numberRe = /^-?(\d+)(?:\.(\d+))?(?:[eE][-+]?\d+)?$/;

function daySerial(year: number, month: number, day: number): number | null {
  if (year < 1900 || month < 1 || month > 12 || day < 1) {
    return null;
  }
  const t = Date.UTC(year, month - 1, day);
  if (new Date(t).getUTCDate() !== day) {
    return null;
  }
  const days = (t - excelEpoch) / msPerDay;
  return days < 61 ? null : days;
}

function dayFraction(h: number, m: number, s: number, f: string | undefined): number | null {
  if (h > 23 || m > 59 || s > 59) {
    return null;
  }
  return (h * 3600 + m * 60 + s + (f ? Number(`0.${f}`) : 0)) / 86_400;
}

function dateValue(text: string): Value | null {
  let m = dateRe.exec(text);
  if (m) {
    const day = daySerial(Number(m[1]), Number(m[2]), Number(m[3]));
    return day === null ? null : { kind: "number", v: day, s: style.date };
  }
  m = dateTimeRe.exec(text);
  if (m) {
    const day = daySerial(Number(m[1]), Number(m[2]), Number(m[3]));
    const time = dayFraction(Number(m[4]), Number(m[5]), Number(m[6]), m[7]);
    return day === null || time === null
      ? null
      : { kind: "number", v: day + time, s: m[7] ? style.dateTimeFraction : style.dateTime };
  }
  m = timeRe.exec(text);
  if (m) {
    const time = dayFraction(Number(m[1]), Number(m[2]), Number(m[3]), m[4]);
    return time === null
      ? null
      : { kind: "number", v: time, s: m[4] ? style.timeFraction : style.time };
  }
  return null;
}

function numberValue(text: string): Value | null {
  const m = numberRe.exec(text);
  if (!m) {
    return null;
  }
  const digits = (m[1] + (m[2] ?? "")).replace(/^0+/, "").replace(/0+$/, "");
  const v = Number(text);
  return digits.length <= 15 && Number.isFinite(v) && (v !== 0 || digits === "")
    ? { kind: "number", v }
    : null;
}

function typedValue(category: TypeCategory, text: string): Value {
  const typed =
    category === TypeCategory.NUMBER
      ? numberValue(text)
      : category === TypeCategory.DATETIME
        ? dateValue(text)
        : null;
  return typed ?? { kind: "text", v: text };
}

function escapeXml(text: string): string {
  return text.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
}

function escapeAttr(text: string): string {
  return escapeXml(text).replaceAll('"', "&quot;");
}

/** escapeCellText keeps a value whole through Excel's reading: a literal _xHHHH_ is escaped, and so is a character XML forbids. */
function escapeCellText(text: string): string {
  return escapeXml(
    text
      .replace(/_(?=x[0-9A-Fa-f]{4}_)/g, "_x005F_")
      .replace(
        /[\u0000-\u0008\u000b\u000c\u000e-\u001f\ufffe\uffff]/g,
        (c) => `_x${c.charCodeAt(0).toString(16).toUpperCase().padStart(4, "0")}_`,
      ),
  );
}

/** shownLength is how many characters a cell shows: a date's its format's, a number's its digits, text its longest line. */
function shownLength(value: Value): number {
  if (value.kind === "text") {
    return value.v.split("\n").reduce((longest, line) => Math.max(longest, line.length), 0);
  }
  return value.s ? dateFormats[value.s - style.date]!.length : String(value.v).length;
}

function columnName(col: number): string {
  let name = "";
  for (let n = col + 1; n > 0; n = Math.floor((n - 1) / 26)) {
    name = String.fromCharCode(65 + ((n - 1) % 26)) + name;
  }
  return name;
}

/** sheetName is a name Excel takes for a sheet: none of \ / ? * [ ] :, no quote at either end, at most 31 characters. */
export function sheetName(name: string): string {
  const safe = name
    .replace(/[\\/?*[\]:]/g, "-")
    .slice(0, 31)
    .replace(/^'+|'+$/g, "");
  return safe === "" || safe.toLowerCase() === "history" ? "Sheet1" : safe;
}

function cellXml(ref: string, value: Value, textStyle?: number): string {
  if (value.kind === "number") {
    return `<c r="${ref}"${value.s ? ` s="${value.s}"` : ""}><v>${value.v}</v></c>`;
  }
  const s = textStyle ? ` s="${textStyle}"` : "";
  return `<c r="${ref}"${s} t="inlineStr"><is><t xml:space="preserve">${escapeCellText(value.v)}</t></is></c>`;
}

function cutText(text: string): string {
  if (text.length <= xlsxMaxCellLength) {
    return text;
  }
  const high = text.charCodeAt(xlsxMaxCellLength - 1);
  return text.slice(
    0,
    high >= 0xd800 && high <= 0xdbff ? xlsxMaxCellLength - 1 : xlsxMaxCellLength,
  );
}

const contentTypes =
  '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
  '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">' +
  '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>' +
  '<Default Extension="xml" ContentType="application/xml"/>' +
  '<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>' +
  '<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>' +
  '<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>' +
  "</Types>";

const rootRels =
  '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
  '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
  '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>' +
  "</Relationships>";

const workbookRels =
  '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
  '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
  '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>' +
  '<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>' +
  "</Relationships>";

const dateFormats = [
  "yyyy-mm-dd",
  "yyyy-mm-dd hh:mm:ss",
  "yyyy-mm-dd hh:mm:ss.000",
  "hh:mm:ss",
  "hh:mm:ss.000",
];

const styles =
  '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
  '<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">' +
  `<numFmts count="${dateFormats.length}">` +
  dateFormats.map((f, i) => `<numFmt numFmtId="${164 + i}" formatCode="${f}"/>`).join("") +
  "</numFmts>" +
  '<fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts>' +
  '<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>' +
  '<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>' +
  '<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>' +
  `<cellXfs count="${2 + dateFormats.length}">` +
  '<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>' +
  '<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>' +
  dateFormats
    .map(
      (_, i) =>
        `<xf numFmtId="${164 + i}" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>`,
    )
    .join("") +
  "</cellXfs>" +
  '<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>' +
  "</styleSheet>";

function workbook(sheet: string): string {
  return (
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
    '<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">' +
    // dbSelect keeps the empty rows of a file it wrote itself: a result's row that is all NULL.
    '<fileVersion appName="dbSelect"/>' +
    `<sheets><sheet name="${escapeAttr(sheet)}" sheetId="1" r:id="rId1"/></sheets>` +
    "</workbook>"
  );
}

/**
 * resultXlsx is a result as one sheet of an .xlsx workbook named sheet: a bold, frozen header row of the column names,
 * then a row a result row, a number or a date a typed cell where Excel holds it exactly, everything else text, NULL an
 * empty cell, each column as wide as its longest value up to 50 characters. cut counts the cells shortened to Excel's
 * 32,767 characters. A result past Excel's rows or columns throws.
 */
export function resultXlsx(
  sheet: string,
  columns: Column[],
  rows: GridRow[],
): { file: Uint8Array<ArrayBuffer>; cut: number } {
  if (rows.length + 1 > xlsxMaxRows || columns.length > xlsxMaxColumns) {
    throw new RangeError(
      `Excel holds ${xlsxMaxRows.toLocaleString("en-US")} rows and ${xlsxMaxColumns.toLocaleString("en-US")} columns`,
    );
  }
  const refs = columns.map((_, i) => columnName(i));
  let cut = 0;
  const text = (v: string): Value => {
    const kept = cutText(v);
    if (kept.length < v.length) {
      cut++;
    }
    return { kind: "text", v: kept };
  };
  const widths = columns.map(() => 0);
  const shown = (i: number, value: Value): Value => {
    widths[i] = Math.max(widths[i]!, shownLength(value));
    return value;
  };
  const sheetRows = [
    `<row r="1">${columns.map((c, i) => cellXml(`${refs[i]}1`, shown(i, text(c.name)), style.header)).join("")}</row>`,
  ];
  rows.forEach((row, r) => {
    const n = r + 2;
    const cells = columns.map((c, i) => {
      const v = cellText(row, i);
      if (v === null) {
        return "";
      }
      const value = typedValue(c.category, v);
      return cellXml(`${refs[i]}${n}`, shown(i, value.kind === "text" ? text(value.v) : value));
    });
    sheetRows.push(`<row r="${n}">${cells.join("")}</row>`);
  });
  const cols = widths.map(
    (w, i) =>
      `<col min="${i + 1}" max="${i + 1}" width="${Math.min(w, xlsxMaxColumnWidth) + 2}" customWidth="1"/>`,
  );
  const out = [
    '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>',
    '<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">',
    '<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>',
    columns.length > 0 ? `<cols>${cols.join("")}</cols>` : "",
    "<sheetData>",
    ...sheetRows,
    "</sheetData></worksheet>",
  ];
  const file = zipSync({
    "[Content_Types].xml": strToU8(contentTypes),
    "_rels/.rels": strToU8(rootRels),
    "xl/workbook.xml": strToU8(workbook(sheetName(sheet))),
    "xl/_rels/workbook.xml.rels": strToU8(workbookRels),
    "xl/styles.xml": strToU8(styles),
    "xl/worksheets/sheet1.xml": strToU8(out.join("")),
  }) as Uint8Array<ArrayBuffer>;
  return { file, cut };
}
