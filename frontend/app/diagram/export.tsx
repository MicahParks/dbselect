import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";

import {
  copyMade,
  drawingPictures,
  exportPicture,
  ExportDropdown,
  notExported,
  PictureItems,
  type PictureChoice,
} from "~/components/export-dropdown";
import { notify } from "~/components/toast";
import { DiagramFormat } from "~/gen/dbselect/v1/diagram_pb";
import { client } from "~/lib/api";
import { fileNameOf } from "~/lib/download";
import { openDocument } from "~/tools/open";
import { diagramPng, diagramSvg } from "./image";
import type { Layout } from "./layout";

/** Exported is the diagram an export is of: a schema's tables as they are drawn. */
export interface Exported {
  connectionId: string;
  schema: string;
  layout: Layout;
}

const texts = {
  mermaid: { format: DiagramFormat.MERMAID, label: "Mermaid" },
  plantuml: { format: DiagramFormat.PLANTUML, label: "PlantUML" },
} as const;

/** DiagramExportChoice is one item of the diagram's Export: a text to copy, or a picture on a backdrop. */
export type DiagramExportChoice = keyof typeof texts | PictureChoice;

/**
 * exportDiagram runs one choice of the diagram's Export: the tables drawn written by the server as Mermaid or
 * PlantUML and copied, or their picture downloaded or copied. A toast says what was copied, or why nothing was
 * exported.
 */
export async function exportDiagram(of: Exported, choice: DiagramExportChoice): Promise<void> {
  const { connectionId, schema, layout } = of;
  if (choice !== "mermaid" && choice !== "plantuml") {
    return exportPicture(
      {
        noun: "diagram",
        file: fileNameOf(`${schema}-er-diagram`, "er-diagram"),
        svg: (backdrop) => diagramSvg(layout, schema, backdrop),
        png: (backdrop) => diagramPng(layout, schema, backdrop),
      },
      choice,
    );
  }
  try {
    const { format, label } = texts[choice];
    const tables = layout.nodes.filter((n) => n.table).map((n) => n.name);
    await copyMade(
      "text/plain",
      client
        .exportSchemaDiagram({ connectionId, schema, format, tables })
        .then((written) => new Blob([written.text], { type: "text/plain" })),
    );
    notify(`Copied the diagram as ${label}`);
  } catch (error) {
    notExported("diagram", error);
  }
}

/**
 * DiagramExport is the diagram's Export: its text copied, its picture on the backdrop chosen, and the document of
 * its whole schema where the engine documents one.
 */
export function DiagramExport({ of, documents }: { of: Exported; documents: boolean }) {
  return (
    <ExportDropdown
      onSelect={(value) => {
        if (value === "document") {
          openDocument({ schema: of.schema });
        } else {
          void exportDiagram(of, value as DiagramExportChoice);
        }
      }}
    >
      <wa-dropdown-item value="mermaid">Copy as Mermaid</wa-dropdown-item>
      <wa-dropdown-item value="plantuml">Copy as PlantUML</wa-dropdown-item>
      <wa-divider></wa-divider>
      <PictureItems pictures={drawingPictures} />
      {documents && (
        <>
          <wa-divider></wa-divider>
          <wa-dropdown-item value="document">Document schema…</wa-dropdown-item>
        </>
      )}
    </ExportDropdown>
  );
}
