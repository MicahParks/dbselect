import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/details/details.js";
import "@awesome.me/webawesome-pro/dist/components/dialog/dialog.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import type WaButton from "@awesome.me/webawesome-pro/dist/components/button/button.js";
import { faArrowLeft } from "@fortawesome/sharp-solid-svg-icons/faArrowLeft";
import { faCheck } from "@fortawesome/sharp-solid-svg-icons/faCheck";
import { faInbox } from "@fortawesome/sharp-solid-svg-icons/faInbox";
import { faMagnifyingGlass } from "@fortawesome/sharp-solid-svg-icons/faMagnifyingGlass";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import {
  type KeyboardEvent,
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { useNavigate } from "react-router";

import { type Approval, ApprovalKind, ApprovalState } from "~/gen/dbselect/v1/approval_service_pb";
import { approvalClient } from "~/lib/api";
import {
  clientOf,
  clockOf,
  decidedOf,
  firstLines,
  leftText,
  outcomeOf,
  outcomeWords,
  secondsLeft,
  useNow,
  waitingOf,
} from "~/lib/approvals";
import { autofocus } from "~/lib/autofocus";
import { engineName } from "~/lib/engine";
import { own, typed } from "~/lib/events";
import { markOf } from "~/lib/mark";
import { useMedia } from "~/lib/media";
import { useEngines, useSavedConnections } from "~/lib/session";
import { countOf, revealed } from "~/lib/text";
import { ConnectionName } from "./connection-name";
import { ErrorCallout } from "./error-callout";
import { Busy, EmptyState } from "./feedback";
import { TabPanel, Tabs } from "./tabs";
import { notify } from "./toast";

// The editor's coloring is a bundle of its own, which the screens outside of a workspace do not load.
const AskedSql = lazy(() => import("~/table/sql-text"));

/** SETTLE_MS is how long a request has been in view before it can be approved: a click meant for another lands on none. */
const SETTLE_MS = 1000;
/** SOON is the seconds left from which a request's expiry is pointed out. */
const SOON = 60;
const REASON_MAX = 500;
/** FILTER_FROM is how many requests the record holds before it offers a filter. */
const FILTER_FROM = 8;
/** NARROW is a window that shows the list or one request, not both. */
const NARROW = "(width < 48rem)";

/** View is what the dialog shows, and how often it has been opened. */
export type View = { tab: "waiting" | "decided"; id?: string; round: number };

/**
 * AiWritesDialog is where the customer approves or refuses each write an AI client asks for, beside the whole of
 * what will run, and reads what was decided. Only this approves: nothing that appears by itself does.
 */
export function AiWritesDialog({
  all,
  open,
  view,
  onTab,
  onClose,
}: {
  all: Approval[];
  open: boolean;
  view: View | undefined;
  onTab: (tab: View["tab"]) => void;
  onClose: () => void;
}) {
  const tab = view?.tab ?? "waiting";
  const waiting = waitingOf(all);
  const decided = decidedOf(all);
  const [picked, setPicked] = useState<string>();
  const [listing, setListing] = useState(false);
  const [reason, setReason] = useState("");
  const narrow = useMedia(NARROW);
  const closer = useRef<WaButton | null>(null);

  const pick = useCallback((id: string | undefined) => {
    setPicked(id);
    setListing(false);
    setReason("");
  }, []);
  // Each opening starts on what it was opened for, else on the request that expires first.
  const round = view?.round ?? 0;
  const asked = view?.id;
  useEffect(() => {
    pick(asked);
    setListing(asked === undefined);
  }, [round, asked, pick]);

  const shown = all.find((a) => a.id === picked);
  // What is shown stays until the customer picks another, whatever becomes of it: only an empty place is filled.
  const first = waiting[0]?.id;
  useEffect(() => {
    if (open && !shown && first !== undefined) {
      setPicked(first);
      setReason("");
    }
  }, [open, shown, first]);

  const decide = useMutation({
    mutationFn: ({ approval, approve }: { approval: Approval; approve: boolean }) =>
      approvalClient.decideApproval({
        id: approval.id,
        text: approval.text,
        decision: approve ? { case: "approve", value: {} } : { case: "refuse", value: { reason } },
      }),
    onSuccess: () => closer.current?.focus(),
  });
  const refuseAll = useMutation({
    mutationFn: async (requests: Approval[]) => {
      const answers = await Promise.allSettled(
        requests.map((a) =>
          approvalClient.decideApproval({
            id: a.id,
            text: a.text,
            decision: { case: "refuse", value: { reason } },
          }),
        ),
      );
      return answers.filter((a) => a.status === "fulfilled").length;
    },
    onSuccess: (count) => notify(`Refused ${countOf(count, "AI write")}`),
  });
  const { reset } = decide;
  useEffect(() => reset(), [picked, reset]);

  const waits = shown?.state === ApprovalState.WAITING;
  const others = waiting.filter((a) => a.id !== shown?.id);
  const list = waiting.length > 1 || (waiting.length === 1 && shown !== undefined && !waits);
  const onlyList = narrow && list && listing;
  const saved = useSavedConnections();
  const mark = markOf(
    (tab === "waiting" &&
      !onlyList &&
      saved.data?.connections.find((c) => c.name === shown?.connection)?.color) ||
      "",
  );
  return (
    <wa-dialog
      label="AI writes"
      className="ai-writes-dialog"
      open={open}
      light-dismiss
      onwa-after-hide={own(onClose)}
      data-mark-ink={mark?.["data-mark-ink"]}
      style={mark && { "--db-mark": (mark.style as Record<string, string>)["--db-mark"] ?? "" }}
    >
      <Tabs
        label="AI writes"
        base="ai-writes"
        tabs={[
          { name: "waiting", label: "Waiting", count: waiting.length || undefined },
          { name: "decided", label: "Decided" },
        ]}
        active={tab}
        onChange={onTab}
      />
      <TabPanel base="ai-writes" name="waiting" active={tab === "waiting"}>
        {!shown && waiting.length === 0 ? (
          <NothingWaiting onLeave={onClose} />
        ) : (
          <div className="ai-writes-waiting" data-list={list && (!narrow || onlyList)}>
            {list && (!narrow || onlyList) && (
              <WaitingList
                waiting={waiting}
                picked={shown?.id}
                refusing={refuseAll.isPending}
                onPick={pick}
                onRefuseAll={() => refuseAll.mutate(waiting)}
              />
            )}
            {shown && !onlyList && open && (
              <div className="ai-write-detail">
                {narrow && list && (
                  <wa-button size="s" appearance="plain" onClick={() => setListing(true)}>
                    <span slot="start">
                      <FontAwesomeIcon icon={faArrowLeft} />
                    </span>
                    Back to waiting ({waiting.length})
                  </wa-button>
                )}
                <Detail key={shown.id} approval={shown} />
                {waits && (
                  <wa-textarea
                    label={`Reason, sent to ${clientOf(shown)} if you refuse`}
                    placeholder="Optional. For example: add a WHERE clause"
                    rows={2}
                    maxlength={REASON_MAX}
                    value={reason}
                    onInput={(e) => setReason(typed(e))}
                  ></wa-textarea>
                )}
                {decide.isError && (
                  <ErrorCallout
                    title="Your answer was not taken"
                    error={decide.error}
                    onRetry={waits ? () => decide.mutate(decide.variables) : undefined}
                    retrying={decide.isPending}
                  />
                )}
              </div>
            )}
          </div>
        )}
      </TabPanel>
      <TabPanel base="ai-writes" name="decided" active={tab === "decided"}>
        {open && tab === "decided" && <Decided decided={decided} />}
      </TabPanel>
      {tab === "waiting" && shown && !waits && others.length > 0 ? (
        <wa-button
          slot="footer"
          ref={(button: WaButton | null) => {
            closer.current = button;
          }}
          className="ai-writes-close"
          appearance="outlined"
          onClick={() => {
            pick(others[0]?.id);
          }}
        >
          Next waiting ({others.length})
        </wa-button>
      ) : (
        <wa-button
          slot="footer"
          ref={(button: WaButton | null) => {
            closer.current = button;
            autofocus(button);
          }}
          className="ai-writes-close"
          appearance="plain"
          onClick={onClose}
        >
          Close
        </wa-button>
      )}
      {tab === "waiting" && shown && waits && !onlyList && (
        <Answers
          key={shown.id}
          approval={shown}
          busy={decide.isPending ? (decide.variables.approve ? "approve" : "refuse") : undefined}
          onAnswer={(approve) => decide.mutate({ approval: shown, approve })}
        />
      )}
      {tab === "waiting" && shown?.state === ApprovalState.RUNNING && (
        <StopButton approval={shown} />
      )}
    </wa-dialog>
  );
}

function NothingWaiting({ onLeave }: { onLeave: () => void }) {
  const navigate = useNavigate();
  return (
    <EmptyState
      icon={faInbox}
      title="Nothing waiting"
      actions={
        <wa-button
          appearance="plain"
          onClick={() => {
            onLeave();
            void navigate("/settings/mcp", { viewTransition: true });
          }}
        >
          AI clients settings
        </wa-button>
      }
    >
      A write an AI client asks for on a connection set to Approve each write waits here until you
      approve or refuse it.
    </EmptyState>
  );
}

/** WaitingList is every request that waits, the one that expires first at its head. */
function WaitingList({
  waiting,
  picked,
  refusing,
  onPick,
  onRefuseAll,
}: {
  waiting: Approval[];
  picked: string | undefined;
  refusing: boolean;
  onPick: (id: string) => void;
  onRefuseAll: () => void;
}) {
  const now = useNow(true);
  const list = useRef<HTMLUListElement>(null);
  const move = (event: KeyboardEvent) => {
    const step = event.key === "ArrowDown" ? 1 : event.key === "ArrowUp" ? -1 : 0;
    const buttons = [...(list.current?.querySelectorAll("button") ?? [])];
    const next = buttons[buttons.indexOf(event.target as HTMLButtonElement) + step];
    if (step !== 0 && next) {
      event.preventDefault();
      next.focus();
      next.click();
    }
  };
  return (
    <div className="ai-writes-list">
      {waiting.length > 1 && (
        <wa-button size="s" appearance="plain" loading={refusing} onClick={onRefuseAll}>
          Refuse all {waiting.length}
        </wa-button>
      )}
      <ul ref={list} aria-label="Waiting AI writes" onKeyDown={move}>
        {waiting.map((a) => (
          <li key={a.id}>
            <button
              type="button"
              aria-current={a.id === picked ? "true" : undefined}
              onClick={() => onPick(a.id)}
            >
              <span className="ai-writes-list-head">
                <ConnectionName name={a.connection} />
                <span className="truncate">{clientOf(a)}</span>
              </span>
              <span className="mono truncate">{firstLines(a.text, 1)}</span>
              <span className="text-quiet">expires in {leftText(secondsLeft(a, now))}</span>
            </button>
          </li>
        ))}
      </ul>
    </div>
  );
}

/** Detail is one request whole: who asks, on which session, and the exact text, then what became of it. */
function Detail({ approval }: { approval: Approval }) {
  const waits = approval.state === ApprovalState.WAITING;
  const now = useNow(waits);
  const left = secondsLeft(approval, now);
  const dump = approval.kind === ApprovalKind.DUMP;
  const where = [
    approval.username && `as ${approval.username}`,
    approval.database && `in ${approval.database}`,
    approval.host && `at ${approval.host}`,
  ].filter(Boolean);
  const lines = approval.text.split("\n").length;
  return (
    <>
      <p className="ai-write-who">
        <strong className="mono">{clientOf(approval)}</strong>{" "}
        {dump ? "asks to dump" : waits ? "asks to write on" : "asked to write on"}{" "}
        <ConnectionName name={approval.connection} />{" "}
        <span className="chip">{engineName(approval.engine)}</span>
      </p>
      <p className="text-quiet ai-write-facts">
        {where.length > 0 && <span className="mono">{where.join(" ")}</span>}
        <span>
          Asked at {clockOf(approval.createTime)}
          {!dump && ` · ${countOf(lines, "line")}`}
        </span>
        {waits && (
          <span className={left < SOON ? "chip chip-warning" : undefined}>
            expires in {leftText(left)}
          </span>
        )}
      </p>
      {waits && (
        <p>
          Nothing has run yet.{" "}
          {dump
            ? "Approve writes this file, once. It holds what the connection can read."
            : "Approve runs this SQL once, exactly as written."}
        </p>
      )}
      <Asked approval={approval} />
      {!waits && <Outcome approval={approval} />}
    </>
  );
}

/** Asked is the text itself, to the character, with a word where it holds characters that do not show. */
function Asked({ approval }: { approval: Approval }) {
  const engines = useEngines();
  const sql = approval.kind === ApprovalKind.STATEMENTS;
  const dialect = engines.data?.engines.find((t) => t.engine === approval.engine)?.editorDialect;
  const hidden = revealed(approval.text).some((run) => run.unseen);
  const label = "What will run";
  return (
    <>
      {hidden && (
        <wa-callout variant="warning">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          This text holds characters that do not show and can make it read as something else. Each
          is written out below, as <mark className="unseen">U+202E</mark>.
        </wa-callout>
      )}
      <Suspense
        fallback={
          <pre className="ddl asked-sql" aria-label={label} tabIndex={0}>
            {approval.text}
          </pre>
        }
      >
        <AskedSql
          text={approval.text}
          engine={sql ? approval.engine : undefined}
          dialect={dialect ?? ""}
          label={label}
        />
      </Suspense>
    </>
  );
}

/** Outcome is what became of a request that no longer waits, and what each of its statements did. */
function Outcome({ approval }: { approval: Approval }) {
  if (approval.state === ApprovalState.RUNNING) {
    return <Busy>Running on {approval.connection}…</Busy>;
  }
  const { word, chip } = outcomeOf(approval.state);
  const failed = approval.outcomes.find((o) => o.error !== "");
  return (
    <div className="ai-write-outcome" role="status">
      {approval.outcomes.length > 0 && (
        <ol aria-label="What each statement did">
          {approval.outcomes.map((o) => (
            <li key={o.statement}>
              <span className="text-quiet">Statement {o.statement}</span>{" "}
              {o.error === "" ? (
                <span className="mono">
                  <FontAwesomeIcon icon={faCheck} /> {o.command || "done"}
                </span>
              ) : (
                <span className="chip chip-danger">failed</span>
              )}
            </li>
          ))}
        </ol>
      )}
      {approval.state === ApprovalState.FAILED && (
        <ErrorCallout
          title={failed ? `Statement ${failed.statement} failed` : "The write failed"}
          error={failed?.error ?? approval.failure}
        >
          {failed && failed.statement > 1 && (
            <span>
              The statements before it ran, and stay done unless the SQL had them in a transaction
              it did not commit. No statement after it ran.
            </span>
          )}
        </ErrorCallout>
      )}
      <p>
        <span className={chip}>{word}</span> {outcomeWords(approval)}
      </p>
    </div>
  );
}

/** Answers are the two buttons that decide a request. Approving takes a request that has been in view for a moment. */
function Answers({
  approval,
  busy,
  onAnswer,
}: {
  approval: Approval;
  busy: "approve" | "refuse" | undefined;
  onAnswer: (approve: boolean) => void;
}) {
  const [settled, setSettled] = useState(false);
  useEffect(() => {
    const timer = setTimeout(() => setSettled(true), SETTLE_MS);
    return () => clearTimeout(timer);
  }, []);
  return (
    <>
      <wa-button
        slot="footer"
        appearance="outlined"
        loading={busy === "refuse"}
        disabled={busy === "approve"}
        onClick={() => busy === undefined && onAnswer(false)}
      >
        Refuse
      </wa-button>
      <wa-button
        slot="footer"
        variant="brand"
        loading={busy === "approve"}
        disabled={!settled || busy === "refuse"}
        onClick={() => settled && busy === undefined && onAnswer(true)}
      >
        {approval.kind === ApprovalKind.DUMP ? "Approve and dump" : "Approve and run"}
      </wa-button>
    </>
  );
}

function StopButton({ approval }: { approval: Approval }) {
  const stop = useMutation({
    mutationFn: () => approvalClient.stopApproval({ id: approval.id }),
  });
  return (
    <wa-button
      slot="footer"
      variant="danger"
      appearance="outlined"
      loading={stop.isPending || stop.isSuccess}
      onClick={() => stop.isIdle && stop.mutate()}
    >
      Stop it
    </wa-button>
  );
}

/** Decided is the record of this run of the app: what was asked, and what became of it. */
function Decided({ decided }: { decided: Approval[] }) {
  const [filter, setFilter] = useState("");
  const [opened, setOpened] = useState(() => new Set<string>());
  const needle = filter.trim().toLowerCase();
  const shown = decided.filter((a) =>
    `${a.connection}\n${a.client}\n${a.text}`.toLowerCase().includes(needle),
  );
  if (decided.length === 0) {
    return (
      <EmptyState icon={faInbox} title="No AI write yet">
        What AI clients ask to write, and what you decided, is listed here until dbSelect closes.
      </EmptyState>
    );
  }
  return (
    <div className="ai-writes-decided">
      {decided.length >= FILTER_FROM && (
        <wa-input
          className="label-hidden"
          label="Filter"
          placeholder="Filter by connection, client, or SQL…"
          type="search"
          size="s"
          with-clear
          value={filter}
          onInput={(e) => setFilter(typed(e))}
        >
          <span slot="start">
            <FontAwesomeIcon icon={faMagnifyingGlass} />
          </span>
        </wa-input>
      )}
      {shown.map((a) => {
        const { word, chip } = outcomeOf(a.state);
        return (
          <wa-details
            key={a.id}
            appearance="plain"
            className="ai-writes-record"
            onwa-show={own(() => setOpened((ids) => new Set([...ids, a.id])))}
          >
            <span slot="summary" className="ai-writes-record-head">
              <span className={chip}>{word}</span>
              <span className="text-quiet">{clockOf(a.decideTime)}</span>
              <span className="truncate">{clientOf(a)}</span>
              <ConnectionName name={a.connection} />
              <span className="mono truncate ai-writes-record-sql">{firstLines(a.text, 1)}</span>
            </span>
            {opened.has(a.id) && (
              <div className="ai-writes-record-body">
                <Asked approval={a} />
                <Outcome approval={a} />
                <span className="ai-writes-record-copy">
                  <wa-copy-button value={a.text} copy-label="Copy the text"></wa-copy-button>
                </span>
              </div>
            )}
          </wa-details>
        );
      })}
      {shown.length === 0 && (
        <p className="text-quiet form-note">No AI write matches “{filter.trim()}”.</p>
      )}
      <p className="text-quiet">
        The last 200 are kept in memory until dbSelect closes, and are written to no file or log.
      </p>
    </div>
  );
}
