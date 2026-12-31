import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/tooltip/tooltip.js";
import { faChevronDown } from "@fortawesome/sharp-solid-svg-icons/faChevronDown";
import { faChevronRight } from "@fortawesome/sharp-solid-svg-icons/faChevronRight";
import { faLock } from "@fortawesome/sharp-solid-svg-icons/faLock";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useQuery } from "@tanstack/react-query";
import { Children, type ReactNode, useEffect, useId, useRef, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy } from "~/components/feedback";
import { useCommands } from "~/components/palette";
import { ImpactChips, ImpactList, ImpactUnread, speaks } from "~/impact/impact-list";
import type { Impact } from "~/impact/use-impact";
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
  chips,
  impact,
  several = false,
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
  /** chips are what else the strip says of the changes, after what they are. */
  chips?: ReactNode;
  /** impact is what the statements lock and rewrite, where they change a structure. The action waits to know it. */
  impact?: Impact;
  /** several is changes whose statements impact does not have: many tables', new ones among them, or views made again. */
  several?: boolean;
  action: {
    label: string;
    hint: string;
    busy: boolean;
    /** blocked says why the action cannot run now, or nothing. */
    blocked?: string;
    /**
     * warns is asked first where the action drops something or blocks a table: a confirmation's title and what it
     * says. see shuts the dialog and shows the statements, where there is one to shut. A quiet one is not asked, and
     * is there for a question that is open as what it asks about turns out to be nothing.
     */
    warns?: { title: string; body: (see?: () => void) => ReactNode; quiet?: boolean };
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
  const [asked, setAsked] = useState(false);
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
        warning: warns?.quiet ? undefined : warns?.body(),
        run,
      });
    } else if (warns && !warns.quiet) {
      setWarning(true);
    } else {
      run();
    }
  };
  const reading = impact?.reading ?? false;
  const press = () => (reading ? setAsked(true) : start());
  const begin = useRef(start);
  useEffect(() => {
    begin.current = start;
  });
  useEffect(() => {
    // Pressed before what the statements block was known, the action goes on once it is.
    if (asked && !reading) {
      setAsked(false);
      begin.current();
    }
  }, [asked, reading]);
  // A bar in a tab that is not shown is not the one the key is for.
  useSaveKey(() => {
    if (bar.current?.offsetParent !== null && !busy && !blocked && !asked) {
      press();
    }
  });
  useCommands(() =>
    impact && (speaks(impact) || impact.error)
      ? [
          {
            id: "structure:blocks",
            group: "This table",
            label: `What ${action.label} blocks`,
            detail: "locks and rewrites of the pending changes",
            icon: faLock,
            keywords: "lock rewrite scan online concurrently",
            run: () => setSqlOpen(true),
          },
        ]
      : [],
  );

  return (
    <section ref={bar} className="changes-bar" aria-label={name} data-busy={busy} aria-busy={busy}>
      <div className="changes-strip">
        <strong className="changes-count" role="status">
          {changesLabel(count)}
        </strong>
        <span className="changes-parts">{parts}</span>
        {impact && (
          <ImpactChips
            impact={impact}
            counted={several}
            open={sqlOpen}
            onToggle={() => setSqlOpen((open) => !open)}
          />
        )}
        {chips}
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
          loading={busy || asked}
          disabled={Boolean(blocked)}
          onClick={press}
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
            ) : impact && !several && speaks(impact) ? (
              <ImpactList
                impact={impact}
                label={`Statements of the ${name.toLowerCase()}`}
                after="discard this change here"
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
          {sqlOpen && !statements.error && impact && several && speaks(impact) && (
            <ImpactList
              impact={impact}
              label={`What the ${name.toLowerCase()} block`}
              loudOnly
              after="discard this change here"
            />
          )}
          {sqlOpen && !statements.error && impact && <ImpactUnread impact={impact} />}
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
          {warns.body(() => {
            setWarning(false);
            setSqlOpen(true);
          })}
        </ConfirmDialog>
      )}
    </section>
  );
}
