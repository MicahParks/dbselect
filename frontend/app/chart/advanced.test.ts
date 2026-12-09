import { describe, expect, it } from "vitest";

import { ChartType, LegendPosition, LineShape } from "~/gen/dbselect/v1/chart_pb";
import { advancedText, withAdvanced } from "./advanced";
import { spec } from "./fixtures";

describe("withAdvanced", () => {
  const line = spec({ type: ChartType.LINE });

  it("reads what advancedText writes", () => {
    const s = {
      ...line,
      legend: LegendPosition.BOTTOM,
      lineShape: LineShape.STEPPED,
      leftAxis: { title: "Revenue", min: 0, log: false },
    };
    const bare = { ...line, leftAxis: { title: "", min: 0, log: false } };
    expect(withAdvanced(bare, advancedText(s))).toEqual(s);
    expect(JSON.parse(advancedText(s))).toEqual({
      legend: "bottom",
      lineShape: "stepped",
      leftAxis: { title: "Revenue" },
    });
  });

  it("keeps the axes' other settings, which are More's", () => {
    const s = { ...line, leftAxis: { title: "Old", min: 1, log: true } };
    expect(withAdvanced(s, '{"leftAxis": {"title": "New"}}')).toMatchObject({
      leftAxis: { title: "New", min: 1, log: true },
    });
  });

  it("takes nothing as nothing set", () => {
    expect(withAdvanced({ ...line, legend: LegendPosition.TOP }, "")).toMatchObject({
      legend: LegendPosition.UNSPECIFIED,
    });
  });

  it.each([
    ["{", "This is not JSON."],
    ["[]", "This is not a JSON object."],
    ['{"legend": "middle"}', "legend is one of top, bottom, left, right, none."],
    ['{"colors": ["red"]}', "colors is not one of legend, lineShape, xAxis, leftAxis, rightAxis."],
    ['{"leftAxis": {"title": "A", "min": 0}}', "leftAxis holds a title and nothing else here"],
  ])("refuses %s", (text, want) => {
    expect(withAdvanced(line, text)).toContain(want);
  });

  it("refuses what does not apply to the chart", () => {
    expect(withAdvanced(spec({}), '{"lineShape": "smooth"}')).toBe(
      "Not all of it applies to a bar chart drawn this way.",
    );
  });
});
