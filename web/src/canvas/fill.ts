// Paint-bucket flood fill over an RGBA pixel buffer (board resolution).
//
// Pixels are compared premultiplied (so fully transparent paper matches regardless of its RGB)
// against the seed pixel, within `tol` (0..255, max channel difference). The region is then
// grown by DILATE px so anti-aliased outline edges do not leave a light halo.

const DILATE = 1;

/** Returns a mask (1 = fill) or null when the seed is off the board. */
export function floodFill(
  data: Uint8ClampedArray,
  w: number,
  h: number,
  sx: number,
  sy: number,
  tol: number,
): Uint8Array | null {
  if (sx < 0 || sy < 0 || sx >= w || sy >= h) return null;
  const pm = (o: number, c: number): number => ((data[o + c] ?? 0) * (data[o + 3] ?? 0)) / 255;
  const so = (sy * w + sx) * 4;
  const sr = pm(so, 0);
  const sg = pm(so, 1);
  const sb = pm(so, 2);
  const sa = data[so + 3] ?? 0;
  const t = Math.max(0, Math.min(255, tol));
  const match = (i: number): boolean => {
    const o = i * 4;
    return (
      Math.abs((data[o + 3] ?? 0) - sa) <= t &&
      Math.abs(pm(o, 0) - sr) <= t &&
      Math.abs(pm(o, 1) - sg) <= t &&
      Math.abs(pm(o, 2) - sb) <= t
    );
  };

  const mask = new Uint8Array(w * h);
  const stack: number[] = [sx, sy];
  while (stack.length > 0) {
    const y = stack.pop() ?? 0;
    let x = stack.pop() ?? 0;
    let i = y * w + x;
    // Walk left to the start of the run.
    while (x > 0 && !mask[i - 1] && match(i - 1)) {
      x--;
      i--;
    }
    let up = false;
    let down = false;
    for (; x < w && !mask[i] && match(i); x++, i++) {
      mask[i] = 1;
      if (y > 0) {
        const u = i - w;
        const m = !mask[u] && match(u);
        if (m && !up) stack.push(x, y - 1);
        up = m;
      }
      if (y < h - 1) {
        const d = i + w;
        const m = !mask[d] && match(d);
        if (m && !down) stack.push(x, y + 1);
        down = m;
      }
    }
  }

  for (let pass = 0; pass < DILATE; pass++) {
    const src = mask.slice();
    for (let y = 0; y < h; y++) {
      for (let x = 0; x < w; x++) {
        const i = y * w + x;
        if (src[i]) continue;
        if (
          (x > 0 && src[i - 1]) || (x < w - 1 && src[i + 1]) ||
          (y > 0 && src[i - w]) || (y < h - 1 && src[i + w])
        ) mask[i] = 1;
      }
    }
  }
  return mask;
}
