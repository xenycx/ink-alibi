// Binary stroke codec. All multi-byte values are little-endian.

export interface RelayFrame {
  op: 1 | 2 | 3 | 4 | 5;
  canvas: number;
  author: number;
  color?: number;
  size?: number;
  x?: number;
  y?: number;
  points?: number[]; // flat x,y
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
export const OP_LOG = 11;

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
