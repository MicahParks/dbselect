import { create } from "@bufbuild/protobuf";

import { type RelationDetails, RelationDetailsSchema } from "~/gen/dbselect/v1/catalog_pb";
import { listenerSet } from "~/lib/listeners";
import { tableId } from "~/table/store";
import { type StructureChanges, type StructureStore, unchanged } from "~/table/structure";
import { type DesignedTable, type Staged, unstaged } from "./design";

/** Step is one act on a schema's staged changes, which undo takes back whole. */
export interface Step {
  /** label says what it did, as "foreign key orders.customer_id to customers". */
  label: string;
  /** table is the box it was on, by its id. */
  table: string;
  before: Staged;
  after: Staged;
  /** field is the field it is typed in, whose further typing is the same step. */
  field?: string;
}

interface Designing {
  /** on is the diagram's Design, which a tab left and come back to finds as it was. */
  on: boolean;
  created: readonly DesignedTable[];
  dropped: ReadonlySet<string>;
  /** read holds each table with staged changes as it was when they were staged: what Apply holds the database to. */
  read: ReadonlyMap<string, RelationDetails>;
  steps: readonly Step[];
  /** at is how many of the steps are done; those after it were undone. */
  at: number;
}

const blank: Designing = {
  on: false,
  created: [],
  dropped: unstaged.dropped,
  read: new Map(),
  steps: [],
  at: 0,
};

const sameMap = <V>(a: ReadonlyMap<string, V>, b: ReadonlyMap<string, V>) =>
  a.size === b.size && [...a].every(([k, v]) => b.get(k) === v);
const sameSet = (a: ReadonlySet<string>, b: ReadonlySet<string>) =>
  a.size === b.size && [...a].every((k) => b.has(k));
const same = (a: Staged, b: Staged) =>
  a.created.length === b.created.length &&
  a.created.every((t, i) => t === b.created[i]) &&
  sameSet(a.dropped, b.dropped) &&
  sameMap(a.changes, b.changes);

/** Design is what a schema's diagram draws and offers of its staged changes. */
export interface Design {
  on: boolean;
  staged: Staged;
  /** undo and redo are the steps they would take, where there is one. */
  undo?: Step;
  redo?: Step;
}

/**
 * DesignStore holds what one connection's ER diagrams stage, by schema: the tables to make and to drop, and the
 * steps undo takes back. The changes to a table the database has are the StructureStore's, so its Structure tab
 * shows them and stages into the same.
 */
export class DesignStore {
  private schemas = new Map<string, Designing>();
  private drawn = new Map<string, Design>();
  private listeners = listenerSet();
  private writing = false;

  constructor(private readonly structure: StructureStore) {
    structure.subscribe(() => {
      if (!this.writing) {
        this.changedElsewhere();
      }
    });
  }

  subscribe = this.listeners.subscribe;

  nextId(): number {
    return this.structure.nextId();
  }

  /** tableCount is how many tables wait to be made or dropped. */
  tableCount = (): number => {
    let n = 0;
    for (const d of this.schemas.values()) {
      n += d.created.length + d.dropped.size;
    }
    return n;
  };

  /** design is a schema's staged changes and steps: the same value until one changes. */
  design(schema: string): Design {
    const d = this.held(schema);
    const last = this.drawn.get(schema);
    const now = this.staged(schema);
    const staged = last && same(last.staged, now) ? last.staged : now;
    const undo = d.steps[d.at - 1];
    const redo = d.steps[d.at];
    const { on } = d;
    if (last?.staged === staged && last.undo === undo && last.redo === redo && last.on === on) {
      return last;
    }
    const next = { on, staged, undo, redo };
    this.drawn.set(schema, next);
    return next;
  }

  /** turn puts a schema's diagram in Design, or takes it out: what is staged stays. */
  turn(schema: string, on: boolean) {
    this.put(schema, { ...this.held(schema), on });
  }

  /** readOf is a table as it was when changes were first staged on it. */
  readOf(schema: string, table: string): RelationDetails | undefined {
    return this.held(schema).read.get(table);
  }

  /** untracked are the schema's tables that its Structure tab changed and no diagram has read. */
  untracked(schema: string): string[] {
    const { read } = this.held(schema);
    return this.changedIn(schema).filter((name) => !read.has(name));
  }

  /** track takes tables as the database has them now: what is staged on each from here on is staged against that. */
  track(schema: string, relations: readonly RelationDetails[]) {
    const d = this.held(schema);
    const read = new Map(d.read);
    for (const r of relations) {
      read.set(r.name, r);
    }
    this.put(schema, { ...d, read });
  }

  /**
   * act does one step: change makes the staged changes that follow. relations are the tables it stages on, as they
   * were read for it: one that had nothing staged is staged against what was read.
   */
  act(
    schema: string,
    step: { label: string; table: string; field?: string; relations?: readonly RelationDetails[] },
    change: (s: Staged) => Staged,
  ) {
    const before = this.design(schema).staged;
    const after = change(before);
    if (same(before, after)) {
      return;
    }
    const d = this.held(schema);
    const read = new Map(d.read);
    for (const r of step.relations ?? []) {
      if (!before.changes.has(r.name) && !before.dropped.has(r.name)) {
        read.set(r.name, r);
      }
    }
    const done = d.steps.slice(0, d.at);
    const last = done.at(-1);
    const typing = step.field !== undefined && last?.field === step.field;
    const { label, table, field } = step;
    const steps = typing
      ? [...done.slice(0, -1), { ...last, label, after }]
      : [...done, { label, table, field, before, after }];
    this.write(schema, { ...d, read, steps, at: steps.length }, after);
  }

  /** typed ends a field's step: what is typed in it next is another. */
  typed(schema: string) {
    const d = this.held(schema);
    const last = d.steps[d.at - 1];
    if (last?.field !== undefined) {
      const steps = [...d.steps];
      steps[d.at - 1] = { ...last, field: undefined };
      this.put(schema, { ...d, steps });
    }
  }

  undo(schema: string): Step | undefined {
    const d = this.held(schema);
    const step = d.steps[d.at - 1];
    if (step) {
      this.write(schema, { ...d, at: d.at - 1 }, step.before);
    }
    return step;
  }

  redo(schema: string): Step | undefined {
    const d = this.held(schema);
    const step = d.steps[d.at];
    if (step) {
      this.write(schema, { ...d, at: d.at + 1 }, step.after);
    }
    return step;
  }

  /**
   * settle puts what still waits in place of what did, once some of it is applied, and starts the steps again. A table
   * just made counts from here, and is held as its name alone, which no table equals, until track has it as read.
   */
  settle(schema: string, staged: Staged) {
    const d = this.held(schema);
    const read = new Map(d.read);
    for (const name of staged.changes.keys()) {
      if (!read.has(name)) {
        read.set(name, create(RelationDetailsSchema, { name }));
      }
    }
    this.write(schema, { ...d, read, steps: [], at: 0 }, staged);
  }

  discard(schema: string) {
    this.write(schema, { ...blank, on: this.held(schema).on }, unstaged);
  }

  private held(schema: string): Designing {
    return this.schemas.get(schema) ?? blank;
  }

  private put(schema: string, d: Designing) {
    this.schemas.set(schema, d);
    this.listeners.notify();
  }

  private changedIn(schema: string): string[] {
    return this.structure.changedTables().flatMap((id) => {
      const [of, name] = JSON.parse(id) as [string, string];
      return of === schema ? [name] : [];
    });
  }

  private staged(schema: string): Staged {
    const { created, dropped, read } = this.held(schema);
    const changes = new Map<string, StructureChanges>();
    for (const name of this.changedIn(schema)) {
      if (read.has(name)) {
        changes.set(name, this.structure.changes(tableId(schema, name)));
      }
    }
    return { created, dropped, changes };
  }

  private write(schema: string, d: Designing, staged: Staged) {
    const before = this.staged(schema);
    this.writing = true;
    try {
      for (const name of new Set([...before.changes.keys(), ...staged.changes.keys()])) {
        const next = staged.changes.get(name) ?? unchanged;
        if (next !== (before.changes.get(name) ?? unchanged)) {
          this.structure.replace(tableId(schema, name), next);
        }
      }
    } finally {
      this.writing = false;
    }
    this.put(schema, { ...d, created: staged.created, dropped: staged.dropped });
  }

  /**
   * changedElsewhere follows a Structure tab. A change it made to a table is no step of the diagram's, and undoing
   * one from before it would take the change with it, so the steps start again.
   */
  private changedElsewhere() {
    for (const [schema, d] of this.schemas) {
      const now = this.staged(schema);
      const last = this.drawn.get(schema);
      if (last && same(last.staged, now)) {
        continue;
      }
      const read = new Map(
        [...d.read].filter(([name]) => now.changes.has(name) || d.dropped.has(name)),
      );
      this.schemas.set(schema, { ...d, read, steps: [], at: 0 });
    }
    this.listeners.notify();
  }
}
