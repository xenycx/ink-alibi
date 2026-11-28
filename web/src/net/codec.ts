// Binary stroke codec. All multi-byte values are little-endian.

export interface RelayFrame {
  op: 1 | 2 | 3 | 4 | 5 | 6 | 7 | 8;
  canvas: number;
  author: number;
  color?: number;
  size?: number;
  x?: number;
  y?: number;
  points?: number[]; // flat x,y
  // v2 (BEGIN2 / POINTS2 / FILL)
  kind?: number;
  flags?: number;
  width?: number;
  rgba?: [number, number, number, number];
  pressure?: number[]; // one 0..255 value per point (POINTS2)
  tol?: number; // FILL tolerance
}

export interface LogFrame {
  kind: 0 | 1 | 2; // snapshot | replay | batch (strokes held back by visibility: apply, no reset)
  round: number;
  durationMs: number;
  entries: { t: number; frame: RelayFrame }[];
}

export const OP_BEGIN = 1;
export const OP_POINTS = 2;
export const OP_END = 3;
export const OP_UNDO = 4;
export const OP_CLEAR = 5;
export const OP_BEGIN2 = 6;
export const OP_POINTS2 = 7;
export const OP_FILL = 8;
export const OP_LOG = 11;

/** BEGIN2 stroke kinds (server proto.Kind*). */
export const KIND_PEN = 0;
export const KIND_MARKER = 1;
export const KIND_HIGHLIGHTER = 2;
export const KIND_ERASER = 3;
export const KIND_SHAPE = 4;
export const KIND_SHAPE_FILLED = 5;
const NUM_KINDS = 6;

/** BEGIN2 flag bits (server proto.Flag*). */
export const FLAG_DASHED = 1 << 0;
export const FLAG_MIRROR_X = 1 << 1;
export const FLAG_MIRROR_Y = 1 << 2;
export const FLAG_CLOSED = 1 << 3;
export const FLAG_PRESSURE = 1 << 4;
const FLAGS_MASK = 0x1f;

/** Max BEGIN2 width in board units. */
export const MAX_WIDTH = 120;

export type RGBA = [number, number, number, number];

/** Max points per POINTS frame. */
export const MAX_POINTS_PER_FRAME = 64;

const NUM_COLORS = 16 + 8 * 8; // base colours + cosmetic palette blocks (canvas/palette.ts)
const NUM_SIZES = 4;

function i16(v: number): number {
  const n = Math.round(v);
  return n < -32768 ? -32768 : n > 32767 ? 32767 : n;
}

export function encodeBegin(color: number, size: number, x: number, y: number): Uint8Array {
  const b = new Uint8Array(7);
  const dv = new DataView(b.buffer);
  dv.setUint8(0, OP_BEGIN);
  dv.setUint8(1, color & 0xff);
  dv.setUint8(2, size & 0xff);
  dv.setInt16(3, i16(x), true);
  dv.setInt16(5, i16(y), true);
  return b;
}

/** Encodes a flat x,y list into one or more POINTS frames of at most 64 points each. */
export function encodePoints(flat: number[]): Uint8Array[] {
  const out: Uint8Array[] = [];
  const total = Math.floor(flat.length / 2);
  for (let start = 0; start < total; start += MAX_POINTS_PER_FRAME) {
    const n = Math.min(MAX_POINTS_PER_FRAME, total - start);
    const b = new Uint8Array(2 + 4 * n);
    const dv = new DataView(b.buffer);
    dv.setUint8(0, OP_POINTS);
    dv.setUint8(1, n);
    for (let i = 0; i < n; i++) {
      const p = (start + i) * 2;
      dv.setInt16(2 + i * 4, i16(flat[p] ?? 0), true);
      dv.setInt16(4 + i * 4, i16(flat[p + 1] ?? 0), true);
    }
    out.push(b);
  }
  return out;
}

export function encodeBegin2(kind: number, flags: number, width: number, rgba: RGBA, x: number, y: number): Uint8Array {
  const b = new Uint8Array(12);
  const dv = new DataView(b.buffer);
  dv.setUint8(0, OP_BEGIN2);
  dv.setUint8(1, kind);
  dv.setUint8(2, flags & FLAGS_MASK);
  dv.setUint8(3, Math.max(1, Math.min(MAX_WIDTH, Math.round(width))));
  for (let i = 0; i < 4; i++) dv.setUint8(4 + i, rgba[i] ?? 0);
  dv.setInt16(8, i16(x), true);
  dv.setInt16(10, i16(y), true);
  return b;
}

/** Encodes points with per-point pressure (0..255) into POINTS2 frames of at most 64 points. */
export function encodePoints2(flat: number[], pressure: number[]): Uint8Array[] {
  const out: Uint8Array[] = [];
  const total = Math.floor(flat.length / 2);
  for (let start = 0; start < total; start += MAX_POINTS_PER_FRAME) {
    const n = Math.min(MAX_POINTS_PER_FRAME, total - start);
    const b = new Uint8Array(2 + 5 * n);
    const dv = new DataView(b.buffer);
    dv.setUint8(0, OP_POINTS2);
    dv.setUint8(1, n);
    for (let i = 0; i < n; i++) {
      const p = (start + i) * 2;
      dv.setInt16(2 + i * 5, i16(flat[p] ?? 0), true);
      dv.setInt16(4 + i * 5, i16(flat[p + 1] ?? 0), true);
      dv.setUint8(6 + i * 5, Math.max(0, Math.min(255, Math.round(pressure[start + i] ?? 128))));
    }
    out.push(b);
  }
  return out;
}

export function encodeFill(rgba: RGBA, tol: number, x: number, y: number): Uint8Array {
  const b = new Uint8Array(10);
  const dv = new DataView(b.buffer);
  dv.setUint8(0, OP_FILL);
  for (let i = 0; i < 4; i++) dv.setUint8(1 + i, rgba[i] ?? 0);
  dv.setUint8(5, Math.max(0, Math.min(255, Math.round(tol))));
  dv.setInt16(6, i16(x), true);
  dv.setInt16(8, i16(y), true);
  return b;
}

export function encodeEnd(): Uint8Array { return Uint8Array.of(OP_END); }
export function encodeUndo(): Uint8Array { return Uint8Array.of(OP_UNDO); }
export function encodeClear(): Uint8Array { return Uint8Array.of(OP_CLEAR); }

/**
 * Decodes a RELAY frame occupying exactly `len` bytes at `off`.
 * Returns null when the frame is malformed (wrong length, bad op/color/size, n out of range).
 */
function decodeRelay(dv: DataView, off: number, len: number): RelayFrame | null {
  if (len < 3) return null;
  const op = dv.getUint8(off);
  const canvas = dv.getUint8(off + 1);
  const author = dv.getUint8(off + 2);
  switch (op) {
    case OP_BEGIN: {
      if (len !== 9) return null;
      const color = dv.getUint8(off + 3);
      const size = dv.getUint8(off + 4);
      if (color >= NUM_COLORS || size >= NUM_SIZES) return null;
      return {
        op: 1, canvas, author, color, size,
        x: dv.getInt16(off + 5, true), y: dv.getInt16(off + 7, true),
      };
    }
    case OP_POINTS: {
      if (len < 4) return null;
      const n = dv.getUint8(off + 3);
      if (n < 1 || n > MAX_POINTS_PER_FRAME || len !== 4 + 4 * n) return null;
      const points = new Array<number>(n * 2);
      for (let i = 0; i < n; i++) {
        points[i * 2] = dv.getInt16(off + 4 + i * 4, true);
        points[i * 2 + 1] = dv.getInt16(off + 6 + i * 4, true);
      }
      return { op: 2, canvas, author, points };
    }
    case OP_BEGIN2: {
      if (len !== 14) return null;
      const kind = dv.getUint8(off + 3);
      const flags = dv.getUint8(off + 4);
      const width = dv.getUint8(off + 5);
      if (kind >= NUM_KINDS || (flags & ~FLAGS_MASK) !== 0 || width < 1 || width > MAX_WIDTH) return null;
      const rgba: RGBA = [dv.getUint8(off + 6), dv.getUint8(off + 7), dv.getUint8(off + 8), dv.getUint8(off + 9)];
      return {
        op: 6, canvas, author, kind, flags, width, rgba,
        x: dv.getInt16(off + 10, true), y: dv.getInt16(off + 12, true),
      };
    }
    case OP_POINTS2: {
      if (len < 4) return null;
      const n = dv.getUint8(off + 3);
      if (n < 1 || n > MAX_POINTS_PER_FRAME || len !== 4 + 5 * n) return null;
      const points = new Array<number>(n * 2);
      const pressure = new Array<number>(n);
      for (let i = 0; i < n; i++) {
        const o = off + 4 + i * 5;
        points[i * 2] = dv.getInt16(o, true);
        points[i * 2 + 1] = dv.getInt16(o + 2, true);
        pressure[i] = dv.getUint8(o + 4);
      }
      return { op: 7, canvas, author, points, pressure };
    }
    case OP_FILL: {
      if (len !== 12) return null;
      const rgba: RGBA = [dv.getUint8(off + 3), dv.getUint8(off + 4), dv.getUint8(off + 5), dv.getUint8(off + 6)];
      return {
        op: 8, canvas, author, rgba, tol: dv.getUint8(off + 7),
        x: dv.getInt16(off + 8, true), y: dv.getInt16(off + 10, true),
      };
    }
    case OP_END:
    case OP_UNDO:
    case OP_CLEAR:
      if (len !== 3) return null;
      return { op, canvas, author };
    default:
      return null;
  }
}

/**
 * Decodes a server binary message: a RELAY frame or a LOG frame (op 11).
 * Never throws; returns null for anything malformed. Inside a LOG, entries whose embedded
 * frame is invalid are skipped (the framing itself must be intact, otherwise null).
 */
export function decodeServerBinary(
  buf: ArrayBuffer,
): { type: "relay"; frame: RelayFrame } | { type: "log"; log: LogFrame } | null {
  try {
    if (!(buf instanceof ArrayBuffer) || buf.byteLength < 1) return null;
    const dv = new DataView(buf);
    const op = dv.getUint8(0);
    if (op !== OP_LOG) {
      const frame = decodeRelay(dv, 0, buf.byteLength);
      return frame ? { type: "relay", frame } : null;
    }
    if (buf.byteLength < 12) return null;
    const kind = dv.getUint8(1);
    if (kind !== 0 && kind !== 1 && kind !== 2) return null;
    const round = dv.getUint16(2, true);
    const durationMs = dv.getUint32(4, true);
    const count = dv.getUint32(8, true);
    // Each entry needs at least 6 header bytes + 3 frame bytes.
    if (count > (buf.byteLength - 12) / 9) return null;
    const entries: { t: number; frame: RelayFrame }[] = [];
    let off = 12;
    for (let i = 0; i < count; i++) {
      if (off + 6 > buf.byteLength) return null;
      const t = dv.getUint32(off, true);
      const len = dv.getUint16(off + 4, true);
      off += 6;
      if (off + len > buf.byteLength) return null;
      const frame = decodeRelay(dv, off, len);
      if (frame) entries.push({ t, frame });
      off += len;
    }
    if (off !== buf.byteLength) return null;
    return { type: "log", log: { kind, round, durationMs, entries } };
  } catch {
    return null;
  }
}
