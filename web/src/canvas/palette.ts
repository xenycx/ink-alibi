// Palette & brush sizes. Indices are shared with the server.

export const PAPER = "#fbf7ef";

/** The 16 base colours; index 0 = eraser (it reveals the paper), 1..15 = drawing colours. */
const BASE: readonly string[] = [
  PAPER,
  "#1b1b1f", "#f4f1ea", "#6b6e76", "#e23b2e", "#f28a1d",
  "#f6c935", "#6fbf3f", "#1e8a5a", "#2bb3c0", "#2a62d6",
  "#6b3fc9", "#d84b9a", "#8a5a35", "#f2b8a0", "#0f2a4a",
];

/** Cosmetic palette blocks (economy items "palette.*", block 1..8): 8 colours each, drawn at
 *  indices 16 + 8·(block−1) … The server only knows block numbers; the colours live here. */
export const BASE_COLORS = 16;
export const BLOCK_SIZE = 8;
export const PALETTE_BLOCKS: Readonly<Record<number, readonly string[]>> = Object.freeze({
  1: ["#ff2a6d", "#ff8c00", "#f9f871", "#05ffa1", "#01cdfe", "#7b61ff", "#ff71ce", "#1a1a2e"], // neon
  2: ["#ffd1dc", "#ffe5b4", "#fdfd96", "#c1f0c1", "#aec6cf", "#cdb4db", "#f7cac9", "#8e7f99"], // pastel
  3: ["#0f380f", "#306230", "#8bac0f", "#9bbc0f", "#4a5d23", "#c4cfa1", "#6b8c42", "#1d2b14"], // gameboy
  4: ["#0b3d2e", "#3a5f0b", "#c19a6b", "#8b4513", "#4682b4", "#f4e4bc", "#b22222", "#2f2f2f"], // oil
  5: ["#2d1b4e", "#6b2d5c", "#b23a48", "#f26a4f", "#f9a65a", "#fcd581", "#ffefd5", "#43215b"], // sunset
  6: ["#d4af37", "#b8860b", "#fff1b8", "#8a6e2f", "#e6c068", "#5c4317", "#f5deb3", "#2b1d0e"], // gilded
});
export const NUM_BLOCKS = 8;

/** Every colour index the wire allows (16 base + 8 blocks × 8). */
export const PALETTE: readonly string[] = Object.freeze(
  Array.from({ length: BASE_COLORS + NUM_BLOCKS * BLOCK_SIZE }, (_, i) => {
    if (i < BASE_COLORS) return BASE[i] ?? "#000";
    const b = Math.floor((i - BASE_COLORS) / BLOCK_SIZE) + 1;
    return PALETTE_BLOCKS[b]?.[(i - BASE_COLORS) % BLOCK_SIZE] ?? "#1b1b1f";
  }),
);

/** Colour indices of palette block b. */
export function blockIndices(b: number): number[] {
  if (!PALETTE_BLOCKS[b]) return [];
  return Array.from({ length: BLOCK_SIZE }, (_, i) => BASE_COLORS + (b - 1) * BLOCK_SIZE + i);
}

/** Line width in board units for size index 0..3. */
export const SIZES: readonly number[] = Object.freeze([4, 10, 22, 48]);

export const BOARD_W = 1000;
export const BOARD_H = 750;

/** Index of the eraser in PALETTE. */
export const ERASER = 0;
