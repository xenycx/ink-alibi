// Live god view: an observer GameSocket for one room rendering every canvas in a grid.

import type { LogFrame } from "../../net/codec";
import { GameSocket, type SocketStatus } from "../../net/socket";
import type { PlayerView, RoomView } from "../../net/types";
import { CanvasModel } from "../../canvas/model";
import { CanvasView } from "../../canvas/view";
import { h, setText } from "../dom";
import { avatarEl, setAvatarSeed, setAvatarStyle } from "../../avatars";

interface Tile {
  el: HTMLElement;
  view: CanvasView;
  name: HTMLElement;
  meta: HTMLElement;
  av: HTMLElement;
}

export interface LiveWallHooks {
  onState(room: RoomView, serverNow: () => number): void;
  onStatus(s: SocketStatus): void;
  onReplay(log: LogFrame): void;
  onGone(reason: string): void;
}

const SHARED = 255;

export class LiveWall {
  readonly el: HTMLElement;
  readonly socket = new GameSocket();
  private readonly model = new CanvasModel();
  private readonly grid: HTMLElement;
  private readonly empty: HTMLElement;
  private readonly tiles = new Map<number, Tile>();
  private room: RoomView | null = null;
  private lastRound = -1;
  private lastPhase = "";
  private readonly off: (() => void)[] = [];

  private readonly hooks: LiveWallHooks;

  constructor(code: string, hooks: LiveWallHooks) {
    this.hooks = hooks;
    this.grid = h("div", { class: "wall__grid", role: "list" });
    this.empty = h("p", { class: "empty" }, "Connecting to the room…");
    const sizes: [string, string][] = [["s", "Small"], ["m", "Medium"], ["l", "Large"]];
    const sizeCtl = h("div", { class: "seg", role: "radiogroup", "aria-label": "Tile size" },
      sizes.map(([v, label]) => {
        const id = `tile-${v}`;
        const input = h("input", { type: "radio", name: "tile-size", id, value: v, checked: v === "m" });
        input.addEventListener("change", () => (this.grid.dataset["size"] = v));
        return [input, h("label", { for: id }, label)];
      }));
    this.grid.dataset["size"] = "m";
    this.el = h("div", { class: "wall" },
      h("div", { class: "wall__bar" }, h("h2", null, "Live canvases"), sizeCtl),
      this.empty, this.grid);

    const s = this.socket;
    this.off.push(
      s.on("status", (st) => this.hooks.onStatus(st)),
      s.on("state", ({ room }) => this.onState(room)),
      s.on("relay", (f) => this.model.apply(f)),
      s.on("look", (look) => setAvatarStyle(look.avatarStyle)),
      s.on("log", (log) => {
        if (log.kind === 0) {
          this.model.reset();
          for (const e of log.entries) this.model.apply(e.frame);
          this.syncTiles();
        } else {
          this.hooks.onReplay(log);
        }
      }),
      s.on("bye", ({ reason }) => {
        if (reason === "closed") this.hooks.onGone("The room was closed.");
      }),
      s.on("error", ({ code: c }) => {
        if (c === "room_not_found") this.hooks.onGone("The room no longer exists.");
        else if (c === "not_admin") this.hooks.onGone("The live view needs a valid admin session. Sign in again.");
      }),
    );
    s.connect({ action: "observe", code });
  }

  requestReplay(round: number): void {
    this.socket.send({ t: "replay", round });
  }

  destroy(): void {
    for (const f of this.off) f();
    this.socket.close();
    for (const t of this.tiles.values()) t.view.destroy();
    this.tiles.clear();
  }

  private onState(room: RoomView): void {
    const newRound = room.round !== this.lastRound;
    const toLobby = room.phase === "lobby" && this.lastPhase !== "lobby" && this.lastPhase !== "";
    if ((newRound && this.lastRound !== -1) || toLobby) this.model.reset();
    this.lastRound = room.round;
    this.lastPhase = room.phase;
    this.room = room;
    this.syncTiles();
    this.hooks.onState(room, () => this.socket.serverNow());
  }

  private wantedSlots(room: RoomView): number[] {
    if (room.settings.mode === "onecanvas" && room.phase !== "lobby") return [SHARED];
    const slots = room.players.filter((p) => !p.spectator).map((p) => p.slot);
    // Canvases of players who left mid-round still hold drawings.
    for (const [slot, b] of this.model.boards()) {
      if (slot !== SHARED && b.strokes.length > 0 && !slots.includes(slot)) slots.push(slot);
    }
    return slots.sort((a, b) => a - b);
  }

  private syncTiles(): void {
    const room = this.room;
    if (!room) return;
    const wanted = this.wantedSlots(room);
    for (const [slot, t] of this.tiles) {
      if (!wanted.includes(slot)) {
        t.view.destroy();
        t.el.remove();
        this.tiles.delete(slot);
      }
    }
    const bySlot = new Map<number, PlayerView>(room.players.map((p) => [p.slot, p]));
    let prev: Element | null = null;
    for (const slot of wanted) {
      let t = this.tiles.get(slot);
      if (!t) {
        const canvas = h("canvas", { class: "tile__canvas", "aria-hidden": "true" });
        const name = h("span", { class: "tile__name" });
        const meta = h("span", { class: "tile__meta" });
        const av = avatarEl(`slot-${slot}`, "xs");
        const el = h("figure", { class: slot === SHARED ? "tile tile--shared" : "tile", role: "listitem" },
          h("div", { class: "tile__paper" }, canvas), h("figcaption", { class: "tile__cap" }, av, name, meta));
        t = { el, view: new CanvasView(canvas, this.model.board(slot)), name, meta, av };
        this.tiles.set(slot, t);
      }
      // keep DOM order = slot order
      const anchor: ChildNode | null = prev ? prev.nextSibling : this.grid.firstChild;
      if (anchor !== t.el) this.grid.insertBefore(t.el, anchor);
      prev = t.el;
      this.label(t, slot, bySlot.get(slot), room);
    }
    this.grid.classList.toggle("wall__grid--shared", wanted.length === 1 && wanted[0] === SHARED);
    this.empty.hidden = wanted.length > 0;
    setText(this.empty, "Nobody is in this room yet.");
  }

  private label(t: Tile, slot: number, p: PlayerView | undefined, room: RoomView): void {
    const meta: HTMLElement[] = [];
    t.av.hidden = !p;
    if (p) {
      setAvatarSeed(t.av, p.avatar || p.id);
      t.av.dataset["pid"] = p.id;
      t.av.classList.toggle("is-dead", room.phase !== "lobby" && !p.alive);
    }
    if (slot === SHARED) {
      setText(t.name, "Shared canvas");
      const turn = room.turn ? room.players.find((x) => x.id === room.turn?.id) : undefined;
      if (turn) meta.push(h("span", { class: "tag tag--accent" }, `Drawing: ${turn.name} (${(room.turn?.index ?? 0) + 1}/${room.turn?.total ?? 0})`));
      t.el.removeAttribute("data-out");
    } else if (!p) {
      setText(t.name, `Slot ${slot}`);
      meta.push(h("span", { class: "tag" }, "Left"));
      t.el.dataset["out"] = "true";
    } else {
      setText(t.name, p.name);
      if (p.role) meta.push(h("span", { class: `tag tag--${p.role}` }, p.role === "impostor" ? "Impostor" : "Crew"));
      if (room.phase !== "lobby" && !p.alive) meta.push(h("span", { class: "tag tag--muted" }, "Out"));
      if (!p.connected) meta.push(h("span", { class: "tag tag--warn" }, "Away"));
      if (p.id === room.hostId) meta.push(h("span", { class: "tag tag--host" }, "Host"));
      if (room.phase !== "lobby" && !p.alive) t.el.dataset["out"] = "true";
      else t.el.removeAttribute("data-out");
    }
    t.el.setAttribute("aria-label", t.name.textContent ?? "");
    t.meta.replaceChildren(...meta);
  }
}
