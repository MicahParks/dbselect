import { createElement } from "react";

import { exportPicture, type PictureChoice } from "~/components/export-dropdown";
import { type Drawn, drawnPng, drawnSvg } from "~/diagram/image";
import { fileNameOf } from "~/lib/download";
import { fullName, type Graph } from "./graph";
import { GraphDrawing } from "./graph-drawing";
import type { GraphLayout } from "./graph-layout";

/** exportGraph runs one picture item of the graph's Export: what is drawn, downloaded or copied. */
export function exportGraph(
  graph: Graph,
  layout: GraphLayout,
  choice: PictureChoice,
): Promise<void> {
  const root = graph.nodes[0]!.object;
  const of: Drawn = {
    drawing: createElement(GraphDrawing, { graph, layout, uid: "dg" }),
    width: layout.width,
    height: layout.height,
    title: `What uses ${fullName(root)}, and what it uses`,
    noun: "graph",
  };
  return exportPicture(
    {
      noun: "graph",
      file: fileNameOf(`${root.name}-dependencies`, "dependencies"),
      svg: (backdrop) => drawnSvg(of, backdrop),
      png: (backdrop) => drawnPng(of, backdrop),
    },
    choice,
  );
}
