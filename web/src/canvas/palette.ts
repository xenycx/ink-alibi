// Palette & brush sizes. Indices are shared with the server.

export const PAPER = "#fbf7ef";

/** 16 entries; index 0 = PAPER (eraser), 1..15 = drawing colours. */
export const PALETTE: readonly string[] = Object.freeze([
  PAPER,
  "#1b1b1f", "#f4f1ea", "#6b6e76", "#e23b2e", "#f28a1d",
  "#f6c935", "#6fbf3f", "#1e8a5a", "#2bb3c0", "#2a62d6",
  "#6b3fc9", "#d84b9a", "#8a5a35", "#f2b8a0", "#0f2a4a",
]);

/** Line width in board units for size index 0..3. */
export const SIZES: readonly number[] = Object.freeze([4, 10, 22, 48]);

export const BOARD_W = 1000;
export const BOARD_H = 750;

/** Index of the eraser in PALETTE. */
export const ERASER = 0;
