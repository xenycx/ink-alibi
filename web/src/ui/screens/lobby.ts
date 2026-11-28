// Lobby: room code + invite, roster, host settings (or read-only summary), start.
import { levelChip, setFrame } from "../cosmetics";
import type { AIKind, HintLevel, Mode, PlayerView, RoomView, Settings } from "../../net/types";
import { HINT_LEVELS, SETTING_RANGES, VISIBILITIES, type Visibility } from "../../net/types";
import { confirmTwice, debounce, h, setChildren, setText } from "../dom";
import { icon } from "../icons";
import { t, tn, formatNum, type Key } from "../../i18n";
import type { Ctx, Screen } from "../ctx";
import { playerAvatar, randomSeed, saveAvatar, seedOf } from "../myavatar";
import { setAvatarSeed } from "../../avatars";
import { sound } from "../../audio";
import { modeGlyph } from "../lobby/glyphs";
import { PlayerLimits, playerLimits } from "../lobby/stepper";
import { CategoryPicker } from "../lobby/categories";
import { WordEditor } from "../lobby/words";
import { wiggle } from "../blobs";
import { saveHostSettings } from "../lobby/saved";

const MODES: Mode[] = ["classic", "onecanvas", "twins", "infection"];

async function copy(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

let uid = 0;
const nextId = (p: string) => `${p}-${++uid}`;

/** Segmented radio group. */
function segmented<V extends string | number>(
  legend: string,
  options: { value: V; label: string; ex?: string }[],
  onPick: (v: V) => void,
  cls = "",
): { el: HTMLFieldSetElement; set(v: V): void; show(v: V, on: boolean): void } {
  const name = nextId("seg");
  const inputs: HTMLInputElement[] = [];
  const labels = new Map<string, HTMLLabelElement>();
  const el = h(
    "fieldset",
    { class: `seg ${cls}` },
    h("legend", { class: "field-label", text: legend }),
    h(
      "div",
      { class: "seg-row" },
      options.map((o) => {
        const input = h("input", { class: "seg-input", type: "radio", name, value: String(o.value) });
        input.addEventListener("change", () => input.checked && onPick(o.value));
        inputs.push(input);
        const label = h(
          "label",
          { class: "seg-opt" },
          input,
          h("span", { class: "seg-face" }, h("span", { class: "seg-label", text: o.label }), o.ex ? h("span", { class: "seg-ex", text: o.ex }) : null),
        );
        labels.set(String(o.value), label);
        return label;
      }),
    ),
  );
  return {
    el,
    set(v: V) {
      for (const i of inputs) i.checked = i.value === String(v);
    },
    /** Hides an option (an AI option the server can't offer right now). */
    show(v: V, on: boolean) {
      const l = labels.get(String(v));
      if (l) l.hidden = !on;
    },
  };
}

function switchRow(label: string, onChange: (v: boolean) => void, help?: string): { el: HTMLLabelElement; input: HTMLInputElement; help?: HTMLElement } {
  const input = h("input", { class: "switch-input", type: "checkbox", role: "switch" });
  input.addEventListener("change", () => onChange(input.checked));
  const helpEl = help === undefined ? undefined : h("span", { class: "switch-help", text: help });
  const text = helpEl ? h("span", { class: "switch-text" }, h("span", { class: "switch-label", text: label }), helpEl) : h("span", { class: "switch-label", text: label });
  const el = h("label", { class: helpEl ? "switch switch--card" : "switch" }, input, h("span", { class: "switch-track", "aria-hidden": "true" }), text);
  return { el, input, help: helpEl };
}

type NumKey = keyof typeof SETTING_RANGES;

function rangeRow(key: NumKey, label: string, step: number, unit: boolean, onChange: (v: number) => void): { el: HTMLElement; input: HTMLInputElement; set(v: number): void } {
  const [min, max] = SETTING_RANGES[key];
  const id = nextId("rng");
  const out = h("output", { class: "range-out", for: id });
  const input = h("input", { class: "range", id, type: "range", min, max, step });
  const show = () => setText(out, unit ? t("set.sec", { n: formatNum(Number(input.value)) }) : formatNum(Number(input.value)));
  input.addEventListener("input", () => {
    show();
    onChange(Number(input.value));
  });
  const el = h("div", { class: "range-row" }, h("label", { class: "range-label", for: id, text: label }), out, input);
  return {
    el,
    input,
    set(v: number) {
      input.value = String(v);
      show();
    },
  };
}

class SettingsEditor {
  readonly el: HTMLElement;
  private draft: Settings;
  private pending = false;
  private sendNow: () => void;
  private sendLater: ReturnType<typeof debounce<[]>>;
  private mode: { el: HTMLFieldSetElement; set(v: Mode): void };
  private imps: ReturnType<typeof segmented<number>>;
  private plang: ReturnType<typeof segmented<"en" | "ka">>;
  private hint: ReturnType<typeof segmented<HintLevel>>;
  private reveal: ReturnType<typeof switchRow>;
  private vis: ReturnType<typeof segmented<Visibility>>;
  private blur: ReturnType<typeof switchRow>;
  private lastGuess: ReturnType<typeof switchRow>;
  private nightKills: ReturnType<typeof switchRow>;
  private nightRow: HTMLElement | undefined;
  private limits: PlayerLimits;
  private ranges: Partial<Record<NumKey, ReturnType<typeof rangeRow>>> = {};
  private cats: CategoryPicker;
  private words: WordEditor;
  private customOnly: ReturnType<typeof switchRow>;
  private phrases: ReturnType<typeof switchRow>;
  private ai: ReturnType<typeof switchRow>;
  private aiKind: ReturnType<typeof segmented<AIKind>>;
  private aiRecap: ReturnType<typeof switchRow>;
  private aiRecapBox: HTMLElement;
  private aiTheme: HTMLInputElement;
  private aiStatus: HTMLElement;
  private aiBox: HTMLElement;
  private onlyOneCanvas: HTMLElement[] = [];
  private notOneCanvas: HTMLElement[] = [];

  constructor(private ctx: Ctx, initial: Settings) {
    this.draft = structuredClone(initial);
    this.sendNow = () => {
      this.ctx.send({ t: "settings", settings: structuredClone(this.draft) });
      saveHostSettings(this.draft);
    };
    this.sendLater = debounce(() => this.sendNow(), 400);
    const change = (fn: (d: Settings) => void, later = false) => {
      fn(this.draft);
      this.pending = true;
      if (later) this.sendLater();
      else {
        this.sendLater.cancel();
        this.sendNow();
      }
    };

    // mode cards: small glyph, name, one line
    const modeName = nextId("mode");
    const modeInputs: HTMLInputElement[] = [];
    const modeEl = h(
      "fieldset",
      { class: "modes" },
      h("legend", { class: "field-label", text: t("set.mode") }),
      h(
        "div",
        { class: "mode-grid" },
        MODES.map((m) => {
          const input = h("input", { class: "mode-input", type: "radio", name: modeName, value: m });
          input.addEventListener("change", () => input.checked && change((d) => (d.mode = m)));
          modeInputs.push(input);
          return h(
            "label",
            { class: `mode-card mode-card--${m}` },
            input,
            h(
              "span",
              { class: "mode-face" },
              h("span", { class: "mode-disc" }, modeGlyph(m)),
              h("span", { class: "mode-name", text: t(`mode.${m}` as Key) }),
              h("span", { class: "mode-desc", text: t(`mode.${m}.desc` as Key) }),
            ),
          );
        }),
      ),
    );
    this.mode = {
      el: modeEl,
      set: (v: Mode) => {
        for (const i of modeInputs) i.checked = i.value === v;
      },
    };

    this.imps = segmented<number>(t("set.impostors"), [1, 2, 3].map((n) => ({ value: n, label: formatNum(n) })), (v) => change((d) => (d.impostors = v)), "seg--num");
    this.plang = segmented<"en" | "ka">(
      t("set.lang"),
      [
        { value: "en", label: t("lang.en.full") },
        { value: "ka", label: t("lang.ka.full") },
      ],
      (v) => change((d) => {
        d.lang = v;
        d.categories = [];
      }),
      "seg--lang",
    );
    this.hint = segmented<HintLevel>(
      t("set.hint"),
      HINT_LEVELS.map((v) => ({ value: v, label: t(`set.hint.${v}`), ex: t(`set.hint.${v}.ex`) })),
      (v) => change((d) => (d.hint = v)),
      "seg--hint",
    );
    this.reveal = switchRow(t("set.revealOnEject"), (v) => change((d) => (d.revealOnEject = v)), t("set.revealOnEjectHelp"));
    this.nightKills = switchRow(t("set.nightKills"), (v) => change((d) => (d.noNight = !v)), t("set.nightKillsHelp"));
    // anti-copy: what players see of the other boards while drawing, and the impostor's last guess
    this.vis = segmented<Visibility>(
      t("set.visibility"),
      VISIBILITIES.map((v) => ({ value: v, label: t(`set.vis.${v}` as Key), ex: t(`set.vis.${v}.ex` as Key) })),
      (v) => change((d) => (d.visibility = v)),
      "seg--hint seg--vis",
    );
    this.blur = switchRow(t("set.blur"), (v) => change((d) => (d.blur = v)), t("set.blurHelp"));
    this.lastGuess = switchRow(t("set.lastGuess"), (v) => change((d) => (d.lastGuess = v)), t("set.lastGuessHelp"));
    this.notOneCanvas.push(this.vis.el, this.blur.el);
    this.limits = new PlayerLimits((min, max) =>
      change((d) => {
        d.minPlayers = min;
        d.maxPlayers = max;
      }, true),
    );

    // categories: one row + a sheet
    this.cats = new CategoryPicker((ids) => change((d) => (d.categories = ids)));

    // your own words: chip editor
    this.customOnly = switchRow(t("set.customOnly"), (v) => change((d) => (d.customOnly = v)));
    this.customOnly.el.classList.add("words-only");
    this.phrases = switchRow(t("set.phrases"), (v) => {
      change((d) => (d.phrases = v));
      this.words.setPhrases(v);
    });
    const phrasesBox = h("div", { class: "words-phrases" }, this.phrases.el, h("p", { class: "field-help", text: t("set.phrasesHelp") }));
    this.words = new WordEditor((list, now) => {
      change((d) => (d.custom = list), true);
      if (now) this.sendLater.flush();
    }, h("div", { class: "words-opts" }, this.customOnly.el, phrasesBox));
    this.words.input.addEventListener("blur", () => this.sendLater.flush());
    this.words.attachAI(ctx);

    // timers
    const r = (k: NumKey, label: Key, step: number, unit = true) => {
      const row = rangeRow(k, t(label), step, unit, (v) => change((d) => ((d as unknown as Record<string, number>)[k] = v), true));
      row.input.addEventListener("change", () => this.sendLater.flush());
      this.ranges[k] = row;
      return row.el;
    };
    const drawRow = r("drawSec", "set.drawSec", 5);
    const turnRow = r("turnSec", "set.turnSec", 1);
    const lapsRow = r("laps", "set.laps", 1, false);
    this.notOneCanvas.push(drawRow);
    this.onlyOneCanvas.push(turnRow, lapsRow);
    const timersEl = h(
      "fieldset",
      { class: "timers" },
      h("legend", { class: "field-label", text: t("set.timers") }),
      r("revealSec", "set.revealSec", 1),
      drawRow,
      turnRow,
      lapsRow,
      r("voteSec", "set.voteSec", 5),
      (this.nightRow = r("nightSec", "set.nightSec", 1)),
      r("resultSec", "set.resultSec", 1),
      r("maxRounds", "set.maxRounds", 1, false),
    );

    // AI
    this.ai = switchRow(t("set.ai"), (v) => change((d) => (d.ai = v)));
    const themeId = nextId("theme");
    this.aiTheme = h("input", { class: "field", id: themeId, type: "text", maxlength: 60, placeholder: t("set.aiThemePlaceholder"), autocomplete: "off" });
    this.aiTheme.addEventListener("input", () => change((d) => (d.aiTheme = this.aiTheme.value.slice(0, 60)), true));
    this.aiTheme.addEventListener("blur", () => this.sendLater.flush());
    this.aiStatus = h("p", { class: "ai-status", role: "status" });
    this.aiKind = segmented<AIKind>(
      t("set.aiKind"),
      (["words", "scenes"] as const).map((v) => ({ value: v, label: t(`set.aiKind.${v}`), ex: t(`set.aiKind.${v}.ex`) })),
      (v) => change((d) => (d.aiKind = v)),
      "seg--hint seg--kind",
    );
    this.aiRecap = switchRow(t("set.aiRecap"), (v) => change((d) => (d.aiRecap = v)));
    this.aiRecapBox = h("div", { class: "ai-recap" }, this.aiRecap.el, h("p", { class: "field-help", text: t("set.aiRecapHelp") }));
    this.aiBox = h(
      "div",
      { class: "ai" },
      this.ai.el,
      h("div", { class: "ai-theme" }, h("label", { class: "field-label", for: themeId, text: t("set.aiTheme") }), this.aiTheme),
      this.aiKind.el,
      this.aiStatus,
      this.aiRecapBox,
    );

    this.el = h(
      "section",
      { class: "settings sheet", "aria-labelledby": "settings-h" },
      h("h2", { class: "sheet-h", id: "settings-h" }, icon("brush"), h("span", { text: t("lobby.settings") })),
      this.mode.el,
      h("div", { class: "settings-basics" }, this.imps.el, this.limits.el, this.plang.el),
      h("p", { class: "field-help settings-note", text: t("set.impostorsNote") }),
      this.cats.el,
      this.words.el,
      this.hint.el,
      this.vis.el,
      h(
        "fieldset",
        { class: "rules" },
        h("legend", { class: "field-label", text: t("set.rules") }),
        h("div", { class: "switch-grid" }, this.nightKills.el, this.reveal.el, this.lastGuess.el, this.blur.el),
      ),
      timersEl,
      this.aiBox,
    );
  }

  update(room: RoomView): void {
    const s = room.settings;
    const one = s.mode === "onecanvas";
    for (const e of this.onlyOneCanvas) e.hidden = !one;
    for (const e of this.notOneCanvas) e.hidden = one;
    this.aiBox.hidden = !room.ai.available;
    // AI status
    const st = room.ai.status;
    this.aiStatus.dataset.status = st;
    setChildren(this.aiStatus,
      st === "loading" ? h("span", { class: "spinner", "aria-hidden": "true" }) : null,
      h("span", {
        text: st === "loading" ? t("set.ai.loading") : st === "ready" ? tn("count.ready", room.ai.count) : st === "error" ? t("set.ai.error") : t("set.ai.idle"),
      }),
    );
    this.aiStatus.hidden = !s.ai && st === "idle";
    this.aiTheme.disabled = !s.ai;
    // AI extras the server can't offer right now are hidden (a chosen one stays visible: it falls back quietly)
    const f = room.ai.features;
    this.words.updateAI(room);
    this.hint.show("clue", !!f?.clues || s.hint === "clue");
    this.aiKind.el.hidden = !f?.scenes && s.aiKind !== "scenes";
    for (const i of this.aiKind.el.querySelectorAll("input")) i.disabled = !s.ai;
    this.aiRecapBox.hidden = !f?.recap && !s.aiRecap;

    if (this.pending) {
      this.cats.update(room, this.draft.categories);
      return; // our own change is in flight; don't fight the user
    }
    this.draft = structuredClone(s);
    const lim = playerLimits(s);
    this.draft.minPlayers = lim.min;
    this.draft.maxPlayers = lim.max;
    this.mode.set(s.mode);
    this.imps.set(s.impostors);
    this.plang.set(s.lang);
    this.hint.set(s.hint);
    this.reveal.input.checked = s.revealOnEject;
    this.vis.set(s.visibility ?? "live");
    this.blur.input.checked = !!s.blur;
    this.lastGuess.input.checked = !!s.lastGuess;
    this.lastGuess.input.disabled = !s.revealOnEject;
    if (this.lastGuess.help) setText(this.lastGuess.help, s.revealOnEject ? t("set.lastGuessHelp") : t("set.lastGuessNeedsReveal"));
    this.nightKills.input.checked = !s.noNight;
    if (this.nightRow) this.nightRow.hidden = !!s.noNight;
    this.customOnly.input.checked = s.customOnly;
    this.phrases.input.checked = !!s.phrases;
    this.words.setPhrases(!!s.phrases);
    this.ai.input.checked = s.ai;
    this.aiKind.set(s.aiKind ?? "words");
    this.aiRecap.input.checked = !!s.aiRecap;
    this.limits.set(lim.min, lim.max);
    for (const [k, row] of Object.entries(this.ranges) as [NumKey, ReturnType<typeof rangeRow>][]) {
      if (document.activeElement !== row.input) row.set((s as unknown as Record<string, number>)[k] ?? 0);
    }
    if (document.activeElement !== this.aiTheme) this.aiTheme.value = s.aiTheme;
    this.words.set(s.custom);
    this.cats.update(room, s.categories);
  }

  /** Called when a state arrives: if it reflects our draft, accept it. */
  ack(room: RoomView): void {
    if (!this.pending) return;
    const got = { ...room.settings, ...playerLimits(room.settings) };
    const want = { ...this.draft, ...playerLimits(this.draft) };
    if (JSON.stringify(got) === JSON.stringify(want)) this.pending = false;
  }

  /** Server rejected or clamped: give up the local draft after a while. */
  settle(): void {
    if (this.sendLater.pending()) return; // still typing
    this.pending = false;
  }

  /** Sends a pending debounced change now. */
  flush(): void {
    this.sendLater.flush();
  }

  destroy(): void {
    this.sendLater.flush();
    this.cats.destroy();
    this.words.destroy();
  }
}

function summary(room: RoomView): HTMLElement {
  const s = room.settings;
  const cats =
    s.customOnly
      ? t("set.custom")
      : s.categories.length === 0
        ? t("set.categoriesAllN", { n: formatNum(room.categories.length) })
        : s.categories.map((id) => room.categories.find((c) => c.id === id)?.name ?? id).join(", ");
  const lim = playerLimits(s);
  const rows: [string, string][] = [
    [t("set.mode"), `${t(`mode.${s.mode}` as Key)}: ${t(`mode.${s.mode}.desc` as Key)}`],
    [t("set.players"), `${formatNum(lim.min)}–${formatNum(lim.max)}`],
    [t("set.impostors"), formatNum(s.impostors)],
    [t("set.lang"), t(s.lang === "en" ? "lang.en.full" : "lang.ka.full")],
    [t("set.categories"), cats],
    [t("set.hint"), t(`set.hint.${s.hint}`)],
    [
      t("set.timers"),
      s.mode === "onecanvas"
        ? `${t("set.turnSec")} ${t("set.sec", { n: s.turnSec })} × ${formatNum(s.laps)} · ${t("set.voteSec")} ${t("set.sec", { n: s.voteSec })}`
        : `${t("set.drawSec")} ${t("set.sec", { n: s.drawSec })} · ${t("set.voteSec")} ${t("set.sec", { n: s.voteSec })}`,
    ],
    [t("set.maxRounds"), formatNum(s.maxRounds)],
    [t("set.revealOnEject"), t(s.revealOnEject ? "set.on" : "set.off")],
  ];
  if (s.mode !== "onecanvas") {
    rows.push([t("set.visibility"), `${t(`set.vis.${s.visibility ?? "live"}` as Key)}${s.blur ? ` · ${t("set.blur")}` : ""}`]);
  }
  rows.push([t("set.nightKills"), t(s.noNight ? "set.off" : "set.on")]);
  rows.push([t("set.lastGuess"), t(s.lastGuess ? "set.on" : "set.off")]);
  if (s.custom.length) rows.push([t("set.custom"), tn("count.prompts", s.custom.length)]);
  if (s.phrases) rows.push([t("set.phrases"), t("set.on")]);
  if (room.ai.available && s.ai) {
    const kind = s.aiKind === "scenes" ? ` · ${t("set.aiKind.scenes")}` : "";
    rows.push([t("set.ai"), (s.aiTheme ? `${t("set.on")} · ${s.aiTheme}` : t("set.on")) + kind]);
  }
  if (room.ai.available && s.aiRecap) rows.push([t("set.aiRecap"), t("set.on")]);
  return h(
    "section",
    { class: "settings settings--ro sheet", "aria-labelledby": "settings-h" },
    h("h2", { class: "sheet-h", id: "settings-h" }, icon("brush"), h("span", { text: t("set.summary") })),
    h("dl", { class: "summary" }, rows.map(([k, v]) => h("div", { class: "summary-row" }, h("dt", { text: k }), h("dd", { text: v })))),
    h("p", { class: "field-help", text: t("set.readonly") }),
  );
}

interface Row {
  li: HTMLLIElement;
  av: HTMLElement;
  shuffle: HTMLButtonElement;
  name: HTMLElement;
  tags: HTMLElement;
  dot: HTMLElement;
  kick: HTMLButtonElement;
  key: string;
}

export class LobbyScreen implements Screen {
  readonly el: HTMLElement;
  readonly focusEl: HTMLElement;
  private codeBoxes: HTMLElement;
  private codeLabel: HTMLElement;
  private lockBadge: HTMLElement;
  private list: HTMLUListElement;
  private countEl: HTMLElement;
  private rows = new Map<string, Row>();
  private slots: HTMLLIElement[] = [];
  private inviteHint: HTMLElement;
  private painted = false;
  private settingsHost: HTMLElement;
  private editor: SettingsEditor | undefined;
  private roKey = "";
  private settingsMode = "";
  private startBar: HTMLElement;
  private startBtn: HTMLButtonElement;
  private startNote: HTMLElement;
  private waitNote: HTMLElement;
  private hostedNote: HTMLElement;
  private code = "";
  /** my just-shuffled seed, shown until the server echoes it (or 4 s pass) */
  private mySeed: { seed: string; at: number } | undefined;
  private settleTimer: ReturnType<typeof setTimeout> | undefined;

  constructor(private ctx: Ctx) {
    this.codeBoxes = h("span", { class: "code-boxes", "aria-hidden": "true" });
    this.codeLabel = h("span", { class: "sr-only" });
    this.focusEl = h("h1", { class: "code-h", tabindex: -1 }, h("span", { class: "field-label", text: t("lobby.code") }), this.codeBoxes, this.codeLabel);
    const copyLink = h("button", { class: "btn btn--accent btn--small", type: "button" }, icon("link"), h("span", { text: t("lobby.copyLink") }));
    const copyCode = h("button", { class: "btn btn--ink btn--small", type: "button" }, icon("copy"), h("span", { text: t("lobby.copyCode") }));
    const wiggleCode = () => wiggle(this.codeBoxes);
    copyLink.addEventListener("click", async () => {
      const ok = await copy(`${location.origin}/?room=${this.code}`);
      if (ok) wiggleCode();
      this.ctx.toast(ok ? t("lobby.copiedLink") : t("lobby.copyFailed"), ok ? "ok" : "error");
    });
    copyCode.addEventListener("click", async () => {
      const ok = await copy(this.code);
      if (ok) wiggleCode();
      this.ctx.toast(ok ? t("lobby.copiedCode") : t("lobby.copyFailed"), ok ? "ok" : "error");
    });
    this.lockBadge = h("p", { class: "lock-badge", hidden: true }, icon("lock"), h("span", { text: t("lobby.locked") }), h("span", { class: "lock-hint", text: t("lobby.lockedHint") }));
    this.hostedNote = h("p", { class: "hosted", hidden: true }, icon("spark"), h("span", { text: t("lobby.adminHosted") }));

    this.countEl = h("span", { class: "sheet-count" });
    this.list = h("ul", { class: "roster" });
    this.inviteHint = h("p", { class: "roster-invite", hidden: true }, icon("link"), h("span", { text: t("lobby.empty") }));

    this.startBtn = h("button", { class: "btn btn--accent btn--big start-btn", type: "button", "aria-describedby": "start-note" }, h("span", { text: t("lobby.start") }));
    this.startBtn.addEventListener("click", () => {
      sound.play("click");
      this.editor?.flush(); // a debounced change (stepper, slider) goes out before start
      this.ctx.send({ t: "start" });
    });
    this.startNote = h("p", { class: "start-note", id: "start-note" });
    this.waitNote = h("p", { class: "wait-note" }, h("span", { class: "wait-dots", "aria-hidden": "true" }, h("span"), h("span"), h("span")), h("span"));
    this.startBar = h("div", { class: "start" }, this.startBtn, this.startNote, this.waitNote);
    this.settingsHost = h("div", { class: "settings-host" });

    this.el = h(
      "section",
      { class: "lobby" },
      h(
        "div",
        { class: "lobby-side" },
        h(
          "div",
          { class: "invite sheet" },
          h("div", { class: "invite-row" }, this.focusEl, h("div", { class: "invite-actions" }, copyLink, copyCode)),
          this.lockBadge,
          this.hostedNote,
        ),
        h(
          "section",
          { class: "players sheet", "aria-labelledby": "players-h" },
          h("h2", { class: "sheet-h", id: "players-h" }, icon("users"), h("span", { text: t("lobby.players") }), this.countEl),
          h("div", { class: "roster-scroll" }, this.list, this.inviteHint),
          this.startBar,
        ),
      ),
      this.settingsHost,
    );
  }

  update(room: RoomView): void {
    if (room.code !== this.code) {
      this.code = room.code;
      this.codeBoxes.replaceChildren(...[...room.code].map((c) => h("span", { class: "code-box", text: c })));
      setText(this.codeLabel, room.code.split("").join(" "));
    }
    this.lockBadge.hidden = !room.locked;
    this.hostedNote.hidden = !room.adminHosted;
    const lim = playerLimits(room.settings);
    const ready = room.players.filter((p) => p.connected && !p.spectator).length;
    this.renderRoster(room, lim.min, lim.max);

    // settings: editor for the host, summary for everyone else
    const canEdit = room.me.isHost && !room.adminHosted;
    const mode = canEdit ? "edit" : "ro";
    if (mode !== this.settingsMode) {
      this.settingsMode = mode;
      this.editor?.destroy();
      this.editor = undefined;
      this.roKey = "";
      if (canEdit) {
        this.editor = new SettingsEditor(this.ctx, room.settings);
        this.settingsHost.replaceChildren(this.editor.el);
      }
    }
    if (this.editor) {
      this.editor.ack(room);
      this.editor.update(room);
      if (this.settleTimer) clearTimeout(this.settleTimer);
      this.settleTimer = setTimeout(() => {
        this.editor?.settle();
        this.editor?.update(this.ctx.room());
      }, 1500);
    } else {
      const key = JSON.stringify([room.settings, room.categories, room.ai.available]) + document.documentElement.lang;
      if (key !== this.roKey) {
        this.roKey = key;
        this.settingsHost.replaceChildren(summary(room));
      }
    }

    // start
    const short = Math.max(0, lim.min - ready);
    let reason: string | null = null;
    if (short > 0) reason = t("lobby.startNeed", { n: formatNum(lim.min) });
    else if (room.settings.customOnly && !room.settings.ai && room.settings.custom.length < 5) reason = t("lobby.startCustom");
    this.startBtn.hidden = !canEdit;
    this.startNote.hidden = !canEdit;
    this.startBtn.disabled = reason !== null;
    setText(this.startNote, reason === null ? t("lobby.startReady") : short > 0 ? `${reason} ${t("lobby.moreToStart", { n: formatNum(short) })}` : reason);
    this.startNote.classList.toggle("is-warn", reason !== null && short === 0);
    this.startNote.classList.toggle("is-short", short > 0);
    this.waitNote.hidden = canEdit;
    setText(
      this.waitNote.lastElementChild as HTMLElement,
      short > 0 ? t("lobby.moreToStart", { n: formatNum(short) }) : room.adminHosted ? t("lobby.adminWaiting") : t("lobby.waitingHost"),
    );
    this.el.classList.toggle("is-host", canEdit);
  }

  private renderRoster(room: RoomView, min: number, max: number): void {
    const n = room.players.length;
    setText(this.countEl, `${formatNum(n)} / ${formatNum(max)}`);
    this.countEl.setAttribute("aria-label", t("lobby.playersOf", { n: formatNum(n), max: formatNum(max) }));
    this.countEl.classList.toggle("is-full", n >= max);
    const seen = new Set<string>();
    const canKick = room.me.isHost && !room.adminHosted;
    let prev: Element | null = null;
    for (const p of room.players) {
      seen.add(p.id);
      let row = this.rows.get(p.id);
      if (!row) {
        row = this.makeRow(p);
        // players who join while I'm here pop in; the first paint just appears
        if (this.painted) row.li.classList.add("pop-in");
        this.rows.set(p.id, row);
      }
      this.fillRow(row, p, room, canKick);
      // keep slot order
      const want: Element | null = prev ? prev.nextElementSibling : this.list.firstElementChild;
      if (want !== row.li) this.list.insertBefore(row.li, want);
      prev = row.li;
    }
    for (const [id, row] of this.rows) {
      if (!seen.has(id)) {
        row.li.remove();
        this.rows.delete(id);
      }
    }
    // dashed "waiting…" seats up to the minimum
    const playing = room.players.filter((p) => !p.spectator).length;
    const want = Math.max(0, min - playing);
    while (this.slots.length > want) this.slots.pop()?.remove();
    while (this.slots.length < want) {
      const li = h("li", { class: "roster-slot" }, h("span", { class: "slot-av", "aria-hidden": "true" }), h("span", { class: "slot-text", text: t("lobby.slotWaiting") }));
      this.slots.push(li);
    }
    for (const li of this.slots) this.list.append(li);
    this.inviteHint.hidden = want === 0;
    this.painted = true;
  }

  private makeRow(p: PlayerView): Row {
    const name = h("span", { class: "roster-name" });
    const tags = h("span", { class: "roster-tags" });
    const dot = h("span", { class: "conn-dot", role: "img" });
    const av = playerAvatar(p, "m", p.id);
    const shuffle = h("button", { class: "btn btn--soft btn--small roster-shuffle", type: "button", title: t("avatar.shuffle") }, icon("shuffle"), h("span", { text: t("avatar.shuffle") }));
    shuffle.addEventListener("click", () => this.shuffle());
    const kick = h("button", { class: "btn btn--quiet btn--small roster-kick", type: "button" }, icon("close"), h("span", { class: "sr-only" }));
    confirmTwice(kick, () => t("lobby.kickConfirm"), () => this.ctx.send({ t: "kick", id: p.id }));
    const li = h("li", { class: "roster-row" }, h("span", { class: "roster-av" }, av, dot), h("span", { class: "roster-who" }, name, tags), shuffle, kick);
    return { li, av, shuffle, name, tags, dot, kick, key: "" };
  }

  private shuffle(): void {
    const seed = randomSeed();
    saveAvatar(seed);
    this.mySeed = { seed, at: Date.now() };
    sound.play("click");
    this.ctx.send({ t: "avatar", seed });
    const room = this.ctx.room();
    const row = this.rows.get(room.me.id);
    if (row) setAvatarSeed(row.av, seed);
  }

  private fillRow(row: Row, p: PlayerView, room: RoomView, canKick: boolean): void {
    const isMe = p.id === room.me.id;
    let seed = seedOf(p);
    if (isMe && this.mySeed && !p.pic) {
      if (p.avatar === this.mySeed.seed || Date.now() - this.mySeed.at > 4000) this.mySeed = undefined;
      else seed = this.mySeed.seed;
    }
    setAvatarSeed(row.av, seed);
    row.shuffle.hidden = !isMe || p.spectator || !!p.pic;
    const isHost = p.id === room.hostId && !room.adminHosted;
    const key = [p.name, p.connected, p.spectator, isMe, isHost, canKick, p.cos?.level, p.cos?.badge, p.cos?.frame, document.documentElement.lang].join("|");
    if (key === row.key) return;
    row.key = key;
    setText(row.name, p.name);
    row.li.classList.toggle("is-me", isMe);
    row.li.classList.toggle("is-off", !p.connected);
    row.dot.dataset.status = p.connected ? "open" : "closed";
    row.dot.setAttribute("aria-label", t(p.connected ? "lobby.online" : "lobby.offline"));
    setFrame(row.li, p.cos);
    const tags: (HTMLElement | null)[] = [
      levelChip(p),
      isHost ? h("span", { class: "tag tag--host" }, icon("crown"), h("span", { text: t("lobby.host") })) : null,
      isMe ? h("span", { class: "tag tag--me", text: t("lobby.you") }) : null,
      p.spectator ? h("span", { class: "tag tag--spec", text: t("lobby.nextGame") }) : null,
      !p.connected ? h("span", { class: "tag tag--off", text: t("lobby.offline") }) : null,
    ];
    row.tags.replaceChildren(...tags.filter((x): x is HTMLElement => !!x));
    row.kick.hidden = !canKick || isMe;
    const sr = row.kick.querySelector(".sr-only");
    if (sr) sr.textContent = t("lobby.kick", { name: p.name });
  }

  destroy(): void {
    if (this.settleTimer) clearTimeout(this.settleTimer);
    this.editor?.destroy();
  }
}
