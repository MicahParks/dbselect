import { type RefObject, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from "react"; // prettier-ignore

import { notify } from "~/components/toast";
import { ConstraintKind, type RelationDetails } from "~/gen/dbselect/v1/catalog_pb";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import type { SchemaDiagram } from "~/gen/dbselect/v1/diagram_pb";
import { errorMessage, queryClient } from "~/lib/api";
import { can, engineName, engineText, lacks } from "~/lib/engine";
import { relationQuery } from "~/lib/session";
import { useWorkspace } from "~/workspace/context";
import {
  addKey,
  addTable,
  columnCascade,
  dropColumn,
  dropKey,
  dropTable,
  idOf,
  keepColumn,
  keepKey,
  keepTable,
  nameOf,
  newColumns,
  newKeys,
  newTable,
  removeKey,
  removeNewColumn,
  removeTable,
  type Staged,
  tableCascade,
} from "./design";
import type { Step } from "./design-store";
import type { DiagramHandle, From, To } from "./diagram";
import { designed, freeName, problemsOf, rowId, withoutDone } from "./fit";
import { edgeName, type Layout, type Point, size } from "./layout";
import { freeSpot } from "./place";

/** FLASH is how long what an undo or a new key changed is lit, in milliseconds. */
const FLASH = 1200;

/** designReason says why a connection's tables cannot be designed in its diagram, or nothing. */
export function designReason(connection: Parameters<typeof can>[0]): string {
  if (!can(connection, Capability.ALTER_TABLE)) {
    return lacks(connection, Capability.ALTER_TABLE);
  }
  return can(connection, Capability.SCHEMA_COMPARE) && can(connection, Capability.CREATE_TABLE)
    ? ""
    : `${engineName(connection.engine)}: change its tables one at a time, on their Structure tab.`;
}

/** Designer is what a schema's diagram does in Design: what is staged, what is selected, and each thing that stages. */
export type Designer = ReturnType<typeof useDesigner>;

export function useDesigner(
  schema: string,
  live: SchemaDiagram | undefined,
  view: RefObject<DiagramHandle | null>,
) {
  const { connection, design: store } = useWorkspace();
  const design = useSyncExternalStore(store.subscribe, () => store.design(schema));
  const { staged } = design;
  const [selected, setSelected] = useState<string>();
  const [flash, setFlash] = useState<string>();
  /** done counts what the database already had, which was taken off. */
  const [done, setDone] = useState(0);
  /** naming counts the times the panel is asked to take the keyboard to its table's name. */
  const [naming, setNaming] = useState(0);
  const flashing = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(flashing.current), []);
  useEffect(() => {
    setSelected(undefined);
    setDone(0);
  }, [schema]);

  const problems = useMemo(() => problemsOf(staged, schema, live), [staged, schema, live]);
  const drawn = useMemo(
    () => live && designed(live, staged, schema, problems),
    [live, staged, schema, problems],
  );

  const light = (table: string) => {
    setFlash(table);
    clearTimeout(flashing.current);
    flashing.current = setTimeout(() => setFlash(undefined), FLASH);
  };
  const read = useCallback(
    async (table: string, of = schema): Promise<RelationDetails> => {
      const { relation } = await queryClient.fetchQuery(relationQuery(connection.id, of, table));
      if (!relation) {
        throw new Error(`${of}.${table} could not be read.`);
      }
      return relation;
    },
    [connection.id, schema],
  );

  // A table its Structure tab changed is staged against what it is as the diagram first counts it.
  const untracked = useSyncExternalStore(store.subscribe, () =>
    JSON.stringify(
      store.untracked(schema).filter((name) => live?.tables.some((t) => t.name === name)),
    ),
  );
  useEffect(() => {
    const names = JSON.parse(untracked) as string[];
    let current = true;
    if (names.length > 0) {
      Promise.all(names.map((name) => read(name)))
        .then((relations) => current && store.track(schema, relations))
        .catch((error: unknown) => notify(errorMessage(error), "danger"));
    }
    return () => {
      current = false;
    };
  }, [untracked, read, store, schema]);

  // What the database already has is taken off when the schema is read, never as something is staged.
  useEffect(() => {
    if (live) {
      const fitted = withoutDone(store.design(schema).staged, live);
      if (fitted.done > 0) {
        store.settle(schema, fitted.staged);
        setDone((n) => n + fitted.done);
      }
    }
  }, [live, store, schema]);

  // A box that is no longer drawn is not selected.
  const boxes = drawn?.tables;
  useEffect(() => {
    if (boxes && selected !== undefined && !boxes.some((t) => (t.id ?? t.name) === selected)) {
      setSelected(undefined);
    }
  }, [boxes, selected]);

  /** staging runs a step that reads tables first, and says why where one could not be read. */
  const staging = (run: () => Promise<void>) => {
    run().catch((error: unknown) => notify(errorMessage(error), "danger"));
  };
  /** readAll reads each table named that the database has, once each. */
  const readAll = (tables: string[]) =>
    Promise.all([...new Set(tables)].filter((t) => !newTable(staged, t)).map((t) => read(t)));

  const label = (table: string) => nameOf(staged, table);
  const columnOf = (table: string, column: string) =>
    boxes?.find((t) => (t.id ?? t.name) === table)?.columns.find((c) => c.id === column);

  const actions = {
    addTable(boxesNow: Layout["nodes"], near: Point) {
      const words = engineText(connection.engine);
      const taken = new Set([
        ...(live?.tables ?? []).map((t) => t.name),
        ...staged.created.map((t) => t.name),
        ...[...staged.changes.values()].map((c) => c.rename),
      ]);
      const name = freeName("new_table", taken);
      const id = store.nextId();
      const column = { id: store.nextId(), name: "id", dataType: words.idType, nullable: words.notNull === false, defaultValue: "", key: words.keys }; // prettier-ignore
      const row = { name: "id", dataType: words.idType, primaryKey: true };
      const box = size({ name, columns: [row], others: 0, designed: true });
      const at = freeSpot(boxesNow, box, near);
      const table = { id, name, columns: [column], keys: [], at };
      store.act(schema, { label: `table ${name}`, table: idOf(table) }, (s) => addTable(s, table));
      setSelected(idOf(table));
      setNaming((n) => n + 1);
    },
    /** drawKey stages a foreign key from a column to a table's primary key, or to the column it was drawn to. */
    drawKey(from: From, to: To) {
      staging(async () => {
        const column = columnOf(from.table, from.column);
        const made = newTable(staged, to.table);
        const target = live?.tables.some((t) => t.name === to.table);
        // A box of neither is another schema's table, by its schema and its name.
        const dot = to.table.indexOf(".");
        const [of, name] =
          made || target
            ? [schema, made?.name ?? to.table]
            : [to.table.slice(0, dot), to.table.slice(dot + 1)];
        const theirs = made ? undefined : await read(name, of);
        const edits = staged.changes.get(to.table)?.columns;
        const primary = made
          ? made.columns.filter((c) => c.key).map((c) => c.name)
          : referable(theirs).map((c) => (of === schema ? (edits?.get(c)?.rename ?? c) : c));
        const picked = to.column && columnOf(to.table, to.column)?.name;
        const relations = await readAll([from.table]);
        const key = {
          id: store.nextId(),
          name: "",
          kind: ConstraintKind.FOREIGN_KEY,
          columns: [column?.name ?? ""],
          referencedSchema: of,
          referencedTable: name,
          referencedColumns: picked ? [picked] : primary,
          onDelete: "",
          check: "",
        };
        const step = {
          label: `foreign key ${label(from.table)}.${column?.name} to ${made?.name ?? to.table}`,
          table: from.table,
          relations,
        };
        store.act(schema, step, (s) => addKey(s, from.table, key));
        setSelected(from.table);
        light(from.table);
      });
    },
    removeTable(table: string) {
      if (newTable(staged, table)) {
        store.act(schema, { label: `remove table ${label(table)}`, table }, (s) =>
          removeTable(s, schema, table),
        );
        return;
      }
      staging(async () => {
        const cascade = tableCascade(table, live?.foreignKeys ?? []);
        const relations = await readAll([table, ...cascade.constraints.map((c) => c.table)]);
        store.act(schema, { label: `drop table ${table}`, table, relations }, (s) =>
          dropTable(s, schema, table, cascade),
        );
      });
    },
    keepTable(table: string) {
      const cascade = tableCascade(table, live?.foreignKeys ?? []);
      store.act(schema, { label: `keep table ${table}`, table }, (s) =>
        keepTable(s, table, cascade),
      );
    },
    /** removeColumn takes back a new column, or drops one the database has with what names it. */
    removeColumn(table: string, column: string) {
      const fresh = newColumns(staged, table).find((c) => rowId(c) === column);
      if (fresh) {
        store.act(schema, { label: `remove column ${label(table)}.${fresh.name}`, table }, (s) =>
          removeNewColumn(s, schema, table, fresh.id),
        );
        return;
      }
      staging(async () => {
        const own = await read(table);
        const cascade = columnCascade(own, column, live?.foreignKeys ?? []);
        const relations = await readAll([table, ...cascade.constraints.map((c) => c.table)]);
        store.act(schema, { label: `drop column ${table}.${column}`, table, relations }, (s) =>
          dropColumn(s, schema, table, column, cascade),
        );
      });
    },
    keepColumn(relation: RelationDetails, column: string) {
      const table = relation.name;
      const cascade = columnCascade(relation, column, live?.foreignKeys ?? []);
      store.act(schema, { label: `keep column ${table}.${column}`, table }, (s) =>
        keepColumn(s, table, column, cascade),
      );
    },
    removeKey(table: string, id: number) {
      const key = newKeys(staged, table).find((k) => k.id === id);
      const what = `remove key ${label(table)} (${key?.columns.join(", ")})`;
      store.act(schema, { label: what, table }, (s) => removeKey(s, table, id));
    },
    dropKey(table: string, name: string, kind: ConstraintKind) {
      staging(async () => {
        const relations = await readAll([table]);
        store.act(schema, { label: `drop key ${name}`, table, relations }, (s) =>
          dropKey(s, table, name, kind),
        );
      });
    },
    keepKey(table: string, name: string) {
      store.act(schema, { label: `keep key ${name}`, table }, (s) => keepKey(s, table, name));
    },
    /** remove is the canvas's Delete: a box, its column, or a key by its edge. */
    remove(what: To | { key: string }) {
      if ("key" in what) {
        const key = drawn?.keys.find((k) => edgeName(k) === what.key);
        if (key?.id !== undefined) {
          actions.removeKey(key.table, key.id);
        } else if (key) {
          actions.keepKey(key.table, key.name);
        }
        view.current?.focus(key?.table);
        return;
      }
      const t = boxes?.find((box) => (box.id ?? box.name) === what.table);
      if (what.column === undefined) {
        if (t?.mark !== "dropped") {
          actions.removeTable(what.table);
        }
      } else if (columnOf(what.table, what.column)?.mark !== "dropped") {
        actions.removeColumn(what.table, what.column);
      }
      if (t?.mark === "new" && what.column === undefined) {
        view.current?.focus();
      } else {
        view.current?.focus(what.table);
      }
    },
    /** change stages an edit of the panel's on a table, whose relation is what the panel read of it. */
    change(
      step: { label: string; table: string; field?: string; relation?: RelationDetails },
      by: (s: Staged) => Staged,
    ) {
      const { relation, ...rest } = step;
      store.act(schema, { ...rest, relations: relation ? [relation] : [] }, by);
    },
    undo: () => went(store.undo(schema)),
    redo: () => went(store.redo(schema)),
  };
  const went = (step: Step | undefined) => {
    if (step) {
      light(step.table);
      const now = store.design(schema).staged;
      const drawnNow = newTable(now, step.table) || live?.tables.some((t) => t.name === step.table);
      if (selected !== undefined && drawnNow) {
        setSelected(step.table);
      }
    }
  };

  /** rebase takes the tables with staged changes as the database has them now, once the customer is shown how they differ. */
  const rebase = async () => {
    const now = store.design(schema).staged;
    const names = [...now.changes.keys(), ...now.dropped];
    const relations = await Promise.all(
      names.map((name) =>
        queryClient
          .fetchQuery({ ...relationQuery(connection.id, schema, name), staleTime: 0 })
          .then(({ relation }) => relation)
          .catch(() => undefined),
      ),
    );
    store.track(
      schema,
      relations.filter((r) => r !== undefined),
    );
  };

  return {
    schema,
    design,
    problems,
    drawn,
    selected,
    flash,
    naming,
    done,
    store,
    actions,
    rebase,
    select: setSelected,
    edit: (table: string) => {
      setSelected(table);
      setNaming((n) => n + 1);
    },
    forgetDone: () => setDone(0),
  };
}

/** referable are the columns a key references a table by where none is named: its primary key, else a unique one. */
function referable(relation: RelationDetails | undefined): string[] {
  const primary = relation?.primaryKey ?? [];
  if (primary.length > 0) {
    return primary;
  }
  return relation?.constraints.find((c) => c.kind === ConstraintKind.UNIQUE)?.columns ?? [];
}
