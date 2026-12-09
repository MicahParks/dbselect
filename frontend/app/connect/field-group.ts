import type { Draft } from "./draft";

/** FieldsProps is what a group of the connection form's fields is given: the draft, and the way to change it. */
export interface FieldsProps {
  draft: Draft;
  set: (patch: Partial<Draft>) => void;
}
