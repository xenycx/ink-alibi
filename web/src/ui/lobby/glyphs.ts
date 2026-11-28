// Lobby-only glyphs, drawn on the same 24 × 24 / 2px round-stroke grid as ui/icons.ts.
import type { Mode } from "../../net/types";
import { s } from "../dom";

const G = {
  // four little canvases: everyone draws their own
  classic: ["M3.5 4.5h7v6h-7z", "M13.5 4.5h7v6h-7z", "M3.5 13.5h7v6h-7z", "M13.5 13.5h7v6h-7z"],
  // one sheet, one shared squiggle
  onecanvas: ["M3 5h18v14H3z", "M6.5 15.5c1.5-3 3-4.5 4.5-2.5s3 1 4-1 2-2.5 2.5-2"],
  // two faces, one slightly off
  twins: ["M8.5 7.5a4.5 4.5 0 1 0 0 9 4.5 4.5 0 0 0 0-9Z", "M15.5 7.5a4.5 4.5 0 1 0 0 9 4.5 4.5 0 0 0 0-9Z", "M7 11h.01", "M10 11h.01", "M14 10.5h.01", "M17 11.5h.01"],
  // one spot spreading outwards
  infection: ["M12 9a3 3 0 1 0 0 6 3 3 0 0 0 0-6Z", "M12 3.5v1.5", "M12 19v1.5", "M3.5 12H5", "M19 12h1.5", "M6 6l1 1", "M17 17l1 1", "M18 6l-1 1", "M7 17l-1 1"],
  plus: ["M12 6v12", "M6 12h12"],
  chevron: ["M9 6l6 6-6 6"],
  tag: ["M3.5 12.5V4.5h8l9 9-8 8-9-9Z", "M8 8.5h.01"],
  words: ["M4 6h16", "M4 12h10", "M4 18h7", "M17 15v6", "M14 18h6"],
} as const satisfies Record<string, readonly string[]>;

export type GlyphName = keyof typeof G;

export function glyph(name: GlyphName, cls = "icon"): SVGSVGElement {
  const svg = s("svg", {
    viewBox: "0 0 24 24",
    width: 24,
    height: 24,
    fill: "none",
    stroke: "currentColor",
    "stroke-width": 2,
    "stroke-linecap": "round",
    "stroke-linejoin": "round",
    "aria-hidden": "true",
    focusable: "false",
    class: cls,
  });
  for (const d of G[name]) svg.appendChild(s("path", { d }));
  return svg;
}

export const modeGlyph = (m: Mode): SVGSVGElement => glyph(m, "icon mode-ico");
