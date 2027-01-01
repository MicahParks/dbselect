import "@awesome.me/webawesome-pro/dist/components/callout/callout.js";
import "@awesome.me/webawesome-pro/dist/components/input/input.js";
import "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import "@awesome.me/webawesome-pro/dist/components/radio/radio.js";
import type WaRadioGroup from "@awesome.me/webawesome-pro/dist/components/radio-group/radio-group.js";
import { create } from "@bufbuild/protobuf";
import { faTriangleExclamation } from "@fortawesome/sharp-solid-svg-icons/faTriangleExclamation";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useNavigate } from "react-router";

import { ConfirmDialog } from "~/components/confirm-dialog";
import { ErrorCallout } from "~/components/error-callout";
import { notify } from "~/components/toast";
import {
  type Connection,
  Engine,
  McpAccess,
  McpLoginSchema,
  PasswordStore,
} from "~/gen/dbselect/v1/connection_pb";
import type { CheckAiReadOnlyResponse } from "~/gen/dbselect/v1/dbselect_service_pb";
import { client, configClient, queryClient } from "~/lib/api";
import { autofocus } from "~/lib/autofocus";
import { engineText } from "~/lib/engine";
import { typed } from "~/lib/events";
import { aiLoginName, accessText, newPassword } from "~/lib/mcp";
import { useSettings } from "~/lib/settings";
import { tabHref, type WorkspaceStore } from "./store";

/**
 * AILoginDialog makes a login that can only read: it writes the engine's script into a query tab for the customer to
 * read and run, and saves the login as the saved connection's AI login, with the access chosen. On DynamoDB the
 * script is an IAM policy and its user's access key is AWS's to make, so nothing is saved: the customer gives the
 * key to the connection's AI login.
 */
export function AILoginDialog({
  connection,
  store,
  open,
  refused,
  onClose,
}: {
  connection: Connection;
  store: WorkspaceStore;
  open: boolean;
  /** refused is why AI clients' queries are refused as the window's login, where they are. */
  refused?: CheckAiReadOnlyResponse;
  onClose: () => void;
}) {
  const navigate = useNavigate();
  const settings = useSettings();
  const [username, setUsername] = useState(aiLoginName);
  const [password, setPassword] = useState(newPassword);
  const [access, setAccess] = useState(McpAccess.READ_ONLY);
  const issued = connection.engine === Engine.DYNAMODB;
  const inKeyring = settings.data?.keyringAvailable ?? false;

  const make = useMutation({
    mutationFn: async () => {
      const script = await client.generateReadOnlyLoginScript({
        connectionId: connection.id,
        username,
        password,
      });
      if (issued) {
        return script.sql;
      }
      const whole = await configClient.getSavedConnection({ name: connection.savedName });
      if (whole.secretError) {
        throw new Error(
          `The connection's own password was not read, so it is not saved again: ${whole.secretError}`,
        );
      }
      const saved = whole.connection;
      if (!saved) {
        throw new Error(`No saved connection is named ${connection.savedName}.`);
      }
      saved.mcpAccess = access;
      saved.mcpLogin = create(McpLoginSchema, {
        username: username.trim(),
        password,
        passwordStore: inKeyring ? PasswordStore.KEYRING : PasswordStore.UNSPECIFIED,
      });
      await configClient.updateSavedConnection({ name: connection.savedName, connection: saved });
      return script.sql;
    },
    onSuccess: async (sql) => {
      await queryClient.invalidateQueries({ queryKey: ["savedConnections"] });
      onClose();
      notify(
        issued
          ? `Make ${username.trim()} and its access key, then give the key to the connection's AI login`
          : `Run the script, then AI clients sign in as ${username.trim()}`,
      );
      await navigate(tabHref(connection.id, store.newQueryTab(sql)));
    },
  });

  const ready = username.trim() !== "" && (issued || password !== "");
  return (
    <ConfirmDialog
      open={open}
      title="Read-only login for AI clients"
      confirmLabel="Open the script"
      variant="brand"
      busy={make.isPending}
      width="36rem"
      onConfirm={() => ready && make.mutate()}
      onCancel={onClose}
    >
      {refused && (
        <wa-callout variant="warning" size="s">
          <span slot="icon">
            <FontAwesomeIcon icon={faTriangleExclamation} />
          </span>
          AI clients' queries are refused on this connection. The server {refused.server}, so it
          can't hold a statement to reading, and a query runs only as a login that can do nothing
          else. This one can do more: {refused.login}.
        </wa-callout>
      )}
      {issued ? (
        <p>
          dbSelect writes an IAM policy that reads this region's tables and nothing else, with the
          AWS CLI's commands that make a user for it and the user's access key, and opens them in a
          query tab. Run them as a login that may manage IAM, then edit the connection and give the
          key to its AI login. AI clients then sign in by that key, which is the one guarantee they
          do not write.
        </p>
      ) : (
        <p>
          {engineText(connection.engine).loginScript ??
            "dbSelect writes the SQL that makes a login able to read this database and nothing else, and opens it in a query tab. Read it, and run it as a login that may make logins."}{" "}
          The saved connection's AI clients then sign in as the new login, which is the one
          guarantee they do not write.
        </p>
      )}
      <div className="login-fields">
        <wa-input
          ref={autofocus}
          label={issued ? "IAM user" : "Login"}
          className="mono-value"
          value={username}
          autocomplete="off"
          spellcheck={false}
          disabled={make.isPending}
          onInput={(e) => setUsername(typed(e))}
        ></wa-input>
        {!issued && (
          <wa-input
            label="Password"
            className="mono-value"
            type="password"
            password-toggle
            autocomplete="off"
            disabled={make.isPending}
            value={password}
            onInput={(e) => setPassword(typed(e))}
          >
            <span slot="hint">
              Made at random.{" "}
              {inKeyring
                ? "It is kept in this machine's keyring."
                : "It is written to dbSelect's config file."}{" "}
              The script holds it too: close the tab once it has run.
            </span>
          </wa-input>
        )}
      </div>
      {!issued && (
        <wa-radio-group
          label="AI access"
          orientation="horizontal"
          value={String(access)}
          disabled={make.isPending}
          onInput={(e) => setAccess(Number((e.target as WaRadioGroup).value) as McpAccess)}
        >
          {[McpAccess.READ_ONLY, McpAccess.UNSPECIFIED].map((level) => (
            <wa-radio key={level} appearance="button" value={String(level)}>
              {accessText[level]}
            </wa-radio>
          ))}
          <span slot="hint">
            What the saved connection's AI clients may do once the login is made. Off saves the
            login and keeps the connection out of their sight.
          </span>
        </wa-radio-group>
      )}
      {make.error && (
        <ErrorCallout
          title="The login was not made"
          error={make.error}
          onRetry={() => make.mutate()}
        />
      )}
    </ConfirmDialog>
  );
}
