import type { AIKind, CategoryInfo, Mode, Phase, Settings } from "../../net/types";
import { SETTING_RANGES } from "../../net/types";
import { h } from "../dom";
import { checkbox, stepper, toggleRow } from "../controls";

export const PHASE_LABEL: Record<Phase, string> = {
  lobby: "Lobby", reveal: "Reveal", drawing: "Drawing", voting: "Voting",
  result: "Result", night: "Night", guess: "Last guess", gameover: "Game over",
};
export const MODE_LABEL: Record<Mode, string> = {
  classic: "Classic", onecanvas: "One Canvas", twins: "Twins", infection: "Infection",
};
export const IN_GAME: readonly Phase[] = ["reveal", "drawing", "voting", "result", "night", "guess"];

export function phaseBadge(phase: Phase): HTMLElement {
  return h("span", { class: "phase", "data-phase": phase }, PHASE_LABEL[phase] ?? phase);
}

export function tag(text: string, kind = ""): HTMLElement {
  return h("span", { class: kind ? `tag tag--${kind}` : "tag" }, text);
}

/** Default settings (used when creating rooms from the console). */
export function defaultSettings(): Settings {
  return {
    mode: "classic", impostors: 1, lang: "en", categories: [], custom: [], customOnly: false,
    hint: "letters", revealOnEject: true, revealSec: 10, drawSec: 65, voteSec: 35, nightSec: 20,
    resultSec: 11, turnSec: 10, laps: 2, maxRounds: 8, minPlayers: 3, maxPlayers: 30, ai: false, aiTheme: "",
    aiKind: "words", aiRecap: false, phrases: false, visibility: "live", blur: false, lastGuess: false,
  };
}

type RangeKey = keyof typeof SETTING_RANGES;
const NUMBERS: { key: RangeKey; label: string; unit?: string; hint?: string; group: "game" | "players" | "timing" }[] = [
  { key: "impostors", label: "Impostors", group: "game" },
  { key: "maxRounds", label: "Max rounds", group: "game" },
  { key: "minPlayers", label: "Min players", group: "players" },
  { key: "maxPlayers", label: "Max players", group: "players" },
  { key: "revealSec", label: "Reveal", unit: "s", group: "timing" },
  { key: "drawSec", label: "Drawing", unit: "s", group: "timing" },
  { key: "voteSec", label: "Voting", unit: "s", group: "timing" },
  { key: "nightSec", label: "Night", unit: "s", group: "timing" },
  { key: "resultSec", label: "Result", unit: "s", group: "timing" },
  { key: "turnSec", label: "Turn (One Canvas)", unit: "s", group: "timing" },
  { key: "laps", label: "Laps (One Canvas)", group: "timing" },
];

let uid = 0;
const nextId = (p: string): string => `${p}-${++uid}`;

export interface SettingsForm {
  el: HTMLElement;
  read(): Settings;
  set(s: Settings, categories?: CategoryInfo[]): void;
  readonly dirty: boolean;
  markClean(): void;
  setDisabled(d: boolean): void;
}

function selectField<T extends string>(label: string, options: [T, string][], onInput: () => void): { wrap: HTMLElement; el: HTMLSelectElement } {
  const id = nextId("sel");
  const el = h("select", { id, on: { change: onInput } }, options.map(([v, t]) => h("option", { value: v }, t)));
  return { wrap: h("div", { class: "field" }, h("label", { for: id }, label), el), el };
}

function checkField(label: string, onInput: () => void, hint?: string): { wrap: HTMLElement; el: HTMLInputElement } {
  return toggleRow(label, hint ? { hint, onChange: onInput } : { onChange: onInput });
}

/** Full Settings editor (all fields). `withCategories` false hides the category list (unknown before a room exists). */
export function settingsForm(withCategories = true): SettingsForm {
  let dirty = false;
  const touch = (): void => {
    dirty = true;
    root.dataset["dirty"] = "true";
  };
  let base = defaultSettings();

  const mode = selectField<Mode>("Mode", [["classic", "Classic"], ["onecanvas", "One Canvas"], ["twins", "Twins"], ["infection", "Infection"]], touch);
  const lang = selectField("Prompt language", [["en", "English"], ["ka", "Georgian"]], touch);
  const hint = selectField("Impostor hint", [["letters", "First letters"], ["lengths", "Word lengths"], ["category", "Category only"], ["clue", "AI clue (letters without AI)"]], touch);
  const reveal = checkField("Reveal role on eject", touch);

  const nums = new Map<RangeKey, HTMLInputElement>();
  const syncs: (() => void)[] = [];
  const numField = (n: (typeof NUMBERS)[number]): HTMLElement => {
    const id = nextId("num");
    const [min, max] = SETTING_RANGES[n.key];
    const st = stepper(n.unit ? { id, min, max, unit: n.unit, label: n.label, onInput: touch } : { id, min, max, label: n.label, onInput: touch });
    nums.set(n.key, st.el);
    syncs.push(st.sync);
    return h("div", { class: "field field--num" },
      h("label", { for: id }, n.label),
      st.wrap,
      h("small", { class: "field__hint" }, n.hint ? `${n.hint} · ${min}–${max}` : `${min}–${max}`));
  };
  const syncAll = (): void => syncs.forEach((f) => f());
  // min players <= max players: moving one past the other drags the other along
  const pairPlayers = (): void => {
    const minEl = nums.get("minPlayers");
    const maxEl = nums.get("maxPlayers");
    if (!minEl || !maxEl) return;
    const lo = Number(minEl.value);
    const hi = Number(maxEl.value);
    if (!Number.isFinite(lo) || !Number.isFinite(hi) || lo <= hi) return;
    if (document.activeElement === maxEl || maxEl.dataset["last"] === "1") minEl.value = String(hi);
    else maxEl.value = String(lo);
    syncAll();
  };

  const catBox = h("div", { class: "cats", role: "group", "aria-label": "Categories" });
  const catNote = h("small", { class: "field__hint" }, "None checked = every category of the prompt language.");
  let catIds: string[] = [];

  const customId = nextId("custom");
  const custom = h("textarea", { id: customId, rows: 5, spellcheck: "false", placeholder: "One prompt per line", on: { input: touch } });
  const customCount = h("small", { class: "field__hint" });
  const updateCount = (): void => {
    const n = custom.value.split("\n").map((s) => s.trim()).filter(Boolean).length;
    customCount.textContent = `${n} prompt${n === 1 ? "" : "s"} · max 500 lines, 80 characters each`;
  };
  custom.addEventListener("input", updateCount);
  const customOnly = checkField("Use only custom prompts", touch, "Needs at least 5 custom prompts.");
  const phrases = checkField("Allow phrases", touch, "Custom prompts may contain spaces (\u201ccat in a hat\u201d).");
  const ai = checkField("Generate prompts with AI", touch, "Falls back to the prompt packs if AI is unavailable.");
  const themeId = nextId("theme");
  const aiTheme = h("input", { id: themeId, type: "text", maxlength: 60, placeholder: "e.g. pirates, office life", on: { input: touch } });
  const aiKind = selectField<AIKind>("AI prompts", [["words", "Single words"], ["scenes", "Scenes (3\u20136 words)"]], touch);
  const aiRecap = checkField("AI match recap", touch, "Sends player names to DeepSeek at the end of the game.");

  // Players: one paired field, "min – max", two steppers
  const pairId = nextId("players");
  const pairSteppers = NUMBERS.filter((n) => n.group === "players").map((n) => {
    const [min, max] = SETTING_RANGES[n.key];
    const st = stepper({ id: nextId("num"), min, max, label: n.label, onInput: touch });
    st.el.setAttribute("aria-label", n.label);
    st.el.setAttribute("aria-describedby", `${pairId}-hint`);
    nums.set(n.key, st.el);
    syncs.push(st.sync);
    return st.wrap;
  });
  const [pmin, pmax] = SETTING_RANGES.minPlayers;
  const playersField = h("div", { class: "field field--players", role: "group", "aria-labelledby": pairId },
    h("span", { class: "field__label", id: pairId }, "Players"),
    h("div", { class: "pair" }, pairSteppers[0], h("span", { class: "pair__dash", "aria-hidden": "true" }), pairSteppers[1]),
    h("small", { class: "field__hint", id: `${pairId}-hint` }, `Min to start – max in the room · ${pmin}–${pmax}. Lowering the max never kicks anyone.`));
  for (const k of ["minPlayers", "maxPlayers"] as const) {
    const el = nums.get(k);
    el?.addEventListener("input", () => {
      for (const o of ["minPlayers", "maxPlayers"] as const) {
        const e = nums.get(o);
        if (e) e.dataset["last"] = o === k ? "1" : "";
      }
      pairPlayers();
    });
  }

  const root = h("div", { class: "settings" },
    h("fieldset", { class: "settings__group" }, h("legend", null, "Game"),
      h("div", { class: "grid-fields" }, mode.wrap, lang.wrap, hint.wrap,
        ...NUMBERS.filter((n) => n.group === "game").map(numField), playersField,
        h("div", { class: "field field--toggle" }, reveal.wrap))),
    h("fieldset", { class: "settings__group" }, h("legend", null, "Timing"),
      h("div", { class: "grid-fields grid-fields--tight" }, ...NUMBERS.filter((n) => n.group === "timing").map(numField))),
    h("fieldset", { class: "settings__group" }, h("legend", null, "Prompts"),
      withCategories ? h("div", { class: "field" }, h("span", { class: "field__label" }, "Categories"), catBox, catNote) : null,
      h("div", { class: "field" }, h("label", { for: customId }, "Custom prompts"), custom, customCount),
      customOnly.wrap,
      phrases.wrap,
      ai.wrap,
      h("div", { class: "field" }, h("label", { for: themeId }, "AI theme"), aiTheme),
      aiKind.wrap,
      aiRecap.wrap),
  );

  function renderCats(cats: CategoryInfo[], selected: string[]): void {
    catBox.replaceChildren();
    catIds = cats.map((c) => c.id);
    if (cats.length === 0) {
      catBox.appendChild(h("span", { class: "muted" }, "No categories reported for this language."));
      return;
    }
    for (const c of cats) {
      const id = nextId("cat");
      catBox.appendChild(h("label", { class: "cat", for: id },
        checkbox({ id, value: c.id, checked: selected.includes(c.id), on: { change: touch } }),
        h("span", null, c.name), h("span", { class: "cat__n" }, String(c.count))));
    }
  }

  const api: SettingsForm = {
    el: root,
    get dirty() { return dirty; },
    markClean() {
      dirty = false;
      delete root.dataset["dirty"];
    },
    set(s, categories) {
      base = { ...defaultSettings(), ...s };
      mode.el.value = s.mode;
      lang.el.value = s.lang;
      hint.el.value = s.hint;
      reveal.el.checked = s.revealOnEject;
      const def = defaultSettings();
      for (const [k, el] of nums) el.value = String(s[k] ?? def[k]);
      syncAll();
      if (withCategories && categories) renderCats(categories, s.categories);
      custom.value = s.custom.join("\n");
      updateCount();
      customOnly.el.checked = s.customOnly;
      phrases.el.checked = !!s.phrases;
      ai.el.checked = s.ai;
      aiTheme.value = s.aiTheme;
      aiKind.el.value = s.aiKind ?? "words";
      aiRecap.el.checked = !!s.aiRecap;
      api.markClean();
    },
    read() {
      const s: Settings = { ...base };
      s.mode = mode.el.value as Settings["mode"];
      s.lang = lang.el.value as Settings["lang"];
      s.hint = hint.el.value as Settings["hint"];
      s.revealOnEject = reveal.el.checked;
      for (const [k, el] of nums) {
        const [min, max] = SETTING_RANGES[k];
        const v = Math.round(Number(el.value));
        s[k] = Number.isFinite(v) ? Math.min(max, Math.max(min, v)) : base[k];
      }
      if (s.maxPlayers < s.minPlayers) s.maxPlayers = s.minPlayers;
      if (withCategories) {
        s.categories = [...catBox.querySelectorAll<HTMLInputElement>("input[type=checkbox]")]
          .filter((c) => c.checked && catIds.includes(c.value))
          .map((c) => c.value);
      }
      const seen = new Set<string>();
      s.custom = custom.value
        .split("\n")
        .map((l) => l.trim().replace(/\s+/g, " ").slice(0, 80))
        .filter((l) => l && !seen.has(l.toLowerCase()) && seen.add(l.toLowerCase()))
        .slice(0, 500);
      s.customOnly = customOnly.el.checked;
      s.phrases = phrases.el.checked;
      s.ai = ai.el.checked;
      s.aiTheme = aiTheme.value.trim().slice(0, 60);
      s.aiKind = aiKind.el.value as AIKind;
      s.aiRecap = aiRecap.el.checked;
      return s;
    },
    setDisabled(d) {
      for (const el of root.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement | HTMLButtonElement>("input,select,textarea,button")) el.disabled = d;
      if (!d) syncAll();
    },
  };
  api.set(base, []);
  return api;
}
