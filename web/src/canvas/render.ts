// Item renderer shared by CanvasView, the input preview, fills and the eyedropper.
// Every function draws in board coordinates: the caller sets the transform.
//
// A stroke is always painted in ONE path operation (stroke or fill), so translucent strokes
// never darken where segments overlap. Pressure strokes become a filled outline polygon.

import {
  FLAG_CLOSED, FLAG_DASHED, FLAG_MIRROR_X, FLAG_MIRROR_Y,
  KIND_ERASER, KIND_HIGHLIGHTER, KIND_MARKER, KIND_SHAPE_FILLED,
} from "../net/codec";
import { floodFill } from "./fill";
import { type BoardModel, type Fill, type Item, rgbaCss, type Stroke } from "./model";
import { BOARD_H, BOARD_W } from "./palette";

/** Width multiplier for a pressure byte (0..255). */
export function pressureWidth(width: number, p: number): number {
  return width * (0.18 + 0.82 * (p / 255));
}

/** Traces the smoothed centre line: quadratic curves through segment midpoints, straight tail. */
export function tracePath(ctx: CanvasRenderingContext2D | Path2D, pts: number[], closed = false): void {
  const n = pts.length >> 1;
  if (n === 0) return;
  const X = (i: number): number => pts[i * 2] ?? 0;
  const Y = (i: number): number => pts[i * 2 + 1] ?? 0;
  ctx.moveTo(X(0), Y(0));
  for (let i = 1; i <= n - 2; i++) {
    ctx.quadraticCurveTo(X(i), Y(i), (X(i) + X(i + 1)) / 2, (Y(i) + Y(i + 1)) / 2);
  }
  if (n > 1) ctx.lineTo(X(n - 1), Y(n - 1));
  else ctx.lineTo(X(0) + 0.01, Y(0));
  if (closed) ctx.closePath();
}

/**
 * Outline of a variable-width stroke as one closed polygon (left side forward, round end cap,
 * right side back, round start cap). Filled with the nonzero rule it paints every pixel once.
 */
function traceOutline(ctx: CanvasRenderingContext2D, pts: number[], pr: number[], width: number): void {
  const n = pts.length >> 1;
  const X = (i: number): number => pts[i * 2] ?? 0;
  const Y = (i: number): number => pts[i * 2 + 1] ?? 0;
  const W = (i: number): number => pressureWidth(width, pr[i] ?? 128) / 2;
  if (n === 1) {
    ctx.moveTo(X(0) + W(0), Y(0));
    ctx.arc(X(0), Y(0), W(0), 0, Math.PI * 2);
    return;
  }
  // Smooth the radii a little so pressure noise does not make lumpy edges.
  const r: number[] = [];
  for (let i = 0; i < n; i++) r.push((W(Math.max(0, i - 1)) + 2 * W(i) + W(Math.min(n - 1, i + 1))) / 4);
  const L: number[] = [];
  const R: number[] = [];
  for (let i = 0; i < n; i++) {
    const a = Math.max(0, i - 1);
    const b = Math.min(n - 1, i + 1);
    let dx = X(b) - X(a);
    let dy = Y(b) - Y(a);
    const len = Math.hypot(dx, dy) || 1;
    dx /= len;
    dy /= len;
    const ri = r[i] ?? 1;
    L.push(X(i) - dy * ri, Y(i) + dx * ri);
    R.push(X(i) + dy * ri, Y(i) - dx * ri);
  }
  const side = (s: number[], fwd: boolean): void => {
    const m = s.length >> 1;
    const idx = (k: number): number => (fwd ? k : m - 1 - k);
    const sx = (k: number): number => s[idx(k) * 2] ?? 0;
    const sy = (k: number): number => s[idx(k) * 2 + 1] ?? 0;
    for (let k = 1; k <= m - 2; k++) ctx.quadraticCurveTo(sx(k), sy(k), (sx(k) + sx(k + 1)) / 2, (sy(k) + sy(k + 1)) / 2);
    ctx.lineTo(sx(m - 1), sy(m - 1));
  };
  ctx.moveTo(L[0] ?? 0, L[1] ?? 0);
  side(L, true);
  // End cap: half circle from L[n-1] to R[n-1] around the last point.
  const ex = X(n - 1);
  const ey = Y(n - 1);
  const ea = Math.atan2((L[(n - 1) * 2 + 1] ?? 0) - ey, (L[(n - 1) * 2] ?? 0) - ex);
  ctx.arc(ex, ey, r[n - 1] ?? 1, ea, ea + Math.PI, true);
  side(R, false);
  const sx = X(0);
  const sy = Y(0);
  const sa = Math.atan2((R[1] ?? 0) - sy, (R[0] ?? 0) - sx);
  ctx.arc(sx, sy, r[0] ?? 1, sa, sa + Math.PI, true);
  ctx.closePath();
}

function strokeOnce(ctx: CanvasRenderingContext2D, s: Stroke): void {
  const { kind, flags, width } = s.style;
  const pts = s.pts;
  const n = pts.length >> 1;
  if (n === 0) return;
  const color = kind === KIND_ERASER ? "#000" : rgbaCss(s.style.rgba);
  const closed = (flags & FLAG_CLOSED) !== 0 && n > 2;
  ctx.globalCompositeOperation =
    kind === KIND_ERASER ? "destination-out" : kind === KIND_HIGHLIGHTER ? "multiply" : "source-over";
  ctx.lineCap = kind === KIND_MARKER || kind === KIND_HIGHLIGHTER ? "butt" : "round";
  ctx.lineJoin = kind === KIND_MARKER ? "bevel" : "round";
  if (kind === KIND_HIGHLIGHTER) ctx.lineCap = "square";

  if (s.pressure && s.pressure.length > 0 && !(flags & FLAG_DASHED)) {
    ctx.fillStyle = color;
    ctx.beginPath();
    traceOutline(ctx, pts, s.pressure, width);
    ctx.fill("nonzero");
    return;
  }
  if (n === 1) {
    ctx.fillStyle = color;
    ctx.beginPath();
    if (ctx.lineCap === "round") ctx.arc(pts[0] ?? 0, pts[1] ?? 0, width / 2, 0, Math.PI * 2);
    else ctx.rect((pts[0] ?? 0) - width / 2, (pts[1] ?? 0) - width / 2, width, width);
    ctx.fill();
    return;
  }
  ctx.beginPath();
  tracePath(ctx, pts, closed);
  if (kind === KIND_SHAPE_FILLED) {
    ctx.fillStyle = color;
    ctx.fill("nonzero");
    // Opaque fills also get an outline so edges are as round/thick as the stroke width.
    if (s.style.rgba[3] < 255) return;
  }
  ctx.strokeStyle = color;
  ctx.lineWidth = width;
  ctx.setLineDash(flags & FLAG_DASHED ? [Math.max(2, width * 1.6), Math.max(4, width * 1.8)] : []);
  ctx.stroke();
  ctx.setLineDash([]);
}

/** Draws a stroke (with its mirror copies). */
export function drawStroke(ctx: CanvasRenderingContext2D, s: Stroke): void {
  const mx = (s.style.flags & FLAG_MIRROR_X) !== 0;
  const my = (s.style.flags & FLAG_MIRROR_Y) !== 0;
  strokeOnce(ctx, s);
  const copy = (a: number, d: number, e: number, f: number): void => {
    ctx.save();
    ctx.transform(a, 0, 0, d, e, f);
    strokeOnce(ctx, s);
    ctx.restore();
  };
  if (mx) copy(-1, 1, BOARD_W, 0);
  if (my) copy(1, -1, 0, BOARD_H);
  if (mx && my) copy(-1, -1, BOARD_W, BOARD_H);
  ctx.globalCompositeOperation = "source-over";
}

/** Draws a fill (resolving and caching its image on first use). */
export function drawFill(ctx: CanvasRenderingContext2D, f: Fill, board: BoardModel): void {
  if (f.image === undefined) f.image = resolveFill(f, board);
  if (!f.image) return;
  ctx.globalCompositeOperation = "source-over";
  ctx.drawImage(f.image, 0, 0, BOARD_W, BOARD_H);
}

export function drawItem(ctx: CanvasRenderingContext2D, it: Item, board: BoardModel): void {
  if (it.type === "fill") drawFill(ctx, it, board);
  else drawStroke(ctx, it);
}

function scratch(): CanvasRenderingContext2D | null {
  const c = document.createElement("canvas");
  c.width = BOARD_W;
  c.height = BOARD_H;
  return c.getContext("2d", { willReadFrequently: true });
}

/**
 * Renders items [0, upto) of the board at board resolution (1 px per board unit, independent of
 * the display) so every client sees the same pixels. Used by fills and the eyedropper.
 */
export function rasterize(board: BoardModel, upto: number): CanvasRenderingContext2D | null {
  const ctx = scratch();
  if (!ctx) return null;
  ctx.lineCap = "round";
  ctx.lineJoin = "round";
  const items = board.strokes;
  for (let i = 0; i < upto && i < items.length; i++) {
    const it = items[i];
    if (it) drawItem(ctx, it, board);
  }
  return ctx;
}

function resolveFill(f: Fill, board: BoardModel): HTMLCanvasElement | null {
  const idx = board.strokes.indexOf(f);
  if (idx < 0) return null;
  const src = rasterize(board, idx);
  if (!src) return null;
  const img = src.getImageData(0, 0, BOARD_W, BOARD_H);
  const mask = floodFill(img.data, BOARD_W, BOARD_H, Math.round(f.x), Math.round(f.y), f.tol);
  if (!mask) return null;
  const out = document.createElement("canvas");
  out.width = BOARD_W;
  out.height = BOARD_H;
  const octx = out.getContext("2d");
  if (!octx) return null;
  const res = octx.createImageData(BOARD_W, BOARD_H);
  const d = res.data;
  const [r, g, b, a] = f.rgba;
  for (let i = 0; i < mask.length; i++) {
    if (!mask[i]) continue;
    const o = i * 4;
    d[o] = r;
    d[o + 1] = g;
    d[o + 2] = b;
    d[o + 3] = a;
  }
  octx.putImageData(res, 0, 0);
  return out;
}

/** Colour at a board point of the composite (null = bare paper). */
export function sampleColor(board: BoardModel, x: number, y: number): [number, number, number, number] | null {
  const ctx = rasterize(board, board.strokes.length);
  if (!ctx) return null;
  const px = Math.max(0, Math.min(BOARD_W - 1, Math.round(x)));
  const py = Math.max(0, Math.min(BOARD_H - 1, Math.round(y)));
  const d = ctx.getImageData(px, py, 1, 1).data;
  if ((d[3] ?? 0) < 8) return null;
  return [d[0] ?? 0, d[1] ?? 0, d[2] ?? 0, 255];
}
