// CanvasView — renders one BoardModel into a <canvas>.
//
// * The backing store matches the element's CSS box × devicePixelRatio (capped at 2).
// * The 1000×750 board is fitted into that box keeping 4:3 (centred, letterboxed in paper colour
//   if the element is not exactly 4:3). If the element has no CSS aspect-ratio, 4 / 3 is set.
// * Two layers: finished items are painted once onto an offscreen "committed" canvas; the visible
//   canvas is that layer plus every item from the first still-open stroke on, redrawn whole each
//   frame. A stroke is painted in one path operation, so translucent strokes have no seams.
//   "redraw", resize and attach rebuild the committed layer. All views share ONE
//   requestAnimationFrame and ONE ResizeObserver, so dozens of mini canvases stay cheap.
// * Rendering itself lives in render.ts (pen, marker, highlighter, pressure, mirror, fills).
// * The canvas is transparent: the paper (a cosmetic) is the element's CSS background
//   (.board-canvas[data-paper]), and the eraser cuts strokes away (destination-out) to show it.
// * Optional pen tip: an element moved to the head of the stroke being drawn right now.

import { applyPaper } from "../ui/cosmetics";
import type { BoardModel, Stroke } from "./model";
import { BOARD_H, BOARD_W } from "./palette";
import { drawItem } from "./render";

const MAX_DPR = 2;

/** Maps an element box (any unit) to the fitted board: scale and offsets in the same unit. */
export function fitBoard(w: number, h: number): { scale: number; ox: number; oy: number } {
  const scale = Math.max(1e-6, Math.min(w / BOARD_W, h / BOARD_H));
  return { scale, ox: (w - BOARD_W * scale) / 2, oy: (h - BOARD_H * scale) / 2 };
}

// ---- shared scheduler ----
const dirty = new Set<CanvasView>();
let rafId = 0;
function schedule(v: CanvasView): void {
  dirty.add(v);
  if (rafId === 0) rafId = requestAnimationFrame(flushAll);
}
function flushAll(): void {
  rafId = 0;
  const views = [...dirty];
  dirty.clear();
  for (const v of views) v.flush();
}

// ---- shared resize observer ----
const byEl = new WeakMap<Element, CanvasView>();
let ro: ResizeObserver | null = null;
function observer(): ResizeObserver {
  if (!ro) {
    ro = new ResizeObserver((entries) => {
      for (const e of entries) {
        const v = byEl.get(e.target);
        if (!v) continue;
        const box = e.contentBoxSize?.[0];
        const w = box ? box.inlineSize : e.contentRect.width;
        const h = box ? box.blockSize : e.contentRect.height;
        v.resized(w, h);
      }
    });
  }
  return ro;
}

export class CanvasView {
  private readonly el: HTMLCanvasElement;
  private readonly ctx: CanvasRenderingContext2D;
  private board: BoardModel | null = null;
  private unsub: (() => void) | null = null;
  private needFull = true;
  private cssW = 0;
  private cssH = 0;
  /** Offscreen layer holding items [0, scanFrom), all finished. */
  private readonly committed: HTMLCanvasElement = document.createElement("canvas");
  private readonly cctx: CanvasRenderingContext2D;
  /** Items before this index are finished and painted on the committed layer. */
  private scanFrom = 0;
  /** Zoom/pan of the board inside the element (own board only): scale ≥ 1, pan in board units. */
  private zoom = { k: 1, x: 0, y: 0 };
  private destroyed = false;
  private tip: HTMLElement | null = null;
  private tipTimer: ReturnType<typeof setTimeout> | undefined;

  constructor(el: HTMLCanvasElement, board?: BoardModel) {
    this.el = el;
    const ctx = el.getContext("2d");
    if (!ctx) throw new Error("2D canvas unavailable");
    this.ctx = ctx;
    const cctx = this.committed.getContext("2d");
    if (!cctx) throw new Error("2D canvas unavailable");
    this.cctx = cctx;
    if (getComputedStyle(el).aspectRatio === "auto") el.style.aspectRatio = "4 / 3";
    // Intrinsic size 4:3 until the first measurement.
    el.width = BOARD_W;
    el.height = BOARD_H;
    byEl.set(el, this);
    observer().observe(el);
    if (board) this.attach(board);
    else schedule(this);
  }

  attach(board: BoardModel): void {
    if (this.destroyed) return;
    this.unsub?.();
    this.board = board;
    this.unsub = board.onChange((kind) => {
      if (kind === "redraw") this.needFull = true;
      schedule(this);
    });
    this.needFull = true;
    schedule(this);
  }

  /** Paper cosmetic (economy item id; undefined = plain paper). */
  setPaper(id: string | undefined): void {
    applyPaper(this.el, id);
  }

  /**
   * Pen-tip element shown at the head of the stroke in progress (other players' boards). It is
   * positioned inside the canvas's offset parent; null removes it.
   */
  setTip(tip: HTMLElement | null): void {
    if (this.tip && this.tip !== tip) this.tip.hidden = true;
    this.tip = tip;
    if (tip) {
      tip.hidden = true;
      schedule(this);
    }
  }

  private moveTip(): void {
    const tip = this.tip;
    const board = this.board;
    if (!tip || !board) return;
    let open: Stroke | undefined;
    for (let i = board.strokes.length - 1; i >= 0 && i >= board.strokes.length - 4; i--) {
      const s = board.strokes[i];
      if (s?.type === "stroke" && s.open && s.pts.length >= 2) {
        open = s;
        break;
      }
    }
    clearTimeout(this.tipTimer);
    if (!open) {
      this.tipTimer = setTimeout(() => {
        if (this.tip) this.tip.hidden = true;
      }, 350);
      return;
    }
    const n = open.pts.length;
    const [bx, by] = this.toScreen(open.pts[n - 2] ?? 0, open.pts[n - 1] ?? 0);
    const x = this.el.offsetLeft + bx;
    const y = this.el.offsetTop + by;
    tip.style.transform = `translate(${x.toFixed(1)}px, ${y.toFixed(1)}px)`;
    tip.hidden = false;
  }

  destroy(): void {
    if (this.destroyed) return;
    this.destroyed = true;
    clearTimeout(this.tipTimer);
    this.unsub?.();
    this.unsub = null;
    this.board = null;
    dirty.delete(this);
    ro?.unobserve(this.el);
    byEl.delete(this.el);
  }

  /** @internal called by the shared ResizeObserver. */
  resized(w: number, h: number): void {
    if (this.destroyed) return;
    if (w === this.cssW && h === this.cssH) return;
    this.cssW = w;
    this.cssH = h;
    this.needFull = true;
    schedule(this);
  }

  /** @internal called by the shared rAF scheduler. */
  flush(): void {
    if (this.destroyed) return;
    if (this.needFull) this.repaint();
    else this.drawIncrement();
    if (this.tip) this.moveTip();
  }

  /** Current zoom (own board). */
  getZoom(): { k: number; x: number; y: number } {
    return { ...this.zoom };
  }

  /** Sets zoom k (1..8) and pan (board units at the top-left of the view), clamped. */
  setZoom(k: number, x: number, y: number): void {
    const kk = Math.min(8, Math.max(1, k));
    const maxX = BOARD_W - BOARD_W / kk;
    const maxY = BOARD_H - BOARD_H / kk;
    const z = { k: kk, x: Math.min(maxX, Math.max(0, x)), y: Math.min(maxY, Math.max(0, y)) };
    if (z.k === this.zoom.k && z.x === this.zoom.x && z.y === this.zoom.y) return;
    this.zoom = z;
    this.needFull = true;
    schedule(this);
  }

  /** CSS-pixel transform of the board inside the element (fit × zoom). */
  private cssTransform(): { scale: number; ox: number; oy: number } {
    const { scale, ox, oy } = fitBoard(this.cssW, this.cssH);
    const z = this.zoom;
    return { scale: scale * z.k, ox: ox - z.x * scale * z.k, oy: oy - z.y * scale * z.k };
  }

  /** Board → element CSS pixels. */
  toScreen(x: number, y: number): [number, number] {
    const t = this.cssTransform();
    return [t.ox + x * t.scale, t.oy + y * t.scale];
  }

  /** Element CSS pixels → board units (not clamped). */
  toBoard(px: number, py: number): [number, number] {
    const t = this.cssTransform();
    return [(px - t.ox) / t.scale, (py - t.oy) / t.scale];
  }

  private setup(): void {
    const dpr = Math.min(MAX_DPR, Math.max(1, window.devicePixelRatio || 1));
    const bw = Math.max(1, Math.round(this.cssW * dpr));
    const bh = Math.max(1, Math.round(this.cssH * dpr));
    for (const c of [this.el, this.committed]) {
      if (c.width !== bw) c.width = bw;
      if (c.height !== bh) c.height = bh;
    }
    const cctx = this.cctx;
    cctx.setTransform(1, 0, 0, 1, 0, 0);
    cctx.clearRect(0, 0, bw, bh);
    cctx.save();
    this.clipBoard(cctx, bw, bh);
  }

  /** Board transform + clip to the visible board area. */
  private clipBoard(ctx: CanvasRenderingContext2D, bw: number, bh: number): void {
    const { scale, ox, oy } = fitBoard(bw, bh);
    const z = this.zoom;
    const s = scale * z.k;
    ctx.setTransform(s, 0, 0, s, ox - z.x * s, oy - z.y * s);
    ctx.beginPath();
    ctx.rect(z.x, z.y, BOARD_W / z.k, BOARD_H / z.k);
    ctx.clip();
    ctx.lineCap = "round";
    ctx.lineJoin = "round";
  }

  private repaint(): void {
    if (this.cssW <= 0 || this.cssH <= 0) return; // hidden: wait for a real size
    this.needFull = false;
    this.cctx.restore();
    this.setup();
    this.scanFrom = 0;
    this.drawIncrement();
  }

  private drawIncrement(): void {
    const board = this.board;
    if (!board || this.cssW <= 0 || this.cssH <= 0) return;
    const items = board.strokes;
    if (this.scanFrom > items.length) {
      // Items vanished without a "redraw" (should not happen): rebuild.
      this.needFull = true;
      this.repaint();
      return;
    }
    // Commit the finished prefix.
    while (this.scanFrom < items.length) {
      const it = items[this.scanFrom];
      if (!it) {
        this.scanFrom++;
        continue;
      }
      if (it.open) break;
      drawItem(this.cctx, it, board);
      this.scanFrom++;
    }
    // Visible = committed + the live tail, drawn whole.
    const ctx = this.ctx;
    const bw = this.el.width;
    const bh = this.el.height;
    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.globalCompositeOperation = "source-over";
    ctx.clearRect(0, 0, bw, bh);
    ctx.drawImage(this.committed, 0, 0);
    if (this.scanFrom < items.length) {
      ctx.save();
      this.clipBoard(ctx, bw, bh);
      for (let i = this.scanFrom; i < items.length; i++) {
        const it = items[i];
        if (it) drawItem(ctx, it, board);
      }
      ctx.restore();
    }
  }
}
