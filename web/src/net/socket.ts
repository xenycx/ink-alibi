// GameSocket: connection, hello, reconnect and events.
//
// Lifecycle
//   connect(hello) → status "connecting" → ws open → hello sent → `welcome` → status "open".
//   After a welcome the socket switches its reconnect hello to `resume` (players) or keeps
//   `observe` (admin god view). Any unexpected close afterwards → status "reconnecting", backoff
//   0.5, 1, 2, 4, 5, 5 … s for up to 90 s since the connection was lost, then "closed".
//   An unexpected close of a create/join attempt (no welcome yet) → error "connect_failed",
//   then "closed" (no reconnect). Every attempt that has no `welcome` within CONNECT_TIMEOUT_MS
//   (socket refused, upgrade answered 429, hello never answered) is closed and handled the
//   same way, so the UI never waits on "Connecting…" for ever.
//
// Errors before `welcome` are hello errors:
//   create/join/observe → status "closed".
//   resume with session_expired / room_not_found / banned → session cleared, "closed".
//   resume with rate_limited / server_full → keep reconnecting (transient).
//
// Clock: serverNow() = Date.now() + offset. Every `state` yields a sample `now - Date.now()`,
//   which under-estimates the true offset by the one-way latency of that message. We keep the
//   MAX sample of the last 30 s (= least-delayed message), which is both stable and close to
//   the true offset; older samples expire so a server clock change is followed within 30 s.

import type { AIWordsMsg, ChatMsg, ClientMsg, ErrorCode, LookView, RewardSummary, RoomView, ServerMsg, Settings, TranslationMsg } from "./types";
import { decodeServerBinary, type LogFrame, type RelayFrame } from "./codec";
import { clearSession, loadSession, saveSession } from "./session";

export type SocketStatus = "idle" | "connecting" | "open" | "reconnecting" | "closed";

export type Hello =
  | { action: "create"; name: string; lang?: "en" | "ka"; avatar?: string; profile?: string; settings?: Settings }
  | { action: "join"; code: string; name: string; avatar?: string; profile?: string }
  | { action: "resume"; code: string; token: string }
  | { action: "observe"; code: string };

export interface SocketEvents {
  status: SocketStatus;
  welcome: { you: string; token: string; code: string; slot: number };
  state: { room: RoomView; now: number };
  chat: ChatMsg;
  error: { code: ErrorCode; msg?: string };
  kicked: void;
  bye: { reason: "restart" | "closed" | "replaced" };
  announce: string;
  notice: { key: string; params?: Record<string, string | number> };
  relay: RelayFrame;
  log: LogFrame;
  look: LookView;
  reward: RewardSummary;
  react: { from: string; target: string; sticker: string };
  aiwords: AIWordsMsg;
  translation: TranslationMsg;
}

type Listener<K extends keyof SocketEvents> = (v: SocketEvents[K]) => void;

const BACKOFF_MS = [500, 1000, 2000, 4000, 5000];
const RECONNECT_WINDOW_MS = 90_000;
const PING_EVERY_MS = 20_000;
const SILENCE_LIMIT_MS = 45_000;
const QUEUE_MAX = 20;
const OFFSET_WINDOW_MS = 30_000;
const CONNECT_TIMEOUT_MS = 10_000;

function defaultUrl(): string {
  const proto = location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${location.host}/ws`;
}

export class GameSocket {
  private readonly url: string | undefined;
  private ws: WebSocket | null = null;
  private _status: SocketStatus = "idle";
  private readonly listeners = new Map<keyof SocketEvents, Set<(v: never) => void>>();

  private hello: Hello | null = null;
  /** Name to store with the session (from create/join, or the previously saved session on resume). */
  private name = "";
  private welcomed = false; // welcome received on the CURRENT ws
  private everWelcomed = false;
  private terminal = false; // no more reconnects (kicked, closed, terminal error, user close)

  private queue: ClientMsg[] = [];
  private lostAt = 0;
  private attempt = 0;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private pingTimer: ReturnType<typeof setInterval> | null = null;
  private connectTimer: ReturnType<typeof setTimeout> | null = null;
  private lastMsgAt = 0;

  private offsetSamples: { at: number; offset: number }[] = [];
  private offset = 0;

  constructor(url?: string) {
    this.url = url;
  }

  get status(): SocketStatus {
    return this._status;
  }

  on<K extends keyof SocketEvents>(ev: K, fn: (v: SocketEvents[K]) => void): () => void {
    let set = this.listeners.get(ev);
    if (!set) {
      set = new Set();
      this.listeners.set(ev, set);
    }
    set.add(fn as (v: never) => void);
    return () => {
      set.delete(fn as (v: never) => void);
    };
  }

  private emit<K extends keyof SocketEvents>(ev: K, v: SocketEvents[K]): void {
    const set = this.listeners.get(ev);
    if (!set) return;
    for (const fn of [...set]) {
      try {
        (fn as Listener<K>)(v);
      } catch (err) {
        console.error(`GameSocket listener for "${ev}" threw`, err);
      }
    }
  }

  private setStatus(s: SocketStatus): void {
    if (this._status === s) return;
    this._status = s;
    this.emit("status", s);
  }

  connect(hello: Hello): void {
    this.teardown();
    this.hello = hello;
    this.terminal = false;
    this.everWelcomed = false;
    this.attempt = 0;
    this.lostAt = 0;
    this.queue = [];
    if (hello.action === "create" || hello.action === "join") this.name = hello.name;
    else if (hello.action === "resume") this.name = loadSession()?.name ?? "";
    else this.name = "";
    this.setStatus("connecting");
    this.open();
  }

  send(msg: ClientMsg): void {
    if (this._status === "open" && this.ws && this.ws.readyState === WebSocket.OPEN) {
      this.ws.send(JSON.stringify(msg));
      return;
    }
    if (msg.t === "ping" || msg.t === "hello") return;
    if (this._status === "connecting" || this._status === "reconnecting") {
      this.queue.push(msg);
      if (this.queue.length > QUEUE_MAX) this.queue.shift();
    }
  }

  sendBinary(buf: Uint8Array): void {
    if (this._status !== "open" || !this.ws || this.ws.readyState !== WebSocket.OPEN) return;
    this.ws.send(buf as Uint8Array<ArrayBuffer>);
  }

  leave(): void {
    if (this.ws && this.ws.readyState === WebSocket.OPEN) {
      try {
        this.ws.send(JSON.stringify({ t: "leave" } satisfies ClientMsg));
      } catch {
        /* ignore */
      }
    }
    clearSession();
    this.close();
  }

  close(): void {
    this.terminal = true;
    this.teardown();
    this.queue = [];
    this.setStatus("closed");
  }

  serverNow(): number {
    return Date.now() + this.offset;
  }

  // ---- internals ----

  private open(): void {
    let ws: WebSocket;
    try {
      ws = new WebSocket(this.url ?? defaultUrl());
    } catch {
      this.handleClose();
      return;
    }
    ws.binaryType = "arraybuffer";
    this.ws = ws;
    this.welcomed = false;
    this.lastMsgAt = Date.now();
    this.clearConnectTimer();
    this.connectTimer = setTimeout(() => {
      this.connectTimer = null;
      if (this.ws !== ws || this.welcomed) return;
      // No welcome in time: drop this attempt and take the normal close path.
      ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null;
      try {
        ws.close();
      } catch {
        /* ignore */
      }
      this.handleClose();
    }, CONNECT_TIMEOUT_MS);

    ws.onopen = () => {
      if (this.ws !== ws || !this.hello) return;
      this.lastMsgAt = Date.now();
      ws.send(JSON.stringify({ t: "hello", v: 1, ...this.hello } as ClientMsg));
      this.startHeartbeat();
    };
    ws.onmessage = (e: MessageEvent) => {
      if (this.ws !== ws) return;
      this.lastMsgAt = Date.now();
      if (typeof e.data === "string") this.onText(e.data);
      else if (e.data instanceof ArrayBuffer) this.onBinary(e.data);
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.handleClose();
    };
    ws.onerror = () => {
      /* onclose follows */
    };
  }

  private onBinary(buf: ArrayBuffer): void {
    const m = decodeServerBinary(buf);
    if (!m) return;
    if (m.type === "relay") this.emit("relay", m.frame);
    else this.emit("log", m.log);
  }

  private onText(data: string): void {
    let msg: ServerMsg;
    try {
      msg = JSON.parse(data) as ServerMsg;
    } catch {
      return;
    }
    if (typeof msg !== "object" || msg === null || typeof msg.t !== "string") return;
    switch (msg.t) {
      case "welcome": {
        this.clearConnectTimer();
        this.welcomed = true;
        this.everWelcomed = true;
        this.attempt = 0;
        this.lostAt = 0;
        if (this.hello && this.hello.action !== "observe") {
          saveSession({ code: msg.code, token: msg.token, name: this.name });
          this.hello = { action: "resume", code: msg.code, token: msg.token };
        }
        this.setStatus("open");
        this.emit("welcome", { you: msg.you, token: msg.token, code: msg.code, slot: msg.slot });
        this.flushQueue();
        break;
      }
      case "state":
        this.addOffsetSample(msg.now);
        this.emit("state", { room: msg.room, now: msg.now });
        break;
      case "chat":
        this.emit("chat", msg);
        break;
      case "error":
        this.onError(msg.code, msg.msg);
        break;
      case "kicked":
        this.terminal = true;
        clearSession();
        this.emit("kicked", undefined);
        break;
      case "bye":
        if (msg.reason === "replaced") {
          // this session was resumed on another socket (duplicated tab): stop here, keep the
          // session (the other tab owns it now) and never reconnect, or the tabs fight forever.
          this.terminal = true;
          this.emit("bye", { reason: msg.reason });
          this.teardown();
          this.queue = [];
          this.setStatus("closed");
          break;
        }
        if (msg.reason === "closed") {
          this.terminal = true;
          if (this.hello?.action !== "observe") clearSession();
        }
        // "restart": the close that follows takes the reconnect path.
        this.emit("bye", { reason: msg.reason });
        break;
      case "pong":
        break;
      case "announce":
        this.emit("announce", msg.text);
        break;
      case "notice":
        this.emit("notice", msg.params ? { key: msg.key, params: msg.params } : { key: msg.key });
        break;
      case "look":
        if (msg.look && typeof msg.look === "object") this.emit("look", msg.look);
        break;
      case "reward":
        if (msg.reward && typeof msg.reward === "object") this.emit("reward", msg.reward);
        break;
      case "react":
        this.emit("react", { from: msg.from, target: msg.target, sticker: msg.sticker });
        break;
      case "aiwords":
        if (Array.isArray(msg.words)) this.emit("aiwords", msg);
        break;
      case "translation":
        if (typeof msg.id === "number" && typeof msg.text === "string") this.emit("translation", msg);
        break;
    }
  }

  private onError(code: ErrorCode, text: string | undefined): void {
    const payload = text !== undefined ? { code, msg: text } : { code };
    if (!this.welcomed && this.hello) {
      // Error on hello: the server closes the socket right after.
      if (this.hello.action === "resume") {
        if (code === "rate_limited" || code === "server_full") {
          this.emit("error", payload);
          return; // transient: the following close reconnects with backoff
        }
        clearSession();
      }
      this.terminal = true;
      this.emit("error", payload);
      this.teardown();
      this.setStatus("closed");
      return;
    }
    this.emit("error", payload);
  }

  private handleClose(): void {
    this.stopHeartbeat();
    this.clearConnectTimer();
    if (this.ws) {
      this.ws.onopen = this.ws.onmessage = this.ws.onclose = this.ws.onerror = null;
      this.ws = null;
    }
    this.welcomed = false;
    const canResume =
      !this.terminal &&
      this.hello !== null &&
      (this.everWelcomed || this.hello.action === "resume" || this.hello.action === "observe");
    if (!canResume) {
      this.queue = [];
      // A create/join that closed without a welcome or an error (upgrade refused, network,
      // timeout): say so, or the caller cannot tell a failure from a user close.
      if (!this.terminal && !this.everWelcomed) {
        this.terminal = true;
        this.emit("error", { code: "connect_failed" });
      }
      this.setStatus("closed");
      return;
    }
    const now = Date.now();
    if (this.lostAt === 0) this.lostAt = now;
    if (now - this.lostAt >= RECONNECT_WINDOW_MS) {
      this.terminal = true;
      this.queue = [];
      if (!this.everWelcomed) this.emit("error", { code: "connect_failed" });
      this.setStatus("closed");
      return;
    }
    this.setStatus("reconnecting");
    const delay = BACKOFF_MS[Math.min(this.attempt, BACKOFF_MS.length - 1)] ?? 5000;
    this.attempt++;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (!this.terminal) this.open();
    }, delay);
  }

  private flushQueue(): void {
    const q = this.queue;
    this.queue = [];
    for (const m of q) this.send(m);
  }

  private startHeartbeat(): void {
    this.stopHeartbeat();
    let lastPing = Date.now();
    this.pingTimer = setInterval(() => {
      const ws = this.ws;
      if (!ws) return;
      const now = Date.now();
      if (now - this.lastMsgAt > SILENCE_LIMIT_MS) {
        // Dead connection: force the reconnect path.
        ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null;
        try {
          ws.close();
        } catch {
          /* ignore */
        }
        this.handleClose();
        return;
      }
      if (now - lastPing >= PING_EVERY_MS && ws.readyState === WebSocket.OPEN) {
        lastPing = now;
        ws.send(JSON.stringify({ t: "ping" } satisfies ClientMsg));
      }
    }, 5000);
  }

  private clearConnectTimer(): void {
    if (this.connectTimer !== null) {
      clearTimeout(this.connectTimer);
      this.connectTimer = null;
    }
  }

  private stopHeartbeat(): void {
    if (this.pingTimer !== null) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
  }

  private teardown(): void {
    this.stopHeartbeat();
    this.clearConnectTimer();
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    const ws = this.ws;
    this.ws = null;
    this.welcomed = false;
    if (ws) {
      ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null;
      try {
        ws.close(1000);
      } catch {
        /* ignore */
      }
    }
  }

  private addOffsetSample(serverNow: number): void {
    if (typeof serverNow !== "number" || !Number.isFinite(serverNow)) return;
    const at = Date.now();
    this.offsetSamples.push({ at, offset: serverNow - at });
    this.offsetSamples = this.offsetSamples.filter((s) => at - s.at <= OFFSET_WINDOW_MS);
    let best = -Infinity;
    for (const s of this.offsetSamples) if (s.offset > best) best = s.offset;
    this.offset = best;
  }
}
