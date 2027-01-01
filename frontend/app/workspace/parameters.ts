import type { MessageInitShape } from "@bufbuild/protobuf";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { useEffect, useState, useSyncExternalStore } from "react";

import type { Misplacement, Placeholder } from "~/gen/dbselect/v1/dbselect_service_pb";
import { ParameterType, type QueryParameterSchema } from "~/gen/dbselect/v1/result_pb";
import { client } from "~/lib/api";
import { listenerSet } from "~/lib/listeners";
import { ofConnection, ofTab, type TabPlace } from "./tab-place";

/** Parameter is what a query tab holds for one :name: the text typed, or a blank chosen in its place. */
export interface Parameter {
  type: ParameterType;
  text: string;
  /** blank is NULL or the empty text, which a field with nothing in it is not until it is said. */
  blank?: "null" | "empty";
}

/** Parameters are a tab's by name, or what a run was given of them. */
export type Parameters = ReadonlyMap<string, Parameter>;

/** TypeChoice is one way to send a value: its word, and what an empty field asks for. */
export interface TypeChoice {
  type: ParameterType;
  label: string;
  asks: string;
  hint?: string;
}

export const TYPES: TypeChoice[] = [
  {
    type: ParameterType.AUTO,
    label: "Auto",
    asks: "value",
    hint: "the database decides its type",
  },
  { type: ParameterType.TEXT, label: "Text", asks: "value" },
  { type: ParameterType.NUMBER, label: "Number", asks: "value" },
  { type: ParameterType.BOOLEAN, label: "Boolean", asks: "true or false" },
  { type: ParameterType.DATE, label: "Date", asks: "YYYY-MM-DD" },
  { type: ParameterType.DATE_TIME, label: "Date and time", asks: "YYYY-MM-DD HH:MM:SS" },
];

export function choiceOf(type: ParameterType): TypeChoice {
  return TYPES.find((t) => t.type === type) ?? TYPES[0]!;
}

const unset: Parameter = { type: ParameterType.AUTO, text: "" };
const none: Parameters = new Map();

// The values are the customer's data: they live in this page's memory alone, never beside the tab's text, which the
// browser stores.
const tabs = new Map<TabPlace, Parameters>();
const listeners = listenerSet();

export function parametersOf(place: TabPlace): Parameters {
  return tabs.get(place) ?? none;
}

export function parameterOf(parameters: Parameters, name: string): Parameter {
  return parameters.get(name) ?? unset;
}

export function useParameters(place: TabPlace): Parameters {
  return useSyncExternalStore(
    listeners.subscribe,
    () => parametersOf(place),
    () => none,
  );
}

export function setParameter(place: TabPlace, name: string, change: Partial<Parameter>): void {
  const now = parametersOf(place);
  tabs.set(place, new Map(now).set(name, { ...parameterOf(now, name), ...change }));
  listeners.notify();
}

/** forgetParameters drops a tab's values, as it closes. */
export function forgetParameters(tabId: string): void {
  drop(ofTab(tabs.keys(), tabId));
}

/** forgetConnectionParameters drops the values of a closed connection's tabs. */
export function forgetConnectionParameters(connectionId: string): void {
  drop(ofConnection(tabs.keys(), connectionId));
}

function drop(places: TabPlace[]): void {
  if (places.length > 0) {
    places.forEach((place) => tabs.delete(place));
    listeners.notify();
  }
}

function isFilled(parameter: Parameter): boolean {
  return parameter.blank !== undefined || parameter.text !== "";
}

/** requested are the values a run is sent: the ones filled. The empty text is text whatever type is chosen. */
export function requested(parameters: Parameters): MessageInitShape<typeof QueryParameterSchema>[] {
  return [...parameters]
    .filter(([, parameter]) => isFilled(parameter))
    .map(([name, { type, text, blank }]) => ({
      name,
      type: blank === "empty" ? ParameterType.TEXT : type,
      text: blank ? "" : text,
      isNull: blank === "null",
    }));
}

/** valueText is a value in the words the page shows it by. */
export function valueText({ text, blank }: Parameter): string {
  return blank === "null" ? "NULL" : blank === "empty" ? "empty text" : text;
}

/** Asked is one parameter of a text: its name, and why the database may refuse one where it stands. */
export interface Asked {
  name: string;
  misplacement: Misplacement;
}

/** askedOf are the parameters of a text's placeholders, each once, where it is first used. */
export function askedOf(
  placeholders: readonly Pick<Placeholder, "name" | "misplacement">[],
): Asked[] {
  const asked = new Map<string, Asked>();
  for (const { name, misplacement } of placeholders) {
    const first = asked.get(name);
    asked.set(name, { name, misplacement: first?.misplacement || misplacement });
  }
  return [...asked.values()];
}

const SETTLED_AFTER = 300;

/** mayHold spares the server a text that names nothing after a colon or an ampersand. */
export function mayHold(sql: string): boolean {
  return /(:['"]?|&)[\p{L}_]/u.test(sql);
}

/** placeholder is a parameter's name as the text writes it: SQL*Plus's holds its own &. */
export function placeholder(name: string): string {
  return name.startsWith("&") ? name : `:${name}`;
}

/** useAsked are the parameters of a tab's text as it is typed, a pause behind the last key; on is whether to look. */
export function useAsked(connectionId: string, sql: string, on: boolean): Asked[] {
  const [settled, setSettled] = useState(sql);
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(sql), SETTLED_AFTER);
    return () => window.clearTimeout(timer);
  }, [sql]);
  const look = on && mayHold(settled);
  const { data } = useQuery<Asked[]>({
    queryKey: ["placeholders", connectionId, settled],
    queryFn: ({ signal }) =>
      client
        .listPlaceholders({ connectionId, sql: settled }, { signal })
        .then((found) => askedOf(found.placeholders)),
    enabled: look,
    placeholderData: keepPreviousData,
    staleTime: Infinity,
    gcTime: 0,
  });
  return look && data ? data : nothing;
}

const nothing: Asked[] = [];

/** Needs are the parameters a run was refused for: those with no value, and those whose value is not of their type. */
export interface Needs {
  missing: string[];
  unreadable: string[];
  /** round tells one refusal from the next, which asks for the focus again. */
  round: number;
}

/** stillAsked is a refusal without the parameters its text no longer names. */
export function stillAsked(needs: Needs | null, asked: Asked[]): Needs | null {
  const gone = [...(needs?.missing ?? []), ...(needs?.unreadable ?? [])].filter(
    (name) => !asked.some((a) => a.name === name),
  );
  return gone.reduce(answered, needs);
}

/** answered is a refusal with one of its parameters seen to, or nothing once each is. */
export function answered(needs: Needs | null, name: string): Needs | null {
  if (!needs || !(needs.missing.includes(name) || needs.unreadable.includes(name))) {
    return needs;
  }
  const missing = needs.missing.filter((n) => n !== name);
  const unreadable = needs.unreadable.filter((n) => n !== name);
  return missing.length + unreadable.length > 0 ? { ...needs, missing, unreadable } : null;
}
