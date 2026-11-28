// Keep the screen awake during a game where supported. Failures are ignored.
let sentinel: WakeLockSentinel | null = null;
let wanted = false;

async function acquire(): Promise<void> {
  if (!wanted || sentinel || !("wakeLock" in navigator) || document.visibilityState !== "visible") return;
  try {
    sentinel = await navigator.wakeLock.request("screen");
    sentinel.addEventListener("release", () => {
      sentinel = null;
    });
  } catch {
    sentinel = null;
  }
}

document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") void acquire();
});

export function setWakeLock(on: boolean): void {
  wanted = on;
  if (on) void acquire();
  else if (sentinel) {
    const s = sentinel;
    sentinel = null;
    s.release().catch(() => undefined);
  }
}
