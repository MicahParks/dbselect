import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";
import { createElement, useState } from "react";
import { useNavigate } from "react-router";

import { notify } from "~/components/toast";
import { RoutineUses } from "~/dependencies/routine-uses";
import type { ErrorMark } from "~/editor/view";
import type { AlterRoutineResponse } from "~/gen/dbselect/v1/dbselect_service_pb";
import { type RoutineDetails, RoutinePart } from "~/gen/dbselect/v1/routine_pb";
import { client, queryErrorOf } from "~/lib/api";
import { invalidateCatalog, routineQuery } from "~/lib/session";
import { utf16Index } from "~/lib/text";
import { useAskWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import type { RoutineDraft, RoutineTab } from "~/workspace/store";
import { tabHref, typedSince } from "~/workspace/store";
import { signatureOf } from "./call";

/** SaveFailure is a save that was refused: what was sent, and where in it the refusal points. */
export interface SaveFailure {
  error: unknown;
  sent: string;
  mark: ErrorMark | null;
  /** lost is a routine dropped for its new source and not put back, whose old source the error holds. */
  lost: boolean;
}

/** markIn is the rest of the line the database's refusal names, from the place it names. */
function markIn(sent: string, error: unknown): ErrorMark | null {
  const position = queryErrorOf(error)?.position ?? 0;
  if (position === 0) {
    return null;
  }
  const from = utf16Index(sent, position - 1);
  const end = sent.indexOf("\n", from);
  return { from, to: Math.max(from + 1, end < 0 ? sent.length : end) };
}

/** leadOf says what the statements are to the routine, before they run. */
function leadOf(plan: AlterRoutineResponse): string {
  return plan.drops
    ? "This drops the routine and makes it again."
    : "This replaces the routine where it is, and its grants stay.";
}

/**
 * useSaveRoutine saves a draft of a routine's source: it asks the server for the statements, shows them whatever
 * the connection, and runs them once they are agreed to.
 */
export function useSaveRoutine(
  tab: RoutineTab,
  routine: RoutineDetails | undefined,
  part: "source" | "body",
) {
  const { connection, store } = useWorkspace();
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const ask = useAskWrite();
  const [saving, setSaving] = useState(false);
  const [failure, setFailure] = useState<SaveFailure | null>(null);

  const alter = (draft: RoutineDraft, validateOnly: boolean) =>
    client.alterRoutine({
      connectionId: connection.id,
      schema: tab.schema,
      id: tab.routineId,
      part: part === "body" ? RoutinePart.BODY : RoutinePart.SOURCE,
      source: draft.text,
      originalSource: draft.from,
      validateOnly,
    });
  const attempt = async (sent: string, work: () => Promise<void>) => {
    setSaving(true);
    setFailure(null);
    try {
      await work();
    } catch (error) {
      setFailure({
        error,
        sent,
        mark: markIn(sent, error),
        lost: error instanceof ConnectError && error.code === Code.DataLoss,
      });
    } finally {
      setSaving(false);
    }
  };

  const apply = (draft: RoutineDraft, name: string) =>
    attempt(draft.text, async () => {
      const saved = await alter(draft, false);
      // The tab needs its routine alone again: the tree may be long in reading.
      void invalidateCatalog(connection.id);
      const { queryKey } = routineQuery(connection.id, tab.schema, saved.id);
      await queryClient.refetchQueries({ queryKey });
      const held = await queryClient
        .ensureQueryData(routineQuery(connection.id, tab.schema, saved.id))
        .catch(() => undefined);
      // What was typed while the save ran is an edit of what it saved.
      const typed = typedSince(store.tab(tab.id), part, draft.text);
      const rest =
        typed === undefined
          ? undefined
          : { text: typed, from: held?.routine?.[part] ?? draft.text };
      if (saved.id !== tab.routineId) {
        const moved = store.moveRoutine(tab.id, tab.schema, saved.id, saved.id);
        store.draftRoutine(moved.id, part, rest);
        await navigate(tabHref(connection.id, moved), { replace: true });
      } else {
        store.draftRoutine(tab.id, part, rest);
      }
      if (saved.errors.some((e) => !e.warning)) {
        notify(`Saved ${tab.schema}.${name}, which does not compile`, "warning", 6000);
      } else {
        notify(`Saved ${tab.schema}.${name}`);
      }
    });

  const save = (draft: RoutineDraft) => {
    if (saving || !routine) {
      return;
    }
    const name = signatureOf(routine);
    void attempt(draft.text, async () => {
      const plan = await alter(draft, true);
      ask({
        title: `Save ${name}`,
        confirmLabel: plan.drops ? "Drop and save" : "Save",
        lead: leadOf(plan),
        // A routine dropped to be made again is used by what the drop may be refused for, or leave broken.
        warning: plan.drops
          ? createElement(RoutineUses, {
              schema: tab.schema,
              id: tab.routineId,
              name,
              warnings: plan.warnings.join(" "),
            })
          : plan.warnings.join(" ") || undefined,
        statements: plan.statements,
        run: () => void apply({ text: draft.text, from: plan.replacedSource }, name),
      });
    });
  };

  return { save, saving, failure, dismiss: () => setFailure(null) };
}
