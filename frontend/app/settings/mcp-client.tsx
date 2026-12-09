import "@awesome.me/webawesome-pro/dist/components/button/button.js";
import "@awesome.me/webawesome-pro/dist/components/copy-button/copy-button.js";
import "@awesome.me/webawesome-pro/dist/components/textarea/textarea.js";
import { faKey } from "@fortawesome/sharp-solid-svg-icons/faKey";
import { faPlug } from "@fortawesome/sharp-solid-svg-icons/faPlug";
import { faRotate } from "@fortawesome/sharp-solid-svg-icons/faRotate";
import { faTerminal } from "@fortawesome/sharp-solid-svg-icons/faTerminal";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { Busy, EmptyState } from "~/components/feedback";
import { type Command, useCommands } from "~/components/palette";
import { TabPanel, Tabs } from "~/components/tabs";
import { notify } from "~/components/toast";
import type { SavedConnection } from "~/gen/dbselect/v1/connection_pb";
import { addCommand, desktopConfig } from "~/lib/mcp";
import { regenerateMcpToken, useMcpToken, useSettings } from "~/lib/settings";
import { turnedOn } from "./mcp-access";
import { SectionHead } from "./row";
import { Step } from "./step";

/** Client is one of the AI clients the page writes out what to give: two by name, and any other that takes a URL. */
type Client = "claude-code" | "claude-desktop" | "other";

const CLIENTS: { name: Client; label: string }[] = [
  { name: "claude-code", label: "Claude Code" },
  { name: "claude-desktop", label: "Claude Desktop" },
  { name: "other", label: "Other clients" },
];

const TABS = "ai-client";

/**
 * McpClient is the third step to an AI client: what each client is given to reach dbSelect while its MCP server
 * serves, a tab a client, and the token they send, which can be replaced.
 */
export function McpClient({ saved }: { saved: SavedConnection[] }) {
  const response = useSettings().data;
  const token = useMcpToken();
  const [client, setClient] = useState<Client>("claude-code");
  const [confirming, setConfirming] = useState(false);
  const [round, setRound] = useState(0);
  const regenerate = useMutation({
    mutationFn: regenerateMcpToken,
    onSuccess: () => {
      setConfirming(false);
      setRound((n) => n + 1);
      notify("A new token is in use. Give it to each AI client.");
    },
  });
  const ask = () => {
    regenerate.reset();
    setConfirming(true);
  };
  const settings = response?.settings;
  const url = response?.mcpUrl ?? "";
  const auth = settings?.mcpAuth ?? false;
  const command = url === "" ? "" : addCommand(url, auth ? token.data : undefined);

  useCommands((): Command[] =>
    command === ""
      ? []
      : [
          {
            id: "mcp:copy-claude-code",
            group: "Settings",
            label: "Copy Claude Code command",
            icon: faTerminal,
            keywords: "mcp ai client claude add",
            run: () =>
              void navigator.clipboard.writeText(command).then(
                () => notify("Copied the Claude Code command"),
                () => notify("The command could not be copied", "danger", 6000),
              ),
          },
          ...(auth
            ? [
                {
                  id: "mcp:regenerate",
                  group: "Settings",
                  label: "Regenerate the MCP token…",
                  icon: faRotate,
                  keywords: "ai client rotate replace",
                  run: ask,
                },
              ]
            : []),
        ],
  );

  if (!response || !settings) {
    return (
      <Step number={3} title="Connect your client">
        <Busy>Reading the settings…</Busy>
      </Step>
    );
  }
  const on = turnedOn(saved);

  return (
    <Step
      number={3}
      title="Connect your client"
      status={
        url !== "" &&
        (auth ? (
          <span className="chip">
            <FontAwesomeIcon icon={faKey} /> token required
          </span>
        ) : (
          <span className="chip chip-warning">no token</span>
        ))
      }
    >
      {url === "" ? (
        <div className="settings-empty">
          {settings.mcpEnabled ? (
            <EmptyState icon={faPlug} title="The server is not listening">
              Step 1 says why. Once it listens, its address and what each AI client is given to
              reach it show here.
            </EmptyState>
          ) : (
            <EmptyState icon={faPlug} title="The server is off">
              Turn the MCP server on in step 1, and its address and what each AI client is given to
              reach it show here.
            </EmptyState>
          )}
        </div>
      ) : (
        <>
          <p className="step-lead">
            An AI client given this address can list tables, describe them, and run SQL on the
            connections turned on in step 2, and on no other.{" "}
            {auth
              ? "It sends the token with each call."
              : "Every program on this machine can call it."}
          </p>
          <div className="client-tabs">
            <Tabs
              label="AI client"
              base={TABS}
              tabs={CLIENTS}
              active={client}
              onChange={setClient}
            />
          </div>
          <TabPanel
            base={TABS}
            name="claude-code"
            active={client === "claude-code"}
            className="client-panel"
          >
            {auth && token.isPending ? (
              <Busy>Reading the token…</Busy>
            ) : (
              <Copied key={round} label="Add it to Claude Code" value={command}>
                Run it in a terminal. Claude Code then calls dbSelect at this address
                {auth ? ", sending the token" : ""}.
              </Copied>
            )}
          </TabPanel>
          <TabPanel
            base={TABS}
            name="claude-desktop"
            active={client === "claude-desktop"}
            className="client-panel"
          >
            <Copied
              code
              label="Add it to Claude Desktop"
              value={desktopConfig(response.mcpCommand)}
            >
              Claude Desktop starts a command where other clients take a URL. Merge this into its
              claude_desktop_config.json (Settings, Developer, Edit Config), then restart Claude
              Desktop. dbSelect need not be running when it starts: a call made while dbSelect is
              closed says so. The entry carries no token: the command reads it from dbSelect's
              config file.
            </Copied>
            <p className="text-quiet form-note">
              On macOS and Windows, the bundle downloaded beside dbSelect, a file ending in .mcpb,
              adds the same entry when it is opened.{" "}
              <a href="/docs/ai-clients#claude-desktop" target="_blank" rel="noreferrer">
                Claude Desktop in the docs
              </a>
            </p>
            <p className="text-quiet form-note">
              claude.ai, and a connector Claude Desktop is given as a URL, call a server from
              Anthropic's machines, so they cannot reach one at a local address.
            </p>
          </TabPanel>
          <TabPanel base={TABS} name="other" active={client === "other"} className="client-panel">
            <Copied label="Server URL" value={url}>
              For Cursor, VS Code, or any client that takes the URL of an HTTP MCP server.
              {auth &&
                " Give it the header Authorization too, whose value is the word Bearer, a space, and the token."}
            </Copied>
          </TabPanel>
          {on.length === 0 ? (
            <p className="form-note client-try">
              No connection is turned on yet, so a client will see none: turn one on in step 2.
            </p>
          ) : (
            <p className="form-note client-try">
              Then ask the client something only the database knows, such as{" "}
              <q>What tables does {on[0]!.name} have?</q>
            </p>
          )}
          {auth && (
            <section className="client-token" aria-labelledby="mcp-token">
              <SectionHead id="mcp-token" title="The token">
                <wa-button
                  size="s"
                  appearance="plain"
                  disabled={token.data === undefined || token.data === ""}
                  onClick={ask}
                >
                  <span slot="start">
                    <FontAwesomeIcon icon={faRotate} />
                  </span>
                  Regenerate the token
                </wa-button>
              </SectionHead>
              {token.isPending ? (
                <Busy>Reading the token…</Busy>
              ) : token.error ? (
                <ErrorCallout
                  title="The token was not read"
                  error={token.error}
                  onRetry={() => void token.refetch()}
                />
              ) : (
                <Copied key={round} label="Token" value={token.data ?? ""} flash={round > 0}>
                  One token for every client, kept in dbSelect's config file. A client that takes a
                  URL sends it as Authorization: Bearer and the token.
                </Copied>
              )}
            </section>
          )}
        </>
      )}
      <ConfirmDialog
        open={confirming}
        title="Regenerate the token?"
        confirmLabel="Regenerate"
        busy={regenerate.isPending}
        onConfirm={() => regenerate.mutate()}
        onCancel={() => setConfirming(false)}
      >
        <p>
          Every AI client that holds the token now is refused from its next call, until it is given
          the new one: Claude Code by adding dbSelect again, another client by its header. Claude
          Desktop's command reads the new one itself.
        </p>
        {regenerate.error && (
          <ErrorCallout
            title="The token was not regenerated"
            error={regenerate.error}
            onRetry={() => regenerate.mutate()}
          />
        )}
      </ConfirmDialog>
    </Step>
  );
}

/** Copied is a value to take elsewhere: shown whole, however long, beside a button that copies it. */
function Copied({
  label,
  value,
  code,
  flash,
  children,
}: {
  label: string;
  value: string;
  /** code is a value of several lines, each kept on its own: a long one scrolls and is never wrapped. */
  code?: boolean;
  /** flash marks a value that was just replaced. */
  flash?: boolean;
  children?: ReactNode;
}) {
  return (
    <div className={flash ? "copied copied-flash" : "copied"}>
      <wa-textarea
        label={label}
        value={value}
        readonly
        rows={1}
        resize="auto"
        className={code ? "mono-value copied-value copied-code" : "mono-value copied-value"}
      ></wa-textarea>
      <wa-copy-button
        className="copied-button"
        value={value}
        copy-label={`Copy: ${label}`}
      ></wa-copy-button>
      {children && <p className="copied-hint">{children}</p>}
    </div>
  );
}
