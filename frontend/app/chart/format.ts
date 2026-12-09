import { NumberStyle } from "~/gen/dbselect/v1/chart_pb";
import type { FormatSpec } from "./spec";

/** UNITS are ECMA-402's sanctioned units, the ones every browser formats. Two may be joined by -per-. */
export const UNITS = [
  "acre",
  "bit",
  "byte",
  "celsius",
  "centimeter",
  "day",
  "degree",
  "fahrenheit",
  "fluid-ounce",
  "foot",
  "gallon",
  "gigabit",
  "gigabyte",
  "gram",
  "hectare",
  "hour",
  "inch",
  "kilobit",
  "kilobyte",
  "kilogram",
  "kilometer",
  "liter",
  "megabit",
  "megabyte",
  "meter",
  "microsecond",
  "mile",
  "mile-scandinavian",
  "milliliter",
  "millimeter",
  "millisecond",
  "minute",
  "month",
  "nanosecond",
  "ounce",
  "percent",
  "petabyte",
  "pound",
  "second",
  "stone",
  "terabit",
  "terabyte",
  "week",
  "yard",
  "year",
];

const styles: Record<NumberStyle, Intl.NumberFormatOptions["style"]> = {
  [NumberStyle.UNSPECIFIED]: "decimal",
  [NumberStyle.CURRENCY]: "currency",
  [NumberStyle.PERCENT]: "percent",
  [NumberStyle.UNIT]: "unit",
};

/** Formatter writes a number for a tooltip or an axis. */
export type Formatter = (n: number) => string;

/**
 * formatter is a format's writer, or undefined for none: a number is then written as Chart.js writes it. A format
 * the browser refuses, a currency still being typed, is none too.
 */
export function formatter(format: FormatSpec | undefined): Formatter | undefined {
  if (!format) {
    return undefined;
  }
  const options: Intl.NumberFormatOptions = {
    style: styles[format.style],
    notation: format.compact ? "compact" : "standard",
  };
  if (format.style === NumberStyle.CURRENCY) {
    options.currency = format.currency;
  }
  if (format.style === NumberStyle.UNIT) {
    options.unit = format.unit;
  }
  if (format.decimals !== undefined) {
    options.minimumFractionDigits = format.decimals;
    options.maximumFractionDigits = format.decimals;
  }
  try {
    const intl = new Intl.NumberFormat(undefined, options);
    return (n) => intl.format(n);
  } catch {
    return undefined;
  }
}
