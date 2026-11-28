// Shared context handed to every screen. Built by App; screens never touch the socket directly
// except through these helpers.
import { GUESS_SEC, type AIWordsMsg, type ClientMsg, type ErrorCode, type PlayerView, type RewardSummary, type RoomView, type TranslationMsg } from "../net/types";
import type { CanvasModel } from "../canvas/model";
import type { LogFrame } from "../net/codec";

export interface Ctx {
  /** Latest room view (always set while a room screen is alive). */
  room(): RoomView;
  /** Server-synchronised clock in epoch ms. */
  now(): number;
  send(msg: ClientMsg): void;
  sendBinary(buf: Uint8Array): void;
  /** Live canvases of the current round. */
  model: CanvasModel;
  /**
   * Increments whenever the CanvasModel is reset (new round, LOG snapshot). Views holding a
   * BoardModel reference must re-attach (and DrawInput must be recreated) when it changes.
   */
  epoch(): number;
  /** Current player, falling back to the last known view of one who has since left the room. */
  player(id: string | undefined): PlayerView | undefined;
  /** Last known view of a player id seen in this room (also those who left). */
  knownPlayer(id: string): PlayerView | undefined;
  playerBySlot(slot: number): PlayerView | undefined;
  toast(text: string, kind?: "info" | "error" | "ok"): void;
  /** Polite screen-reader announcement. */
  say(text: string): void;
  /** Subscribe to replay LOG frames (kind 1). */
  onReplay(fn: (log: LogFrame) => void): () => void;
  /** Economy rewards received for the current match (gameover), oldest first. */
  rewards(): readonly RewardSummary[];
  /** Subscribe to new rewards. */
  onReward(fn: (r: RewardSummary) => void): () => void;
  /** Subscribe to sticker reactions. */
  onReact(fn: (r: { from: string; target: string; sticker: string }) => void): () => void;
  /** Subscribe to AI word helper answers (host). */
  onAIWords(fn: (m: AIWordsMsg) => void): () => void;
  /** Subscribe to chat translations. */
  onTranslation(fn: (m: TranslationMsg) => void): () => void;
  /** Subscribe to in-room error codes (they are toasted anyway; this is for clearing busy states). */
  onError(fn: (code: ErrorCode) => void): () => void;
}

export interface Screen {
  readonly el: HTMLElement;
  /** Element focused after a phase change (usually the screen heading, tabindex=-1). */
  readonly focusEl?: HTMLElement;
  update(room: RoomView): void;
  destroy(): void;
}

export function displayName(p: PlayerView | undefined): string {
  return p ? p.name : "?";
}

/** Phase total duration from settings, used for countdown bars. */
export function phaseTotalMs(room: RoomView): number {
  const s = room.settings;
  const alive = room.players.filter((p) => p.alive && !p.spectator).length;
  switch (room.phase) {
    case "reveal":
      return s.revealSec * 1000;
    case "drawing":
      return s.mode === "onecanvas" ? s.turnSec * s.laps * Math.max(1, alive) * 1000 : s.drawSec * 1000;
    case "voting":
      return s.voteSec * 1000;
    case "night":
      return s.nightSec * 1000;
    case "result":
      return s.resultSec * 1000;
    case "guess":
      return GUESS_SEC * 1000;
    default:
      return 0;
  }
}

export type MyStatus = "crew" | "impostor" | "dead" | "spectator" | "lobby";

export function myStatus(room: RoomView): MyStatus {
  if (room.phase === "lobby") return "lobby";
  const me = room.players.find((p) => p.id === room.me.id);
  if (!me || me.spectator) return "spectator";
  if (!me.alive && room.phase !== "gameover") return "dead";
  return room.me.role ?? "crew";
}

export function isAliveMe(room: RoomView): boolean {
  const me = room.players.find((p) => p.id === room.me.id);
  return !!me && me.alive && !me.spectator;
}
