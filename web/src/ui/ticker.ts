// One shared 4 Hz ticker for every countdown on screen.
const subs = new Set<() => void>();
let handle: ReturnType<typeof setInterval> | undefined;

export function onTick(fn: () => void): () => void {
  subs.add(fn);
  if (!handle) handle = setInterval(() => subs.forEach((f) => f()), 250);
  fn();
  return () => {
    subs.delete(fn);
    if (subs.size === 0 && handle) {
      clearInterval(handle);
      handle = undefined;
    }
  };
}
