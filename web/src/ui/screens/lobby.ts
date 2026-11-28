// Lobby: room code + invite, roster, host settings (or read-only summary), start.
import type { Mode, PlayerView, RoomView, Settings } from "../../net/types";
import { SETTING_RANGES } from "../../net/types";
import { confirmTwice, debounce, h, setChildren, setText } from "../dom";
import { icon } from "../icons";
import { t, tn, formatNum, type Key } from "../../i18n";
import type { Ctx, Screen } from "../ctx";
import { playerAvatar, randomSeed, saveAvatar, seedOf } from "../myavatar";
import { setAvatarSeed } from "../../avatars";
import { sound } from "../../audio";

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
): { el: HTMLFieldSetElement; set(v: V): void } {
  const name = nextId("seg");
  const inputs: HTMLInputElement[] = [];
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
        return h(
          "label",
          { class: "seg-opt" },
          input,
          h("span", { class: "seg-face" }, h("span", { class: "seg-label", text: o.label }), o.ex ? h("span", { class: "seg-ex", text: o.ex }) : null),
        );
      }),
    ),
  );
  return {
    el,
    set(v: V) {
      for (const i of inputs) i.checked = i.value === String(v);
    },
  };
}

function switchRow(label: string, onChange: (v: boolean) => void): { el: HTMLLabelElement; input: HTMLInputElement } {
  const input = h("input", { class: "switch-input", type: "checkbox", role: "switch" });
  input.addEventListener("change", () => onChange(input.checked));
  const el = h("label", { class: "switch" }, input, h("span", { class: "switch-track", "aria-hidden": "true" }), h("span", { class: "switch-label", text: label }));
  return { el, input };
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

function parseCustom(text: string): { list: string[]; tooLong: number; tooMany: boolean } {
  const seen = new Set<string>();
  const list: string[] = [];
  let tooLong = 0;
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    if ([...line].length > 80) tooLong++;
    const v = [...line].slice(0, 80).join("").trim();
    const k = v.toLowerCase();
    if (seen.has(k)) continue;
    seen.add(k);
    list.push(v);
  }
  return { list: list.slice(0, 500), tooLong, tooMany: list.length > 500 };
}

class SettingsEditor {
  readonly el: HTMLElement;
  private draft: Settings;
  private pending = false;
  private sendNow: () => void;
  private sendLater: ReturnType<typeof debounce<[]>>;
  private mode: ReturnType<typeof segmented<Mode>>;
  private imps: ReturnType<typeof segmented<number>>;
  private plang: ReturnType<typeof segmented<"en" | "ka">>;
  private hint: ReturnType<typeof segmented<"letters" | "lengths" | "category">>;
  private reveal: ReturnType<typeof switchRow>;
  private ranges: Partial<Record<NumKey, ReturnType<typeof rangeRow>>> = {};
  private catsWrap: HTMLElement;
  private catIds = "";
  private allChip!: HTMLInputElement;
  private catInputs = new Map<string, HTMLInputElement>();
  private custom: HTMLTextAreaElement;
  private customInfo: HTMLElement;
  private customOnly: ReturnType<typeof switchRow>;
  private ai: ReturnType<typeof switchRow>;
  private aiTheme: HTMLInputElement;
  private aiStatus: HTMLElement;
  private aiBox: HTMLElement;
  private onlyOneCanvas: HTMLElement[] = [];
  private notOneCanvas: HTMLElement[] = [];

  constructor(private ctx: Ctx, initial: Settings) {
    this.draft = structuredClone(initial);
    this.sendNow = () => {
      this.ctx.send({ t: "settings", settings: structuredClone(this.draft) });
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

    // mode cards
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
            h("span", { class: "mode-face" }, h("span", { class: "mode-name", text: t(`mode.${m}` as Key) }), h("span", { class: "mode-desc", text: t(`mode.${m}.desc` as Key) })),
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
    );
    this.hint = segmented(
      t("set.hint"),
      (["letters", "lengths", "category"] as const).map((v) => ({ value: v, label: t(`set.hint.${v}`), ex: t(`set.hint.${v}.ex`) })),
      (v) => change((d) => (d.hint = v)),
      "seg--hint",
    );
    this.reveal = switchRow(t("set.revealOnEject"), (v) => change((d) => (d.revealOnEject = v)));

    // categories
    this.catsWrap = h("div", { class: "chips" });
    const catsEl = h("fieldset", { class: "cats" }, h("legend", { class: "field-label", text: t("set.categories") }), this.catsWrap);

    // custom prompts
    const customId = nextId("custom");
    this.custom = h("textarea", { class: "field textarea", id: customId, rows: 5, spellcheck: "false", placeholder: t("set.customPlaceholder") });
    this.customInfo = h("p", { class: "field-help", id: `${customId}-help`, "aria-live": "polite" });
    this.custom.setAttribute("aria-describedby", this.customInfo.id);
    this.custom.addEventListener("input", () => {
      const p = this.renderCustomInfo();
      change((d) => (d.custom = p.list), true);
    });
    this.custom.addEventListener("blur", () => this.sendLater.flush());
    this.customOnly = switchRow(t("set.customOnly"), (v) => change((d) => (d.customOnly = v)));
    const customEl = h(
      "details",
      { class: "custom" },
      h("summary", { class: "custom-sum" }, h("span", { text: t("set.custom") })),
      h("label", { class: "sr-only", for: customId, text: t("set.custom") }),
      this.custom,
      this.customInfo,
      this.customOnly.el,
    );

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
      r("nightSec", "set.nightSec", 1),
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
    this.aiBox = h(
      "div",
      { class: "ai" },
      this.ai.el,
      h("div", { class: "ai-theme" }, h("label", { class: "field-label", for: themeId, text: t("set.aiTheme") }), this.aiTheme),
      this.aiStatus,
    );

    this.el = h(
      "section",
      { class: "settings sheet", "aria-labelledby": "settings-h" },
      h("h2", { class: "sheet-h", id: "settings-h" }, icon("brush"), h("span", { text: t("lobby.settings") })),
      this.mode.el,
      h("div", { class: "settings-cols" }, this.imps.el, this.plang.el),
      h("p", { class: "field-help", text: t("set.impostorsNote") }),
      catsEl,
      customEl,
      this.hint.el,
      this.reveal.el,
      timersEl,
      this.aiBox,
    );
  }

  private renderCustomInfo(): ReturnType<typeof parseCustom> {
    const p = parseCustom(this.custom.value);
    const parts = [`${tn("count.prompts", p.list.length)} / ${formatNum(500)}`];
    if (p.tooLong) parts.push(t("set.customTooLong", { n: formatNum(p.tooLong) }));
    if (p.tooMany) parts.push(t("set.customTooMany"));
    setText(this.customInfo, parts.join(" · "));
    this.customInfo.classList.toggle("is-warn", p.tooLong > 0 || p.tooMany);
    return p;
  }

  private buildCats(room: RoomView): void {
    const ids = room.categories.map((c) => `${c.id}:${c.name}`).join("|");
    if (ids === this.catIds) return;
    this.catIds = ids;
    this.catInputs.clear();
    this.allChip = h("input", { class: "chip-input", type: "checkbox" });
    this.allChip.addEventListener("change", () => {
      this.draft.categories = [];
      this.pending = true;
      this.sendLater.cancel();
      this.sendNow();
      this.syncCats(this.draft);
    });
    const chips = [h("label", { class: "chip chip--all" }, this.allChip, h("span", { class: "chip-face", text: t("set.categoriesAll") }))];
    for (const c of room.categories) {
      const input = h("input", { class: "chip-input", type: "checkbox", value: c.id });
      input.addEventListener("change", () => {
        const set = new Set(this.draft.categories);
        if (input.checked) set.add(c.id);
        else set.delete(c.id);
        // selecting every category is the same as "all"
        this.draft.categories = set.size === room.categories.length ? [] : [...set];
        this.pending = true;
        this.sendLater.cancel();
        this.sendNow();
        this.syncCats(this.draft);
      });
      this.catInputs.set(c.id, input);
      chips.push(
        h("label", { class: "chip" }, input, h("span", { class: "chip-face" }, h("span", { text: c.name }), h("span", { class: "chip-n", text: formatNum(c.count) }))),
      );
    }
    this.catsWrap.replaceChildren(...chips);
  }

  private syncCats(s: Settings): void {
    this.allChip.checked = s.categories.length === 0;
    for (const [id, input] of this.catInputs) input.checked = s.categories.includes(id);
  }

  update(room: RoomView): void {
    const s = room.settings;
    this.buildCats(room);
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

    if (this.pending) return; // our own change is in flight; don't fight the user
    this.draft = structuredClone(s);
    this.mode.set(s.mode);
    this.imps.set(s.impostors);
    this.plang.set(s.lang);
    this.hint.set(s.hint);
    this.reveal.input.checked = s.revealOnEject;
    this.customOnly.input.checked = s.customOnly;
    this.ai.input.checked = s.ai;
    for (const [k, row] of Object.entries(this.ranges) as [NumKey, ReturnType<typeof rangeRow>][]) {
      if (document.activeElement !== row.input) row.set((s as unknown as Record<string, number>)[k] ?? 0);
    }
    if (document.activeElement !== this.aiTheme) this.aiTheme.value = s.aiTheme;
    if (document.activeElement !== this.custom) {
      const current = parseCustom(this.custom.value).list.join("\n");
      if (current !== s.custom.join("\n")) this.custom.value = s.custom.join("\n");
      this.renderCustomInfo();
    }
    this.syncCats(s);
  }

  /** Called when a state arrives: if it reflects our draft, accept it. */
  ack(room: RoomView): void {
    if (!this.pending) return;
    if (JSON.stringify(room.settings) === JSON.stringify(this.draft)) this.pending = false;
  }

  /** Server rejected or clamped: give up the local draft after a while. */
  settle(): void {
    if (this.sendLater.pending()) return; // still typing
    this.pending = false;
  }

  destroy(): void {
    this.sendLater.flush();
  }
}

function summary(room: RoomView): HTMLElement {
  const s = room.settings;
  const cats =
    s.customOnly
      ? t("set.custom")
      : s.categories.length === 0
        ? t("set.categoriesAll")
        : s.categories.map((id) => room.categories.find((c) => c.id === id)?.name ?? id).join(", ");
  const rows: [string, string][] = [
    [t("set.mode"), `${t(`mode.${s.mode}` as Key)}: ${t(`mode.${s.mode}.desc` as Key)}`],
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
  if (s.custom.length) rows.push([t("set.custom"), tn("count.prompts", s.custom.length)]);
  if (room.ai.available && s.ai) rows.push([t("set.ai"), s.aiTheme ? `${t("set.on")} · ${s.aiTheme}` : t("set.on")]);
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
  private lockBadge: HTMLElement;
  private list: HTMLUListElement;
  private countEl: HTMLElement;
  private rows = new Map<string, Row>();
  private settingsHost: HTMLElement;
  private editor: SettingsEditor | undefined;
  private roKey = "";
  private settingsMode = "";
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
    const codeLabel = h("span", { class: "sr-only" });
    this.focusEl = h("h1", { class: "code-h", tabindex: -1 }, h("span", { class: "field-label", text: t("lobby.code") }), this.codeBoxes, codeLabel);
    const copyLink = h("button", { class: "btn btn--accent", type: "button" }, icon("link"), h("span", { text: t("lobby.copyLink") }));
    const copyCode = h("button", { class: "btn btn--ink", type: "button" }, icon("copy"), h("span", { text: t("lobby.copyCode") }));
    copyLink.addEventListener("click", async () => {
      const ok = await copy(`${location.origin}/?room=${this.code}`);
      this.ctx.toast(ok ? t("lobby.copiedLink") : t("lobby.copyFailed"), ok ? "ok" : "error");
    });
    copyCode.addEventListener("click", async () => {
      const ok = await copy(this.code);
      this.ctx.toast(ok ? t("lobby.copiedCode") : t("lobby.copyFailed"), ok ? "ok" : "error");
    });
    this.lockBadge = h("p", { class: "lock-badge", hidden: true }, icon("lock"), h("span", { text: t("lobby.locked") }), h("span", { class: "lock-hint", text: t("lobby.lockedHint") }));
    this.hostedNote = h("p", { class: "hosted", hidden: true }, icon("spark"), h("span", { text: t("lobby.adminHosted") }));

    this.countEl = h("span", { class: "sheet-count" });
    this.list = h("ul", { class: "roster" });

    this.startBtn = h("button", { class: "btn btn--accent btn--big start-btn", type: "button", "aria-describedby": "start-note" }, h("span", { text: t("lobby.start") }));
    this.startBtn.addEventListener("click", () => {
      sound.play("click");
      this.ctx.send({ t: "start" });
    });
    this.startNote = h("p", { class: "start-note", id: "start-note" });
    this.waitNote = h("p", { class: "wait-note" }, h("span", { class: "pulse-dot", "aria-hidden": "true" }), h("span"));
    this.settingsHost = h("div", { class: "settings-host" });

    this.el = h(
      "section",
      { class: "lobby" },
      h(
        "div",
        { class: "lobby-main" },
        h(
          "div",
          { class: "invite sheet" },
          this.focusEl,
          h("div", { class: "invite-actions" }, copyLink, copyCode),
          this.lockBadge,
          this.hostedNote,
        ),
        h(
          "section",
          { class: "players sheet", "aria-labelledby": "players-h" },
          h("h2", { class: "sheet-h", id: "players-h" }, icon("users"), h("span", { text: t("lobby.players") }), this.countEl),
          this.list,
        ),
        h("div", { class: "start" }, this.startBtn, this.startNote, this.waitNote),
      ),
      this.settingsHost,
    );
    this.codeLabel = codeLabel;
  }
  private codeLabel: HTMLElement;

  update(room: RoomView): void {
    if (room.code !== this.code) {
      this.code = room.code;
      this.codeBoxes.replaceChildren(...[...room.code].map((c) => h("span", { class: "code-box", text: c })));
      setText(this.codeLabel, room.code.split("").join(" "));
    }
    this.lockBadge.hidden = !room.locked;
    this.hostedNote.hidden = !room.adminHosted;
    this.renderRoster(room);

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
    const ready = room.players.filter((p) => p.connected && !p.spectator).length;
    let reason: string | null = null;
    if (ready < 3) reason = t("lobby.startNeed", { n: formatNum(ready) });
    else if (room.settings.customOnly && !room.settings.ai && room.settings.custom.length < 5) reason = t("lobby.startCustom");
    this.startBtn.hidden = !canEdit;
    this.startNote.hidden = !canEdit;
    this.startBtn.disabled = reason !== null;
    setText(this.startNote, reason ?? t("lobby.startReady"));
    this.startNote.classList.toggle("is-warn", reason !== null);
    this.waitNote.hidden = canEdit;
    setText(this.waitNote.lastElementChild as HTMLElement, room.adminHosted ? t("lobby.adminWaiting") : t("lobby.waitingHost"));
  }

  private renderRoster(room: RoomView): void {
    setText(this.countEl, tn("count.players", room.players.length));
    const seen = new Set<string>();
    const canKick = room.me.isHost && !room.adminHosted;
    let prev: Element | null = null;
    for (const p of room.players) {
      seen.add(p.id);
      let row = this.rows.get(p.id);
      if (!row) {
        row = this.makeRow(p);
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
    this.list.classList.toggle("is-empty", room.players.length <= 1);
  }

  private makeRow(p: PlayerView): Row {
    const name = h("span", { class: "roster-name" });
    const tags = h("span", { class: "roster-tags" });
    const dot = h("span", { class: "conn-dot", role: "img" });
    const av = playerAvatar(p, "m", p.id);
    const shuffle = h("button", { class: "btn btn--soft btn--small roster-shuffle", type: "button" }, icon("shuffle"), h("span", { text: t("avatar.shuffle") }));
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
    if (isMe && this.mySeed) {
      if (p.avatar === this.mySeed.seed || Date.now() - this.mySeed.at > 4000) this.mySeed = undefined;
      else seed = this.mySeed.seed;
    }
    setAvatarSeed(row.av, seed);
    row.shuffle.hidden = !isMe || p.spectator;
    const isHost = p.id === room.hostId && !room.adminHosted;
    const key = [p.name, p.connected, p.spectator, isMe, isHost, canKick, document.documentElement.lang].join("|");
    if (key === row.key) return;
    row.key = key;
    setText(row.name, p.name);
    row.li.classList.toggle("is-me", isMe);
    row.li.classList.toggle("is-off", !p.connected);
    row.dot.dataset.status = p.connected ? "open" : "closed";
    row.dot.setAttribute("aria-label", t(p.connected ? "lobby.online" : "lobby.offline"));
    const tags: (HTMLElement | null)[] = [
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
