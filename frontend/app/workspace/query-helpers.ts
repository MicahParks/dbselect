import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";

import { offeredSnippets, type OfferedSnippet } from "~/editor/built-in-snippets";
import type { ForeignKey } from "~/editor/expand";
import type { Helpers } from "~/editor/helpers";
import { Capability } from "~/gen/dbselect/v1/connection_pb";
import { client, queryClient } from "~/lib/api";
import { can, speaksSql } from "~/lib/engine";
import { catalogQuery } from "~/lib/session";
import { useSettings } from "~/lib/settings";
import { snippetsQuery } from "~/lib/snippets";
import { useWorkspace } from "./context";

const NONE: OfferedSnippet[] = [];

/**
 * useQueryHelpers is what a query tab's editor offers beside the names, by the settings; undefined where the
 * connection speaks no SQL, or before the settings are read.
 */
export function useQueryHelpers(): Helpers | undefined {
  const { connection, traits } = useWorkspace();
  const sql = speaksSql(connection.engine);
  const { data } = useSettings();
  const settings = data?.settings;
  const catalog = useQuery(catalogQuery(connection.id, false));
  const written = useQuery({
    ...snippetsQuery,
    enabled: sql && (settings?.completeSnippets ?? false),
  });
  const related = can(connection, Capability.ER_DIAGRAM);
  return useMemo(() => {
    if (!sql || !traits || !settings) {
      return undefined;
    }
    return {
      dialect: traits.editorDialect,
      known: {
        engine: connection.engine,
        defaultSchema: connection.defaultSchema,
        schemas: catalog.data?.schemas ?? [],
      },
      star: settings.completeStar,
      foreignKeys:
        settings.completeJoins && related
          ? (schemas) => foreignKeysOf(connection.id, schemas)
          : undefined,
      snippets: settings.completeSnippets
        ? offeredSnippets(connection.engine, written.data?.snippets ?? [], settings.snippetsOff)
        : NONE,
      noWhere: settings.confirmNoWhere && !connection.readOnly,
    };
  }, [
    sql,
    traits,
    settings,
    connection.engine,
    connection.id,
    connection.defaultSchema,
    connection.readOnly,
    catalog.data,
    related,
    written.data,
  ]);
}

/** foreignKeysOf are the foreign keys of some schemas, as their diagrams have them; a schema that is refused has none. */
async function foreignKeysOf(connectionId: string, schemas: string[]): Promise<ForeignKey[]> {
  const read = await Promise.all(
    schemas.map(async (schema) => {
      try {
        const { diagram } = await queryClient.fetchQuery({
          queryKey: ["diagram", connectionId, schema],
          queryFn: () => client.getSchemaDiagram({ connectionId, schema }),
        });
        return (diagram?.foreignKeys ?? []).map((key) => ({
          name: key.name,
          schema,
          table: key.table,
          columns: key.columns,
          refSchema: key.referencedSchema || schema,
          refTable: key.referencedTable,
          refColumns: key.referencedColumns,
        }));
      } catch {
        return [];
      }
    }),
  );
  return read.flat();
}
