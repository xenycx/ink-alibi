// Board models. A board is an ordered list of items (strokes and fills) in z-order.

import { FLAG_PRESSURE, KIND_ERASER, KIND_PEN, type RelayFrame, type RGBA } from "../net/codec";
import { ERASER, PALETTE, SIZES } from "./palette";

/** Resolved style of a stroke (legacy BEGIN frames are mapped into the same shape). */
export interface StrokeStyle {
  kind: number; // KIND_*
  flags: number; // FLAG_*
  width: number; // board units
  rgba: RGBA;
}

export interface Stroke {
  type: "stroke";
  author: number;
  style: StrokeStyle;
  pts: number[]; // flat x,y
  /** Per-point pressure 0..255 (FLAG_PRESSURE strokes only). */
  pressure?: number[];
  open: boolean;
}

export interface Fill {
  type: "fill";
  author: number;
  rgba: RGBA;
  tol: number;
  x: number;
  y: number;
  open: false;
  /** Cached rendered fill (board resolution); cleared when anything below it changes. */
  image?: HTMLCanvasElement | null;
}

export type Item = Stroke | Fill;

export type ChangeKind = "append" | "redraw";

/** "#rrggbb" → RGBA (alpha 255). */
export function hexToRgba(hex: string, a = 255): RGBA {
  const m = /^#?([0-9a-f]{6})$/i.exec(hex.trim());
  const n = m ? parseInt(m[1] ?? "0", 16) : 0;
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255, a];
}

export function rgbaToHex(c: RGBA): string {
  return "#" + [c[0], c[1], c[2]].map((v) => v.toString(16).padStart(2, "0")).join("");
}

export function rgbaCss(c: RGBA): string {
  return `rgba(${c[0]},${c[1]},${c[2]},${(c[3] / 255).toFixed(3)})`;
}

/** Style for a legacy BEGIN (palette index + size index). */
export function legacyStyle(color: number, size: number): StrokeStyle {
  return {
    kind: color === ERASER ? KIND_ERASER : KIND_PEN,
    flags: 0,
    width: SIZES[size] ?? 10,
    rgba: hexToRgba(PALETTE[color] ?? PALETTE[1] ?? "#1b1b1f"),
  };
}

/** All items of one canvas, in z-order. */
export class BoardModel {
  /** Items in z-order (named `strokes` for history; fills live here too). */
  readonly strokes: Item[] = [];
  version = 0;
  private readonly openBy = new Map<number, Stroke>();
  private readonly listeners = new Set<(kind: ChangeKind) => void>();

  begin(author: number, style: StrokeStyle, x: number, y: number): void {
    const prev = this.openBy.get(author);
    if (prev) prev.open = false;
    const s: Stroke = { type: "stroke", author, style, pts: [x, y], open: true };
    if (style.flags & FLAG_PRESSURE) s.pressure = [128];
    this.strokes.push(s);
    this.openBy.set(author, s);
    this.changed("append");
  }

  points(author: number, flat: number[], pressure?: number[]): void {
    const s = this.openBy.get(author);
    if (!s || flat.length < 2) return;
    const n = flat.length - (flat.length % 2);
    for (let i = 0; i < n; i++) s.pts.push(flat[i] ?? 0);
    if (s.pressure) {
      const first = s.pressure.length === 1 && s.pts.length === n + 2;
      // The BEGIN point takes the pressure of the first real sample.
      if (first) s.pressure[0] = pressure?.[0] ?? 128;
      for (let i = 0; i < n / 2; i++) s.pressure.push(pressure?.[i] ?? 128);
    }
    this.changed("append");
  }

  end(author: number): void {
    const s = this.openBy.get(author);
    if (!s) return;
    s.open = false;
    this.openBy.delete(author);
    this.changed("append");
  }

  fill(author: number, rgba: RGBA, tol: number, x: number, y: number): void {
    this.strokes.push({ type: "fill", author, rgba, tol, x, y, open: false });
    this.changed("append");
  }

  /** Removes the last item on this board by `author` (open or closed). */
  undo(author: number): void {
    for (let i = this.strokes.length - 1; i >= 0; i--) {
      const s = this.strokes[i];
      if (s && s.author === author) {
        this.strokes.splice(i, 1);
        if (this.openBy.get(author) === s) this.openBy.delete(author);
        this.invalidateFrom(i);
        this.changed("redraw");
        return;
      }
    }
  }

  clear(): void {
    if (this.strokes.length === 0 && this.openBy.size === 0) return;
    this.strokes.length = 0;
    this.openBy.clear();
    this.changed("redraw");
  }

  /** Drops cached fill images at or above index i (something below them changed). */
  private invalidateFrom(i: number): void {
    for (let j = i; j < this.strokes.length; j++) {
      const it = this.strokes[j];
      if (it?.type === "fill") it.image = undefined;
    }
  }

  onChange(fn: (kind: ChangeKind) => void): () => void {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  }

  private changed(kind: ChangeKind): void {
    this.version++;
    for (const fn of this.listeners) fn(kind);
  }
}

/** All boards of a room keyed by canvas id (owner slot, or 255 for the shared canvas). */
export class CanvasModel {
  private readonly map = new Map<number, BoardModel>();

  board(canvas: number): BoardModel {
    let b = this.map.get(canvas);
    if (!b) {
      b = new BoardModel();
      this.map.set(canvas, b);
    }
    return b;
  }

  apply(f: RelayFrame): void {
    const b = this.board(f.canvas);
    switch (f.op) {
      case 1:
        b.begin(f.author, legacyStyle(f.color ?? 1, f.size ?? 1), f.x ?? 0, f.y ?? 0);
        break;
      case 6:
        b.begin(
          f.author,
          { kind: f.kind ?? KIND_PEN, flags: f.flags ?? 0, width: f.width ?? 10, rgba: f.rgba ?? [27, 27, 31, 255] },
          f.x ?? 0,
          f.y ?? 0,
        );
        break;
      case 2:
      case 7:
        if (f.points) b.points(f.author, f.points, f.pressure);
        break;
      case 3:
        b.end(f.author);
        break;
      case 4:
        b.undo(f.author);
        break;
      case 5:
        b.clear();
        break;
      case 8:
        b.fill(f.author, f.rgba ?? [27, 27, 31, 255], f.tol ?? 32, f.x ?? 0, f.y ?? 0);
        break;
    }
  }

  /** Clears every board. Board instances are kept so attached views stay valid. */
  reset(): void {
    for (const b of this.map.values()) b.clear();
  }

  boards(): Map<number, BoardModel> {
    return this.map;
  }
}
