import type { CompletionSource } from "@codemirror/autocomplete";
import type { SQLNamespace } from "@codemirror/lang-sql";
import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";

import { acrossCompletion } from "~/across/completion";
import { isAcross } from "~/across/model";
import { useListed } from "~/across/open";
import { completionSchema, otherSchemas } from "~/editor/completion";
import { clientCommands } from "~/editor/client-commands";
import type { MongoCatalog } from "~/editor/mongodb";
import { keyLimit, keyLookup, redisDialect, type KeyHit, type Keyspace } from "~/editor/redis";
import { client } from "~/lib/api";
import { catalogQuery } from "~/lib/session";
import { filedSchemas } from "~/lib/syntax";
import { useWorkspace } from "./context";

/**
 * useQueryCompletion is what a query tab's editor completes from: the catalog's names in SQL, the default schema's
 * relations and every other schema's with its schema; the databases and their collections in MongoDB's console;
 * and in Redis's commands the logical databases and the keys a prefix begins.
 */
export function useQueryCompletion(): {
  schema: SQLNamespace;
  otherSchemas: CompletionSource | undefined;
  commands: CompletionSource | undefined;
  catalog: MongoCatalog;
  keyspace: Keyspace | undefined;
} {
  const { connection, traits } = useWorkspace();
  const catalog = useQuery(catalogQuery(connection.id, false));
  // A query across connections names each by its name in SQL, which its catalog does not hold.
  const listed = useListed(isAcross(connection) ? connection.id : undefined);
  const across = useMemo(
    () => (isAcross(connection) ? acrossCompletion(listed) : undefined),
    [connection, listed],
  );
  const schema = useMemo(
    () =>
      completionSchema(
        catalog.data?.schemas,
        connection.defaultSchema,
        filedSchemas(connection.engine),
      ),
    [catalog.data, connection.defaultSchema, connection.engine],
  );
  const others = useMemo(
    () => otherSchemas(catalog.data?.schemas, connection.defaultSchema, connection.engine),
    [catalog.data, connection.defaultSchema, connection.engine],
  );
  const mongoCatalog = useMemo(
    () => ({ schemas: catalog.data?.schemas ?? [], defaultSchema: connection.defaultSchema }),
    [catalog.data, connection.defaultSchema],
  );
  const redis = traits?.editorDialect === redisDialect;
  const keys = useMemo(
    () =>
      keyLookup((pattern, signal) =>
        findKeys(connection.id, connection.defaultSchema, pattern, signal),
      ),
    [connection.id, connection.defaultSchema],
  );
  const keyspace = useMemo<Keyspace | undefined>(
    () => (redis ? { databases: catalog.data?.schemas.map((s) => s.name) ?? [], keys } : undefined),
    [redis, catalog.data, keys],
  );
  const commands = useMemo(
    () => clientCommands(traits?.clientCommands ?? []),
    [traits?.clientCommands],
  );
  if (across) {
    return { ...across, commands, catalog: mongoCatalog, keyspace };
  }
  return { schema, otherSchemas: others, commands, catalog: mongoCatalog, keyspace };
}

/** findKeys reads at most keyLimit of the keys a pattern matches in a logical database, with their types. */
async function findKeys(
  connectionId: string,
  schema: string,
  pattern: string,
  signal: AbortSignal,
): Promise<KeyHit[]> {
  const { result } = await client.getRows(
    {
      connectionId,
      schema,
      name: "keys",
      where: pattern,
      pageSize: keyLimit,
    },
    { signal },
  );
  const names = result?.columns.map((c) => c.name) ?? [];
  const [key, type] = [names.indexOf("key"), names.indexOf("type")];
  return (result?.rows ?? []).map((r) => ({
    key: r.cells[key]?.text ?? "",
    type: r.cells[type]?.text ?? "",
  }));
}
