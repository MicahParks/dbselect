import "@awesome.me/webawesome-pro/dist/components/divider/divider.js";
import "@awesome.me/webawesome-pro/dist/components/dropdown-item/dropdown-item.js";

import { ExportDropdown, PictureItems } from "~/components/export-dropdown";
import { notify } from "~/components/toast";
import { DiagramFormat } from "~/gen/dbselect/v1/diagram_pb";
import { client, errorMessage } from "~/lib/api";
import type { Backdrop } from "~/lib/backdrop";
import { downloadFile, fileNameOf } from "~/lib/download";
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

/** pictures are the ways the diagram is exported as a picture, as Export names them. */
export const pictures = { png: "Download PNG", copy: "Copy image", svg: "Download SVG" } as const;
type Picture = keyof typeof pictures;

/** DiagramExportChoice is one item of the diagram's Export: a text to copy, or a picture on a backdrop. */
export type DiagramExportChoice = keyof typeof texts | `${Picture}:${Backdrop}`;

/**
 * copy hands the clipboard what made resolves to, as a promise, so the write starts while the click still counts
 * as one. Where made fails, its own failure is thrown: the clipboard's says only that the promise was rejected.
 */
async function copy(type: string, made: Promise<Blob>): Promise<void> {
  let failure: unknown;
  const item = new ClipboardItem({
    [type]: made.catch((error: unknown) => {
      failure = error;
      throw error;
    }),
  });
  try {
    await navigator.clipboard.write([item]);
  } catch (error) {
    throw failure ?? error;
  }
}

/**
 * exportDiagram runs one choice of the diagram's Export: the tables drawn written by the server as Mermaid or
 * PlantUML and copied, or their picture downloaded or copied. A toast says what was copied, or why nothing was
 * exported.
 */
export async function exportDiagram(of: Exported, choice: DiagramExportChoice): Promise<void> {
  const { connectionId, schema, layout } = of;
  const file = fileNameOf(`${schema}-er-diagram`, "er-diagram");
  try {
    if (choice === "mermaid" || choice === "plantuml") {
      const { format, label } = texts[choice];
      const tables = layout.nodes.filter((n) => n.table).map((n) => n.name);
      await copy(
        "text/plain",
        client
          .exportSchemaDiagram({ connectionId, schema, format, tables })
          .then((written) => new Blob([written.text], { type: "text/plain" })),
      );
      notify(`Copied the diagram as ${label}`);
      return;
    }
    const [picture, backdrop] = choice.split(":") as [Picture, Backdrop];
    if (picture === "svg") {
      downloadFile(`${file}.svg`, "image/svg+xml", diagramSvg(layout, schema, backdrop));
    } else if (picture === "png") {
      downloadFile(`${file}.png`, "image/png", await diagramPng(layout, schema, backdrop));
    } else {
      await copy("image/png", diagramPng(layout, schema, backdrop));
      notify("Copied the diagram as an image");
    }
  } catch (error) {
    notify(`The diagram was not exported: ${errorMessage(error)}`, "danger", 6000);
  }
}

/** DiagramExport is the diagram's Export: its text copied, and its picture on the backdrop chosen. */
export function DiagramExport({ of }: { of: Exported }) {
  return (
    <ExportDropdown onSelect={(value) => void exportDiagram(of, value as DiagramExportChoice)}>
      <wa-dropdown-item value="mermaid">Copy as Mermaid</wa-dropdown-item>
      <wa-dropdown-item value="plantuml">Copy as PlantUML</wa-dropdown-item>
      <wa-divider></wa-divider>
      <PictureItems pictures={pictures} />
    </ExportDropdown>
  );
}
