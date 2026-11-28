// Shape tools: turn an anchor + current point into an outline point list in board coordinates.
//
// Shapes travel as ordinary strokes (PROTOCOL §5), so the renderer's midpoint smoothing applies.
// To keep rectangle corners sharp with that smoothing, every corner is emitted twice: the
// midpoint of two equal points is the point itself, so the curve degenerates into straight
// segments meeting exactly at the corner (round joins come from the round caps/joins).
// Lines (2 points) are drawn straight by the renderer anyway; ellipses rely on the smoothing.

import { BOARD_H, BOARD_W } from "./palette";

export type ShapeTool = "line" | "rect" | "ellipse";
export type DrawTool = "pen" | ShapeTool;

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
  if (tool === "line") {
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
  return tool === "line" ? Math.hypot(dx, dy) < MIN_SHAPE : Math.max(dx, dy) < MIN_SHAPE;
}

/** Outline of the shape as flat x,y board coordinates (first point = stroke BEGIN). */
export function shapePoints(tool: ShapeTool, ax: number, ay: number, x: number, y: number): number[] {
  const x0 = clampX(ax);
  const y0 = clampY(ay);
  const x1 = clampX(x);
  const y1 = clampY(y);
  if (tool === "line") return [x0, y0, x1, y1];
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

/**
 * Traces a finished stroke's path exactly like CanvasView does in one pass
 * (quadratic curves through segment midpoints, straight tail). Used for live previews.
 */
export function tracePath(ctx: CanvasRenderingContext2D, pts: number[]): void {
  const n = pts.length >> 1;
  if (n === 0) return;
  const X = (i: number): number => pts[i * 2] ?? 0;
  const Y = (i: number): number => pts[i * 2 + 1] ?? 0;
  ctx.moveTo(X(0), Y(0));
  for (let i = 1; i <= n - 2; i++) {
    ctx.quadraticCurveTo(X(i), Y(i), (X(i) + X(i + 1)) / 2, (Y(i) + Y(i + 1)) / 2);
  }
  if (n > 1) ctx.lineTo(X(n - 1), Y(n - 1));
  else ctx.lineTo(X(0), Y(0));
}
