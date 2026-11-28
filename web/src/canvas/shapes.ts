// Shape tools: turn an anchor + current point into an outline point list in board coordinates.
//
// Shapes travel as ordinary strokes (PROTOCOL §5), so the renderer's midpoint smoothing applies.
// To keep rectangle corners sharp with that smoothing, every corner is emitted twice: the
// midpoint of two equal points is the point itself, so the curve degenerates into straight
// segments meeting exactly at the corner (round joins come from the round caps/joins).
// Lines (2 points) are drawn straight by the renderer anyway; ellipses rely on the smoothing.

import { BOARD_H, BOARD_W } from "./palette";

/** Drag shapes: anchor + current point. */
export type ShapeTool = "line" | "arrow" | "rect" | "ellipse" | "triangle" | "star";
/** Brushes (freehand). */
export type BrushTool = "pen" | "marker" | "highlighter" | "eraser";
/** Every tool of the board. polygon = click vertices; lasso = freehand closed outline. */
export type DrawTool = BrushTool | ShapeTool | "polygon" | "lasso" | "bucket" | "picker";

export const SHAPE_TOOLS: readonly ShapeTool[] = ["line", "arrow", "rect", "ellipse", "triangle", "star"];

export function isShape(t: DrawTool): t is ShapeTool {
  return (SHAPE_TOOLS as readonly string[]).includes(t);
}

/** Shapes that enclose an area (fill toggle applies, path is closed). */
export function isClosedShape(t: DrawTool): boolean {
  return t === "rect" || t === "ellipse" || t === "triangle" || t === "star" || t === "polygon" || t === "lasso";
}

/** Drags shorter than this (board units) are ignored. */
export const MIN_SHAPE = 4;

const clampX = (v: number): number => Math.round(Math.min(BOARD_W, Math.max(0, v)));
const clampY = (v: number): number => Math.round(Math.min(BOARD_H, Math.max(0, v)));

/** Largest t ≤ 1 such that a + t·d stays on the board on one axis. */
function fit(a: number, d: number, max: number): number {
  if (d > 0) return Math.min(1, (max - a) / d);
  if (d < 0) return Math.min(1, a / -d);
  return 1;
}

/**
 * Applies Shift constraints to the moving point: lines snap to 45°, boxes become squares.
 * The result stays on the board (shrunk along the same direction if needed).
 */
export function constrain(tool: ShapeTool, ax: number, ay: number, x: number, y: number): [number, number] {
  let dx = x - ax;
  let dy = y - ay;
  if (tool === "line" || tool === "arrow") {
    const len = Math.hypot(dx, dy);
    if (len === 0) return [x, y];
    const step = Math.PI / 4;
    const ang = Math.round(Math.atan2(dy, dx) / step) * step;
    dx = Math.cos(ang) * len;
    dy = Math.sin(ang) * len;
    if (Math.abs(dx) < 1e-9) dx = 0;
    if (Math.abs(dy) < 1e-9) dy = 0;
  } else {
    const side = Math.max(Math.abs(dx), Math.abs(dy));
    dx = (dx < 0 ? -1 : 1) * side;
    dy = (dy < 0 ? -1 : 1) * side;
  }
  const k = Math.min(fit(ax, dx, BOARD_W), fit(ay, dy, BOARD_H));
  return [Math.round(ax + dx * k), Math.round(ay + dy * k)];
}

/** True when the drag is too small to make a shape. */
export function tooSmall(tool: ShapeTool, ax: number, ay: number, x: number, y: number): boolean {
  const dx = Math.abs(x - ax);
  const dy = Math.abs(y - ay);
  return tool === "line" || tool === "arrow" ? Math.hypot(dx, dy) < MIN_SHAPE : Math.max(dx, dy) < MIN_SHAPE;
}

/** Outline of the shape as flat x,y board coordinates (first point = stroke BEGIN). */
export function shapePoints(tool: ShapeTool, ax: number, ay: number, x: number, y: number): number[] {
  const x0 = clampX(ax);
  const y0 = clampY(ay);
  const x1 = clampX(x);
  const y1 = clampY(y);
  if (tool === "line") return [x0, y0, x1, y1];
  if (tool === "arrow") {
    const len = Math.hypot(x1 - x0, y1 - y0) || 1;
    const head = Math.min(60, Math.max(14, len * 0.28));
    const ang = Math.atan2(y1 - y0, x1 - x0);
    const h1x = clampX(x1 - head * Math.cos(ang - 0.5));
    const h1y = clampY(y1 - head * Math.sin(ang - 0.5));
    const h2x = clampX(x1 - head * Math.cos(ang + 0.5));
    const h2y = clampY(y1 - head * Math.sin(ang + 0.5));
    // Doubled turning points keep the head sharp under midpoint smoothing.
    return [x0, y0, x1, y1, x1, y1, h1x, h1y, h1x, h1y, x1, y1, x1, y1, h2x, h2y];
  }
  if (tool === "triangle") {
    const top = Math.min(y0, y1);
    const bot = Math.max(y0, y1);
    const cx = Math.round((x0 + x1) / 2);
    const l = Math.min(x0, x1);
    const r = Math.max(x0, x1);
    return [cx, top, r, bot, r, bot, l, bot, l, bot, cx, top, cx, top];
  }
  if (tool === "star") {
    const cx = (x0 + x1) / 2;
    const cy = (y0 + y1) / 2;
    const rx = Math.abs(x1 - x0) / 2;
    const ry = Math.abs(y1 - y0) / 2;
    const out: number[] = [];
    for (let i = 0; i <= 10; i++) {
      const a = -Math.PI / 2 + (i * Math.PI) / 5;
      const k = i % 2 === 0 ? 1 : 0.42;
      const px = clampX(cx + rx * k * Math.cos(a));
      const py = clampY(cy + ry * k * Math.sin(a));
      out.push(px, py, px, py);
    }
    return out;
  }
  if (tool === "rect") {
    // A, B, B, C, C, D, D, A — doubled corners keep the smoothed stroke straight and sharp.
    return [x0, y0, x1, y0, x1, y0, x1, y1, x1, y1, x0, y1, x0, y1, x0, y0];
  }
  const cx = (x0 + x1) / 2;
  const cy = (y0 + y1) / 2;
  const rx = Math.abs(x1 - x0) / 2;
  const ry = Math.abs(y1 - y0) / 2;
  // Ramanujan's perimeter approximation; ~1 point per 14 units, 16..72 points.
  const h = ((rx - ry) * (rx - ry)) / Math.max(1e-6, (rx + ry) * (rx + ry));
  const per = Math.PI * (rx + ry) * (1 + (3 * h) / (10 + Math.sqrt(4 - 3 * h)));
  const n = Math.max(16, Math.min(72, Math.round(per / 14)));
  const out: number[] = [];
  // Start at the top so the (tiny) seam of the smoothed loop sits where it is least visible.
  for (let i = 0; i <= n; i++) {
    const a = -Math.PI / 2 + (i / n) * Math.PI * 2;
    out.push(clampX(cx + rx * Math.cos(a)), clampY(cy + ry * Math.sin(a)));
  }
  return out;
}
