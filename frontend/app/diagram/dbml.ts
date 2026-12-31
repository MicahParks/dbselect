import { copyMade, notExported } from "~/components/export-dropdown";
import { notify } from "~/components/toast";
import type { ExportSchemaDiagramResponse } from "~/gen/dbselect/v1/dbselect_service_pb";
import { type DbmlReport, DiagramFormat } from "~/gen/dbselect/v1/diagram_pb";
import { client } from "~/lib/api";
import { downloadFile, fileNameOf } from "~/lib/download";
import { countOf, formatCount } from "~/lib/text";

/** readDbml is a schema, or the tables named of it, written as DBML by the server. */
export function readDbml(connectionId: string, schema: string, tables: string[] = []) {
  return client.exportSchemaDiagram({ connectionId, schema, format: DiagramFormat.DBML, tables });
}

/** leftOutOf is how many things of the schema DBML cannot say. */
export function leftOutOf(report: DbmlReport | undefined): number {
  return (report?.leftOut ?? []).reduce((sum, kind) => sum + kind.names.length, 0);
}

/** withoutComment is the text less the comment at its top that lists what was left out. */
export function withoutComment(written: ExportSchemaDiagramResponse): string {
  return written.text.slice(written.dbml?.comment.length ?? 0).replace(/^\n/, "");
}

/** dbmlFileName is what a schema's DBML is saved as. */
export function dbmlFileName(schema: string): string {
  return `${fileNameOf(schema, "schema")}.dbml`;
}

/** dbmlSaid tells in a toast what was made of the schema, and how much of it DBML cannot say. */
export function dbmlSaid(
  report: DbmlReport | undefined,
  verb: "Copied" | "Saved",
  whole: string,
  listed = true,
): void {
  const left = leftOutOf(report);
  if (left === 0) {
    notify(whole);
    return;
  }
  notify(
    `${verb} ${countOf(report?.tables ?? 0, "table")} as DBML. ${formatCount(left)} ${
      left === 1 ? "thing DBML cannot say was" : "things DBML cannot say were"
    } left out${listed ? `: ${left === 1 ? "it is" : "they are"} listed at the top of the text` : ""}.`,
    "success",
    6000,
  );
}

/** exportDbml copies or saves the tables named of a schema as DBML. */
export async function exportDbml(
  connectionId: string,
  schema: string,
  tables: string[],
  how: "copy" | "save",
): Promise<void> {
  try {
    const written = readDbml(connectionId, schema, tables);
    if (how === "copy") {
      await copyMade(
        "text/plain",
        written.then((w) => new Blob([w.text], { type: "text/plain" })),
      );
      dbmlSaid((await written).dbml, "Copied", "Copied the diagram as DBML");
      return;
    }
    const { text, dbml } = await written;
    downloadFile(dbmlFileName(schema), "text/plain", text);
    dbmlSaid(dbml, "Saved", `Saved ${dbmlFileName(schema)}`);
  } catch (error) {
    notExported("diagram", error);
  }
}
