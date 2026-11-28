// Protocol types — mirror the Go view/message structs exactly. Shared by every web module.

export type Phase = "lobby" | "reveal" | "drawing" | "voting" | "result" | "night" | "guess" | "gameover";
/** What players see of the others' boards while drawing (the server holds strokes back). */
export type Visibility = "live" | "blind" | "delayed" | "hidden";
export const VISIBILITIES: readonly Visibility[] = ["live", "blind", "delayed", "hidden"];
/** Anti-copy timings (seconds), same as the server's game.BlindSec / DelaySec / GuessSec. */
export const BLIND_SEC = 10;
export const DELAY_SEC = 5;
export const GUESS_SEC = 20;
export type Role = "crew" | "impostor";
export type Mode = "classic" | "onecanvas" | "twins" | "infection";
export type Lang = "en" | "ka";
/** "clue": an AI clue per word (letters hint when there is none). */
export type HintLevel = "letters" | "lengths" | "category" | "clue";
export const HINT_LEVELS: readonly HintLevel[] = ["letters", "lengths", "category", "clue"];
/** What the AI makes: single words or short scenes ("cat wearing a crown"). */
export type AIKind = "words" | "scenes";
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
  aiKind: AIKind;            // AI prompts: words or scenes (scenes need the admin's feature switch)
  aiRecap: boolean;          // AI match recap at gameover (player names go to the AI provider)
  phrases: boolean;          // your own words may be phrases (with spaces)
  visibility: Visibility;
  blur: boolean;             // blur the other boards while drawing (this browser only)
  lastGuess: boolean;        // a voted-out impostor may guess the word to win
  noNight?: boolean;         // skip the night: impostors never eliminate anyone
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
  pic?: string;              // Discord picture URL (linked profile), shown instead of the face
  slot: number;
  connected: boolean;
  alive: boolean;
  spectator: boolean;
  role?: Role;
  voted?: boolean;
  cos?: Cos;                 // equipped cosmetics; absent = all defaults
}

/** The voted-out impostor's last guess. */
export interface GuessView {
  by: string;
  deadline?: number;
  done?: boolean;
  text?: string;
  correct?: boolean;
  prompt?: string;           // the crew word, once the guess is done
  judging?: boolean;         // the AI judge is checking text (deadline = the judge's limit)
}

/** A player's equipped cosmetics (economy item ids; absent = the slot's default). */
export interface Cos {
  paper?: string;
  pen?: string;
  frame?: string;
  fx?: string;
  badge?: string;
  palette?: number;          // extra colour block 1..8
  level?: number;
}

/** Post-game Best Sketch / Best Bluff vote. */
export type StampKind = "sketch" | "bluff";
export interface StampsView {
  deadline: number;          // 0 once closed
  sketch: { target: string; count: number }[];
  bluff: { target: string; count: number }[];
  mine?: Partial<Record<StampKind, string>>;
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
  reason: "impostors_caught" | "impostors_majority" | "round_limit" | "admin_ended" | "impostor_guessed";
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
  features: AIFeatures;      // usable right now (key set, AI on, admin switch on)
}

export interface AIFeatures {
  clues: boolean; scenes: boolean; judge: boolean; recap: boolean;
  helpers: boolean;   // host word helpers in the lobby (aiwords)
  translate: boolean; // chat translation (translate)
}

/** event: an admin event pack (id "event-<slug>"). */
export interface CategoryInfo { id: string; name: string; count: number; event?: boolean; }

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
  guess?: GuessView;         // guess phase, and the outcome until the next round
  theme?: string;            // host's room theme item id
  stamps?: StampsView;       // gameover only
  recap?: string;            // AI match recap, gameover only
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
  | { t: "hello"; v: 1; action: "create"; name: string; lang?: Lang; avatar?: string; profile?: string; settings?: Settings }
  | { t: "hello"; v: 1; action: "join"; code: string; name: string; avatar?: string; profile?: string }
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
  | { t: "stamp"; kind: StampKind; target: string }
  | { t: "react"; target: string; sticker: string }
  | { t: "guess"; text: string }
  /** Host, lobby: suggest = up to 20 new words like these (in lang, default the room language);
   *  translate = the whole list into lang (default the other language). ≤ 100 words, ≤ 80 chars each. */
  | { t: "aiwords"; action: AIWordsAction; words: string[]; lang?: Lang }
  /** Translate a chat message the sender can see (id from ChatMsg). */
  | { t: "translate"; id: number; channel?: ChatChannel; lang?: Lang }
  | { t: "ping" };

export type AIWordsAction = "suggest" | "translate";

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
  | { t: "look"; look: LookView }
  | { t: "reward"; reward: RewardSummary }
  | { t: "react"; from: string; target: string; sticker: string }
  | AIWordsMsg
  | TranslationMsg;

/** Answer to aiwords (requester only); lang is the language of words. */
export interface AIWordsMsg { t: "aiwords"; action: AIWordsAction; lang: Lang; words: string[]; }
/** Answer to translate (requester only); lang is the language of text. */
export interface TranslationMsg { t: "translation"; id: number; lang: Lang; text: string; }

// ---- economy (server: internal/economy) ----
export type Slot = "paper" | "pen" | "palette" | "frame" | "fx" | "stickers" | "badge" | "theme" | "deckslot";
export type Currency = "ink" | "nib";
export type Rarity = "common" | "rare" | "epic" | "legendary";
export interface Item {
  id: string; slot: Slot; price: number; currency?: Currency; rarity: Rarity;
  free?: boolean; earned?: boolean; level?: number; block?: number; colors?: string[];
  stickers?: string[]; requires?: string;
  name?: string; image?: string; custom?: boolean; hidden?: boolean; // admin-made items (custom.<hex>)
}
export interface Bounty { id: string; goal: number; reward: number; }
export interface BountyView extends Bounty { progress: number; done: boolean; }
export interface ShopView {
  enabled: boolean; day: string; nextDay: number; items: Item[]; featured: string[];
  prices: Record<string, number>; sketchbook: number; bountyPool: Bounty[]; rates: Record<string, number>;
  discordReady?: boolean;
}
export interface Wallet { ink: number; nibs: number; }
export interface MeProfile {
  id: string; ink: number; nibs: number; xp: number; level: number; xpInto: number; xpNeed: number;
  streak: number; matches: number; wins: number; frozen?: boolean; discord: boolean; discordReady: boolean; pic?: string; usePic?: boolean;
  owned: string[]; equipped: Partial<Record<Slot, string>>; bounties: BountyView[];
  day: string; nextDay: number; earned: number; dailyCap: number; firstWin: boolean;
  deckSlots: number; sketchbookLeft: number; createdAt: number;
}
export interface RewardLine { key: string; n?: number; ink?: number; nibs?: number; item?: string; }
export type NoPay = "guest" | "left" | "strokes" | "short" | "players" | "disabled" | "frozen" | "admin";
export interface RewardSummary {
  kind: "match" | "stamps"; ineligible?: NoPay; lines: RewardLine[]; ink: number; nibs: number;
  xpBefore: number; xpAfter: number; levelBefore: number; levelAfter: number; wallet: Wallet;
  bounties?: BountyView[];
}
export interface WordDeck { slot: number; name: string; words: string[]; }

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
  players: { name: string; role: Role; alive: boolean; won: boolean; infected?: boolean; twin?: boolean; left?: boolean; profile?: string }[];
}
export interface EconomyStats {
  profiles: number; active7d: number; inkTotal: number; nibsTotal: number; inkToday: number; spentToday: number;
  frozen: number; linked: number; dbBytes: number; enabled: boolean; multiplier: number; dailyCap: number;
  discordReady: boolean;
}
export interface AdminEconomy { stats: EconomyStats; discord: { ready: boolean; fromEnv: boolean; clientId: string }; }
export interface LedgerEntry { at: number; kind: string; ink: number; nibs: number; ref: string; }
export interface AdminProfile extends Omit<MeProfile, "sketchbookLeft" | "discordReady"> { ledger: LedgerEntry[]; }
