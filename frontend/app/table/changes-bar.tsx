import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { Children, type ReactNode, useId, useRef, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { useSaveKey } from "~/lib/save-key";
import { useAskWrite } from "~/workspace/confirm-writes";
import { useWorkspace } from "~/workspace/context";
import { changesLabel } from "./store";

/**
 * ChangesBar is what is pending for a table, under the tab that shows it: a strip of highlighter yellow that
 * slides up with the first change and says how many wait, the statements they will run, Discard behind a
 * confirmation, and the action that runs them, which Ctrl+S is too. The action asks first where it drops
 * something, and on a connection that confirms writes always, with the statements. What the action answers, a
 * refusal or a question, is drawn under the strip.
 */
export function ChangesBar({
  name,
  count,
  parts,
  lost,
  language = "SQL",
  plan,
  action,
  onDiscard,
  extra,
  children,
}: {
  /** name is the bar's, for assistive technology and for a spec. */
  name: string;
  count: number;
  /** parts says what the changes are, beside their count. */
  parts: string;
  /** lost says what a discard loses. */
  lost: ReactNode;
  /** language names what the statements are: SQL, or a database's commands. */
  language?: string;
  /** plan asks the server for the statements, since the dialect is its own. key is what they depend on. */
  plan: { key: unknown; statements: (signal: AbortSignal) => Promise<string[]> };
  action: {
    label: string;
    hint: string;
    busy: boolean;
    /** blocked says why the action cannot run now, or nothing. */
    blocked?: string;
    /** warns is asked first where the action drops something: a confirmation's title and what it says. */
    warns?: { title: string; body: ReactNode };
    /** asks is an action that asks for itself, on any connection, so the bar does not ask before it. */
    asks?: boolean;
    run: () => void;
  };
  onDiscard: () => void;
  /** extra is another thing to do with the changes, between Discard and the action. */
  extra?: ReactNode;
  children?: ReactNode;
}) {
  const [sqlOpen, setSqlOpen] = useState(false);
  const [discarding, setDiscarding] = useState(false);
  const [warning, setWarning] = useState(false);
  const { connection } = useWorkspace();
  const askWrite = useAskWrite();
  const bar = useRef<HTMLElement>(null);
  const id = useId();
  const statements = useQuery({
    queryKey: ["plan", name, plan.key],
    queryFn: ({ signal }) => plan.statements(signal),
    enabled: sqlOpen,
    gcTime: 0,
  });

  const { run, busy, blocked, warns, asks } = action;
  // A connection that confirms writes asks once, with the statements and what they drop in one place.
  const start = () => {
    if (asks) {
      run();
    } else if (connection.confirmWrites) {
      askWrite({
        title: `${action.label} ${changesLabel(count)}`,
        confirmLabel: action.label,
        lead: "This will run:",
        statements: plan.statements,
        warning: warns?.body,
        run,
      });
    } else if (warns) {
      setWarning(true);
    } else {
      run();
    }
  };
  // A bar in a tab that is not shown is not the one the key is for.
  useSaveKey(() => {
    if (bar.current?.offsetParent !== null && !busy && !blocked) {
      start();
    }
  });

  return (
    <section ref={bar} className="changes-bar" aria-label={name} data-busy={busy} aria-busy={busy}>
      <div className="changes-strip">
        <strong className="changes-count" role="status">
          {changesLabel(count)}
        </strong>
        <span className="changes-parts">{parts}</span>
        <wa-button
          size="s"
          appearance="plain"
          className="changes-statements"
          aria-expanded={sqlOpen}
          onClick={() => setSqlOpen((open) => !open)}
        >
          <span slot="start">
            <FontAwesomeIcon icon={sqlOpen ? faChevronDown : faChevronRight} />
          </span>
          {language}
        </wa-button>
        <span className="changes-space"></span>
        <wa-button
          size="s"
          appearance="outlined"
          disabled={busy}
          onClick={() => setDiscarding(true)}
        >
          Discard
        </wa-button>
        {extra}
        <wa-button
          id={id}
          size="s"
          variant="brand"
          className="cta"
          loading={busy}
          disabled={Boolean(blocked)}
          onClick={start}
        >
          {action.label}
        </wa-button>
        <wa-tooltip for={id}>{blocked || action.hint}</wa-tooltip>
      </div>
      {(sqlOpen || Children.toArray(children).length > 0) && (
        <div className="changes-body">
          {sqlOpen &&
            (statements.error ? (
              <ErrorCallout
                title="The statements could not be written"
                error={statements.error}
                onRetry={() => void statements.refetch()}
                retrying={statements.isFetching}
              />
            ) : statements.data ? (
              <pre
                className="changes-sql enter"
                aria-label={`Statements of the ${name.toLowerCase()}`}
                tabIndex={0}
              >
                {statements.data.join("\n")}
              </pre>
            ) : (
              <Busy>Writing the statements…</Busy>
            ))}
          {children}
        </div>
      )}
      <ConfirmDialog
        open={discarding}
        title={`Discard ${changesLabel(count)}`}
        confirmLabel="Discard"
        onConfirm={() => {
          setDiscarding(false);
          onDiscard();
        }}
        onCancel={() => setDiscarding(false)}
      >
        <p style={{ margin: 0 }}>{lost}</p>
      </ConfirmDialog>
      {warns && (
        <ConfirmDialog
          open={warning}
          title={warns.title}
          confirmLabel={action.label}
          onConfirm={() => {
            setWarning(false);
            run();
          }}
          onCancel={() => setWarning(false)}
        >
          {warns.body}
        </ConfirmDialog>
      )}
    </section>
  );
}
