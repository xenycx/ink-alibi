// Sound engine: one WebAudio context, a "builtin" pack of bundled files (./sfx, from the
// "400 Sounds Pack", see ./sfx/CREDITS.md) and admin-uploaded custom packs. Files are fetched +
// decoded lazily and cached per pack version; a custom pack falls back to the builtin file per
// event, and a file that fails to load falls back to a small synthesised sound. Local mute/volume persist in localStorage "inkalibi.sound".
//
// Contract (the game UI codes against this):
//   sound.play(ev) · sound.setLook(look.sounds) · sound.muted / setMuted · sound.volume / setVolume
//   sound.unlock() (call from a user gesture) · sound.onChange(fn) → unsubscribe
// Nothing here ever throws; without WebAudio every call is a no-op.
import type { LookView, SoundEvent } from "../net/types";
import sfxChat from "./sfx/chat.mp3";
import sfxClick from "./sfx/click.mp3";
import sfxDrawEnd from "./sfx/drawEnd.mp3";
import sfxEliminated from "./sfx/eliminated.mp3";
import sfxJoin from "./sfx/join.mp3";
import sfxLeave from "./sfx/leave.mp3";
import sfxLose from "./sfx/lose.mp3";
import sfxNight from "./sfx/night.mp3";
import sfxReveal from "./sfx/reveal.mp3";
import sfxStart from "./sfx/start.mp3";
import sfxTick from "./sfx/tick.mp3";
import sfxTurn from "./sfx/turn.mp3";
import sfxVote from "./sfx/vote.mp3";
import sfxWin from "./sfx/win.mp3";

/** Builtin pack: bundled files (hashed /assets/ URLs), one per event. */
const BUILTIN_FILES: Record<SoundEvent, string> = {
  chat: sfxChat, click: sfxClick, drawEnd: sfxDrawEnd, eliminated: sfxEliminated,
  join: sfxJoin, leave: sfxLeave, lose: sfxLose, night: sfxNight, reveal: sfxReveal,
  start: sfxStart, tick: sfxTick, turn: sfxTurn, vote: sfxVote, win: sfxWin,
};

type SoundsLook = LookView["sounds"];

const STORE_KEY = "inkalibi.sound";
const DEFAULT_VOLUME = 0.6;
/** Minimum gap between two plays of the same event, ms. */
const THROTTLE_MS: Record<SoundEvent, number> = {
  tick: 600, chat: 400, click: 60, join: 250, leave: 250, vote: 150, turn: 300,
  start: 500, reveal: 500, drawEnd: 500, eliminated: 500, night: 500, win: 1500, lose: 1500,
};
/** Played even while the tab is hidden. */
const PLAY_HIDDEN: ReadonlySet<SoundEvent> = new Set<SoundEvent>(["win", "lose"]);
/** How long a first play may wait for a custom file to load before it is skipped. */
const LOAD_GRACE_MS = 400;

// ---- persisted preferences ----
let muted = false;
let volume = DEFAULT_VOLUME;
try {
  const raw = localStorage.getItem(STORE_KEY);
  if (raw) {
    const v = JSON.parse(raw) as { muted?: unknown; volume?: unknown };
    if (typeof v.muted === "boolean") muted = v.muted;
    if (typeof v.volume === "number" && Number.isFinite(v.volume)) volume = clamp01(v.volume);
  }
} catch {
  /* storage unavailable or corrupt: defaults */
}

function clamp01(n: number): number {
  return Math.min(1, Math.max(0, n));
}

function persist(): void {
  try {
    localStorage.setItem(STORE_KEY, JSON.stringify({ muted, volume }));
  } catch {
    /* ignore */
  }
}

// ---- listeners ----
const listeners = new Set<() => void>();
function emit(): void {
  for (const fn of [...listeners]) {
    try {
      fn();
    } catch {
      /* a listener's error is not ours */
    }
  }
}

// ---- audio graph ----
type ACtor = new () => AudioContext;
const AudioCtor: ACtor | null = (() => {
  try {
    if (typeof window === "undefined") return null;
    const w = window as unknown as { AudioContext?: ACtor; webkitAudioContext?: ACtor };
    return w.AudioContext ?? w.webkitAudioContext ?? null;
  } catch {
    return null;
  }
})();

let ctx: AudioContext | null = null;
let master: GainNode | null = null;
let noiseBuf: AudioBuffer | null = null;

function masterLevel(): number {
  return muted ? 0 : volume;
}

function applyGain(): void {
  if (!ctx || !master) return;
  try {
    master.gain.setTargetAtTime(masterLevel(), ctx.currentTime, 0.02);
  } catch {
    /* ignore */
  }
}

function ensureContext(): AudioContext | null {
  if (ctx || !AudioCtor) return ctx;
  try {
    const c = new AudioCtor();
    const g = c.createGain();
    g.gain.value = masterLevel();
    // A gentle limiter so overlapping sounds never clip.
    const comp = c.createDynamicsCompressor();
    comp.threshold.value = -14;
    comp.knee.value = 12;
    comp.ratio.value = 4;
    comp.attack.value = 0.003;
    comp.release.value = 0.2;
    g.connect(comp);
    comp.connect(c.destination);
    ctx = c;
    master = g;
    prefetch();
  } catch {
    ctx = null;
    master = null;
  }
  return ctx;
}

function noise(c: AudioContext): AudioBuffer {
  if (!noiseBuf || noiseBuf.sampleRate !== c.sampleRate) {
    const len = Math.floor(c.sampleRate * 1);
    noiseBuf = c.createBuffer(1, len, c.sampleRate);
    const d = noiseBuf.getChannelData(0);
    let seed = 0x2f6b1d;
    for (let i = 0; i < len; i++) {
      // xorshift: deterministic, no Math.random needed
      seed ^= seed << 13;
      seed ^= seed >>> 17;
      seed ^= seed << 5;
      d[i] = ((seed >>> 0) / 0xffffffff) * 2 - 1;
    }
  }
  return noiseBuf;
}

// ---- synthesis helpers ----
interface ToneOpts {
  type?: OscillatorType;
  gain?: number;       // peak gain
  attack?: number;     // s
  glide?: number;      // target frequency at the end
  detune?: number;     // cents
  lowpass?: number;    // Hz
}

function tone(c: AudioContext, out: AudioNode, freq: number, at: number, dur: number, o: ToneOpts = {}): void {
  const osc = c.createOscillator();
  osc.type = o.type ?? "sine";
  osc.frequency.setValueAtTime(freq, at);
  if (o.glide) osc.frequency.exponentialRampToValueAtTime(o.glide, at + dur);
  if (o.detune) osc.detune.value = o.detune;
  const g = c.createGain();
  const peak = o.gain ?? 0.2;
  const attack = Math.min(o.attack ?? 0.008, dur / 2);
  g.gain.setValueAtTime(0.0001, at);
  g.gain.linearRampToValueAtTime(peak, at + attack);
  g.gain.exponentialRampToValueAtTime(0.0001, at + dur);
  let node: AudioNode = osc;
  if (o.lowpass) {
    const f = c.createBiquadFilter();
    f.type = "lowpass";
    f.frequency.value = o.lowpass;
    osc.connect(f);
    node = f;
  }
  node.connect(g);
  g.connect(out);
  osc.start(at);
  osc.stop(at + dur + 0.05);
}

function hiss(c: AudioContext, out: AudioNode, at: number, dur: number, o: { gain?: number; from?: number; to?: number; q?: number } = {}): void {
  const src = c.createBufferSource();
  src.buffer = noise(c);
  const f = c.createBiquadFilter();
  f.type = "bandpass";
  f.Q.value = o.q ?? 1.2;
  f.frequency.setValueAtTime(o.from ?? 2000, at);
  if (o.to) f.frequency.exponentialRampToValueAtTime(o.to, at + dur);
  const g = c.createGain();
  g.gain.setValueAtTime(0.0001, at);
  g.gain.linearRampToValueAtTime(o.gain ?? 0.08, at + Math.min(0.02, dur / 3));
  g.gain.exponentialRampToValueAtTime(0.0001, at + dur);
  src.connect(f);
  f.connect(g);
  g.connect(out);
  src.start(at, Math.random() * 0.5);
  src.stop(at + dur + 0.05);
}

// Note frequencies (equal temperament, A4 = 440).
const N = {
  C4: 261.63, D4: 293.66, Eb4: 311.13, F4: 349.23, G4: 392.0, A4: 440.0, Bb4: 466.16,
  C5: 523.25, D5: 587.33, E5: 659.25, G5: 783.99, A5: 880.0, C6: 1046.5, E6: 1318.5,
} as const;

/** Fallback when a file cannot be fetched or decoded: short synthesised sounds for every event. */
const SYNTH: Record<SoundEvent, (c: AudioContext, out: AudioNode, t: number) => void> = {
  click: (c, o, t) => {
    tone(c, o, 1400, t, 0.035, { gain: 0.08, glide: 900 });
  },
  tick: (c, o, t) => {
    tone(c, o, 2100, t, 0.03, { gain: 0.035 });
  },
  join: (c, o, t) => {
    tone(c, o, N.C5, t, 0.12, { type: "triangle", gain: 0.16 });
    tone(c, o, N.G5, t + 0.08, 0.18, { type: "triangle", gain: 0.14 });
  },
  leave: (c, o, t) => {
    tone(c, o, N.G5, t, 0.12, { type: "triangle", gain: 0.13 });
    tone(c, o, N.C5, t + 0.08, 0.2, { type: "triangle", gain: 0.12 });
  },
  start: (c, o, t) => {
    [N.C5, N.E5, N.G5, N.C6].forEach((f, i) => tone(c, o, f, t + i * 0.075, 0.22, { type: "triangle", gain: 0.14 }));
    hiss(c, o, t, 0.25, { gain: 0.03, from: 3000, to: 6000 });
  },
  reveal: (c, o, t) => {
    hiss(c, o, t, 0.45, { gain: 0.06, from: 500, to: 4000, q: 0.8 });
    tone(c, o, N.A5, t + 0.25, 0.7, { gain: 0.1 });
    tone(c, o, N.E6, t + 0.25, 0.5, { gain: 0.04 });
  },
  drawEnd: (c, o, t) => {
    hiss(c, o, t, 0.12, { gain: 0.05, from: 2500, to: 1200, q: 2 });
    tone(c, o, N.E5, t + 0.06, 0.12, { type: "triangle", gain: 0.13 });
    tone(c, o, N.C5, t + 0.16, 0.25, { type: "triangle", gain: 0.13 });
  },
  vote: (c, o, t) => {
    tone(c, o, 420, t, 0.09, { gain: 0.16, glide: 760 });
    hiss(c, o, t, 0.05, { gain: 0.025, from: 1800 });
  },
  eliminated: (c, o, t) => {
    tone(c, o, N.A4, t, 0.55, { type: "triangle", gain: 0.14, glide: 110, lowpass: 1800 });
    tone(c, o, 90, t + 0.02, 0.35, { gain: 0.18, glide: 55 });
    hiss(c, o, t, 0.3, { gain: 0.03, from: 800, to: 200 });
  },
  night: (c, o, t) => {
    tone(c, o, 220, t, 1.0, { gain: 0.09, attack: 0.25, lowpass: 900 });
    tone(c, o, 220, t, 1.0, { gain: 0.07, attack: 0.3, detune: 22, lowpass: 900 });
    tone(c, o, 330, t + 0.15, 0.85, { type: "triangle", gain: 0.04, attack: 0.3, lowpass: 1200 });
  },
  turn: (c, o, t) => {
    tone(c, o, N.C6, t, 0.45, { gain: 0.12 });
    tone(c, o, N.C6 * 2, t, 0.2, { gain: 0.025 });
  },
  chat: (c, o, t) => {
    tone(c, o, 880, t, 0.07, { gain: 0.07, glide: 1250 });
  },
  win: (c, o, t) => {
    [N.C5, N.E5, N.G5].forEach((f, i) => tone(c, o, f, t + i * 0.11, 0.2, { type: "triangle", gain: 0.15 }));
    const end = t + 0.34;
    [N.C5, N.E5, N.G5, N.C6].forEach((f) => tone(c, o, f, end, 0.9, { type: "triangle", gain: 0.08, attack: 0.02 }));
    hiss(c, o, end, 0.5, { gain: 0.025, from: 5000, to: 8000 });
  },
  lose: (c, o, t) => {
    [N.G4, N.F4, N.Eb4].forEach((f, i) => tone(c, o, f, t + i * 0.18, 0.26, { type: "triangle", gain: 0.13, lowpass: 2200 }));
    tone(c, o, N.C4, t + 0.56, 0.8, { type: "triangle", gain: 0.12, lowpass: 1500, glide: N.C4 * 0.97 });
  },
};

// ---- custom packs ----
let look: SoundsLook = { pack: "builtin", version: 0, files: {} };
/** Decoded buffers of the current pack+version: url → promise (null = failed → builtin). */
let buffers = new Map<string, Promise<AudioBuffer | null>>();
const settled = new Map<string, AudioBuffer | null>();

function fileFor(ev: SoundEvent): string {
  const url = look.pack === "builtin" ? undefined : look.files[ev];
  return typeof url === "string" && url.startsWith("/sounds/") ? url : BUILTIN_FILES[ev];
}

function load(url: string): Promise<AudioBuffer | null> {
  let p = buffers.get(url);
  if (p) return p;
  const c = ctx;
  if (!c) return Promise.resolve(null);
  const mine = buffers;
  p = fetch(url, { credentials: "same-origin" })
    .then((r) => (r.ok ? r.arrayBuffer() : Promise.reject(new Error(String(r.status)))))
    .then((b) => c.decodeAudioData(b))
    .then(
      (buf) => buf,
      () => null,
    )
    .then((buf) => {
      if (mine === buffers) settled.set(url, buf);
      return buf;
    });
  buffers.set(url, p);
  return p;
}

/** Warm the cache for the active pack (only once a context exists). */
function prefetch(): void {
  if (!ctx) return;
  for (const ev of Object.keys(BUILTIN_FILES) as SoundEvent[]) void load(fileFor(ev));
}

function playBuffer(c: AudioContext, buf: AudioBuffer): void {
  if (!master) return;
  const src = c.createBufferSource();
  src.buffer = buf;
  src.connect(master);
  src.start();
}

function synth(c: AudioContext, ev: SoundEvent): void {
  if (!master) return;
  SYNTH[ev](c, master, c.currentTime + 0.01);
}

// ---- public API ----
const last = new Map<SoundEvent, number>();

function play(ev: SoundEvent): void {
  try {
    if (muted || volume <= 0 || !(ev in SYNTH)) return;
    if (typeof document !== "undefined" && document.hidden && !PLAY_HIDDEN.has(ev)) return;
    const c = ctx;
    if (!c) return; // no gesture yet: browsers would refuse to play anyway
    const now = performance.now();
    if (now - (last.get(ev) ?? -Infinity) < THROTTLE_MS[ev]) return;
    last.set(ev, now);
    if (c.state === "suspended") void c.resume().catch(() => undefined);

    const url = fileFor(ev);
    if (settled.has(url)) {
      const buf = settled.get(url);
      return buf ? playBuffer(c, buf) : synth(c, ev);
    }
    // First use of this file: play it if it arrives quickly, else skip this one;
    // a failed load falls back to the synthesised sound.
    const asked = performance.now();
    void load(url).then((buf) => {
      try {
        if (muted || !ctx) return;
        if (!buf) return synth(ctx, ev);
        if (performance.now() - asked <= LOAD_GRACE_MS) playBuffer(ctx, buf);
      } catch {
        /* never throw */
      }
    });
  } catch {
    /* never throw */
  }
}

function setLook(next: SoundsLook): void {
  try {
    if (!next || typeof next !== "object") return;
    const pack = typeof next.pack === "string" && next.pack ? next.pack : "builtin";
    const version = typeof next.version === "number" ? next.version : 0;
    const files: SoundsLook["files"] = {};
    if (next.files && typeof next.files === "object") {
      for (const [k, v] of Object.entries(next.files)) {
        if (typeof v === "string" && v.startsWith("/sounds/")) files[k as SoundEvent] = v;
      }
    }
    const changed = pack !== look.pack || version !== look.version;
    look = { pack, version, files };
    if (changed) {
      buffers = new Map();
      settled.clear();
      prefetch();
    }
  } catch {
    /* never throw */
  }
}

function unlock(): void {
  try {
    const c = ensureContext();
    if (c && c.state === "suspended") void c.resume().catch(() => undefined);
  } catch {
    /* never throw */
  }
}

function setMuted(m: boolean): void {
  try {
    if (muted === !!m) return;
    muted = !!m;
    persist();
    applyGain();
    emit();
  } catch {
    /* never throw */
  }
}

function setVolume(v: number): void {
  try {
    if (typeof v !== "number" || !Number.isFinite(v)) return;
    const nv = clamp01(v);
    if (nv === volume) return;
    volume = nv;
    persist();
    applyGain();
    emit();
  } catch {
    /* never throw */
  }
}

function onChange(fn: () => void): () => void {
  listeners.add(fn);
  return () => {
    listeners.delete(fn);
  };
}

export const sound: {
  play(ev: SoundEvent): void;
  setLook(look: LookView["sounds"]): void;
  readonly muted: boolean;
  setMuted(m: boolean): void;
  readonly volume: number;
  setVolume(v: number): void;
  unlock(): void;
  onChange(fn: () => void): () => void;
} = {
  play,
  setLook,
  get muted() {
    return muted;
  },
  setMuted,
  get volume() {
    return volume;
  },
  setVolume,
  unlock,
  onChange,
};

// Unlock on the first user gesture even if the UI forgets to (browsers only let an
// AudioContext start from one). Listeners remove themselves after the first gesture.
try {
  if (typeof window !== "undefined" && AudioCtor) {
    const first = (): void => {
      unlock();
      if (ctx) {
        window.removeEventListener("pointerdown", first, true);
        window.removeEventListener("keydown", first, true);
      }
    };
    window.addEventListener("pointerdown", first, true);
    window.addEventListener("keydown", first, true);
  }
} catch {
  /* never throw */
}
