// Protocol types — mirror the Go view/message structs exactly. Shared by every web module.

export type Phase = "lobby" | "reveal" | "drawing" | "voting" | "result" | "night" | "gameover";
export type Role = "crew" | "impostor";
export type Mode = "classic" | "onecanvas" | "twins" | "infection";
export type Lang = "en" | "ka";
export type HintLevel = "letters" | "lengths" | "category";
export type ChatChannel = "all" | "imp" | "ghost";

export interface Settings {
  mode: Mode;
  impostors: number;
  lang: Lang;
  categories: string[];
  custom: string[];
  customOnly: boolean;
  hint: HintLevel;
  revealOnEject: boolean;
  revealSec: number;
  drawSec: number;
  voteSec: number;
  nightSec: number;
  resultSec: number;
  turnSec: number;
  laps: number;
  maxRounds: number;
  minPlayers: number;   // 3..30, players needed to start
  maxPlayers: number;   // 3..30 (>= minPlayers), room capacity
  ai: boolean;
  aiTheme: string;
}

/** Inclusive ranges used by settings UIs (server clamps to the same). */
export const SETTING_RANGES = {
  impostors: [1, 3],
  revealSec: [3, 15],
  drawSec: [20, 180],
  voteSec: [10, 120],
  nightSec: [5, 60],
  resultSec: [3, 15],
  turnSec: [3, 20],
  laps: [1, 5],
  maxRounds: [3, 15],
  minPlayers: [3, 30],
  maxPlayers: [3, 30],
} as const satisfies Record<string, readonly [number, number]>;

export interface PlayerView {
  id: string;
  name: string;
  avatar?: string;           // DiceBear seed; default = id
  slot: number;
  connected: boolean;
  alive: boolean;
  spectator: boolean;
  role?: Role;
  voted?: boolean;
}

export interface MeView {
  id: string;
  slot: number;
  isHost: boolean;
  observer?: boolean;
  role?: Role;
  prompt?: string;
  hint?: string;
  category?: string;
  canDraw: boolean;
  vote?: string;
  nightPick?: string;
}

export interface VotesView { cast: number; eligible: number; }

export interface ResultView {
  kind: "vote" | "night";
  target?: string;
  role?: Role;
  infected?: boolean;
  tally?: { target: string; count: number }[];
  tie?: boolean;
  impostorsLeft: number;
}

export interface TurnView { id: string; deadline: number; index: number; total: number; order: string[]; }
export interface NightView { picks: { by: string; target: string }[]; }

export interface EndView {
  winner: "crew" | "impostors" | "none";
  reason: "impostors_caught" | "impostors_majority" | "round_limit" | "admin_ended";
  roles: { id: string; role: Role; twin?: boolean; infected?: boolean }[];
  rounds: { round: number; prompt: string; twinPrompt?: string; category: string }[];
  awards: Award[];
}

/** End-of-game awards. Only awards with a qualifying player are sent. */
export type AwardId = "sharpest_eye" | "most_suspected" | "master_bluffer" | "survivor";
export interface Award { id: AwardId; player: string; value: number; }

export interface AIView {
  available: boolean;
  status: "idle" | "loading" | "ready" | "error";
  count: number;
  theme: string;
}

export interface CategoryInfo { id: string; name: string; count: number; }

export interface RoomView {
  code: string;
  hostId: string;
  phase: Phase;
  deadline: number;
  round: number;
  settings: Settings;
  players: PlayerView[];
  me: MeView;
  votes?: VotesView;
  result?: ResultView;
  turn?: TurnView;
  night?: NightView;
  end?: EndView;
  categories: CategoryInfo[];
  locked: boolean;
  adminHosted: boolean;
  ai: AIView;
  announcement?: string;
}

export type ErrorCode =
  | "room_not_found" | "room_full" | "name_taken" | "bad_name" | "session_expired" | "not_host"
  | "bad_phase" | "bad_request" | "rate_limited" | "server_full" | "not_enough_players"
  | "not_enough_prompts" | "bad_target" | "not_admin" | "banned" | "creation_closed"
  | "room_locked" | "muted" | "ai_unavailable" | "too_many_rooms"
  /** Client-side only: the socket closed or timed out before any welcome or error. */
  | "connect_failed";

// ---- client -> server ----
export type ClientMsg =
  | { t: "hello"; v: 1; action: "create"; name: string; lang?: Lang; avatar?: string }
  | { t: "hello"; v: 1; action: "join"; code: string; name: string; avatar?: string }
  | { t: "hello"; v: 1; action: "resume"; code: string; token: string }
  | { t: "hello"; v: 1; action: "observe"; code: string }
  | { t: "settings"; settings: Settings }
  | { t: "start" }
  | { t: "kick"; id: string }
  | { t: "vote"; target: string }
  | { t: "night"; target: string }
  | { t: "chat"; text: string; channel: "all" | "imp" }
  | { t: "again" }
  | { t: "replay"; round: number }
  | { t: "leave" }
  | { t: "avatar"; seed: string }
  | { t: "ping" };

// ---- server -> client ----
export interface ChatMsg {
  t: "chat"; id: number; from: string; name: string; text: string; channel: ChatChannel; ts: number;
}
export type ServerMsg =
  | { t: "welcome"; you: string; token: string; code: string; slot: number }
  | { t: "state"; now: number; room: RoomView }
  | ChatMsg
  | { t: "error"; code: ErrorCode; msg?: string }
  | { t: "kicked" }
  | { t: "bye"; reason: "restart" | "closed" | "replaced" }
  | { t: "pong" }
  | { t: "announce"; text: string }
  | { t: "notice"; key: string; params?: Record<string, string | number> }
  | { t: "look"; look: LookView };

// ---- look: avatars, animation, sounds ----
export type AnimationLevel = "off" | "subtle" | "lively";
export type SoundEvent = "join" | "leave" | "start" | "reveal" | "tick" | "drawEnd" | "vote" | "eliminated"
  | "night" | "turn" | "chat" | "win" | "lose" | "click";
export const SOUND_EVENTS: readonly SoundEvent[] = ["join", "leave", "start", "reveal", "tick", "drawEnd", "vote",
  "eliminated", "night", "turn", "chat", "win", "lose", "click"];
/** Bundled DiceBear styles (CC0). The server accepts exactly these ids. */
export const AVATAR_STYLES = ["thumbs", "lorelei", "notionists", "open-peeps", "pixel-art"] as const;
export type AvatarStyle = (typeof AVATAR_STYLES)[number];
export interface LookView {
  avatarStyle: AvatarStyle;
  animation: AnimationLevel;
  sounds: { pack: string; version: number; files: Partial<Record<SoundEvent, string>> };
}
export interface SoundPackInfo { id: string; name: string; files: string[]; bytes: number; urls?: Partial<Record<SoundEvent, string>>; }
export interface AdminLook { look: LookView; avatarStyles: string[]; packs: SoundPackInfo[]; }

// ---- admin REST ----
export interface AdminStats {
  uptimeSec: number; rooms: number; players: number; connections: number; heapMiB: number; rssMiB: number;
  goroutines: number; gamesPlayed: number; creationOpen: boolean; aiEnabled: boolean; aiAvailable: boolean;
  aiCallsHour: number; announcement: string;
}
export interface RoomSummary {
  code: string; phase: Phase; mode: Mode; round: number; players: number; connected: number;
  hostName: string; locked: boolean; adminHosted: boolean; createdAt: number; lastActive: number;
}
export interface RoomDetail extends Omit<RoomSummary, "players"> {
  settings: Settings;
  view: RoomView;
  players: {
    id: string; name: string; slot: number; ip: string; connected: boolean; alive: boolean;
    spectator: boolean; role?: Role; muted: boolean; joinedAt: number;
  }[];
  chat: { id: number; from: string; name: string; text: string; channel: string; ts: number }[];
}
export type AdminActionType =
  | "close" | "lock" | "unlock" | "start" | "skip" | "end" | "again" | "settings" | "host"
  | "kick" | "ban" | "mute" | "unmute" | "rename" | "notice";
export interface AdminAction {
  type: AdminActionType; player?: string; settings?: Settings; text?: string; minutes?: number;
}
export interface Ban { id: string; ip?: string; name?: string; reason?: string; createdAt: number; expiresAt: number; }
export interface MatchRecord {
  id: string; code: string; mode: Mode; startedAt: number; endedAt: number;
  winner: "crew" | "impostors" | "none"; reason: string; rounds: number;
  players: { name: string; role: Role; alive: boolean; won: boolean; infected?: boolean; twin?: boolean; left?: boolean }[];
}
