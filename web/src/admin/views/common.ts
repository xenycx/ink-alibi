import type { CategoryInfo, Mode, Phase, Settings } from "../../net/types";
import { SETTING_RANGES } from "../../net/types";
import { h } from "../dom";

export const PHASE_LABEL: Record<Phase, string> = {
  lobby: "Lobby", reveal: "Reveal", drawing: "Drawing", voting: "Voting",
  result: "Result", night: "Night", gameover: "Game over",
};
export const MODE_LABEL: Record<Mode, string> = {
  classic: "Classic", onecanvas: "One Canvas", twins: "Twins", infection: "Infection",
};
export const IN_GAME: readonly Phase[] = ["reveal", "drawing", "voting", "result", "night"];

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
    hint: "letters", revealOnEject: true, revealSec: 5, drawSec: 60, voteSec: 30, nightSec: 15,
    resultSec: 6, turnSec: 5, laps: 2, maxRounds: 8, ai: false, aiTheme: "",
  };
}

type RangeKey = keyof typeof SETTING_RANGES;
const NUMBERS: { key: RangeKey; label: string; unit?: string; group: "game" | "timing" }[] = [
  { key: "impostors", label: "Impostors", group: "game" },
  { key: "maxRounds", label: "Max rounds", group: "game" },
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
  const id = nextId("chk");
  const el = h("input", { id, type: "checkbox", on: { change: onInput } });
  return {
    wrap: h("div", { class: "check" }, el, h("label", { for: id }, label), hint ? h("small", { class: "field__hint" }, hint) : null),
    el,
  };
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
  const hint = selectField("Impostor hint", [["letters", "First letters"], ["lengths", "Word lengths"], ["category", "Category only"]], touch);
  const reveal = checkField("Reveal role on eject", touch);

  const nums = new Map<RangeKey, HTMLInputElement>();
  const numField = (n: (typeof NUMBERS)[number]): HTMLElement => {
    const id = nextId("num");
    const [min, max] = SETTING_RANGES[n.key];
    const el = h("input", { id, type: "number", min, max, step: 1, inputmode: "numeric", required: true, on: { input: touch } });
    nums.set(n.key, el);
    return h("div", { class: "field field--num" },
      h("label", { for: id }, n.label),
      h("div", { class: "num" }, el, n.unit ? h("span", { class: "num__unit" }, n.unit) : null),
      h("small", { class: "field__hint" }, `${min}–${max}`));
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
  const ai = checkField("Generate prompts with AI", touch, "Falls back to the prompt packs if AI is unavailable.");
  const themeId = nextId("theme");
  const aiTheme = h("input", { id: themeId, type: "text", maxlength: 60, placeholder: "e.g. pirates, office life", on: { input: touch } });

  const root = h("div", { class: "settings" },
    h("fieldset", { class: "settings__group" }, h("legend", null, "Game"),
      h("div", { class: "grid-fields" }, mode.wrap, lang.wrap, hint.wrap,
        ...NUMBERS.filter((n) => n.group === "game").map(numField)),
      reveal.wrap),
    h("fieldset", { class: "settings__group" }, h("legend", null, "Timing"),
      h("div", { class: "grid-fields grid-fields--tight" }, ...NUMBERS.filter((n) => n.group === "timing").map(numField))),
    h("fieldset", { class: "settings__group" }, h("legend", null, "Prompts"),
      withCategories ? h("div", { class: "field" }, h("span", { class: "field__label" }, "Categories"), catBox, catNote) : null,
      h("div", { class: "field" }, h("label", { for: customId }, "Custom prompts"), custom, customCount),
      customOnly.wrap,
      ai.wrap,
      h("div", { class: "field" }, h("label", { for: themeId }, "AI theme"), aiTheme)),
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
        h("input", { id, type: "checkbox", value: c.id, checked: selected.includes(c.id), on: { change: touch } }),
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
      base = { ...s };
      mode.el.value = s.mode;
      lang.el.value = s.lang;
      hint.el.value = s.hint;
      reveal.el.checked = s.revealOnEject;
      for (const [k, el] of nums) el.value = String(s[k]);
      if (withCategories && categories) renderCats(categories, s.categories);
      custom.value = s.custom.join("\n");
      updateCount();
      customOnly.el.checked = s.customOnly;
      ai.el.checked = s.ai;
      aiTheme.value = s.aiTheme;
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
      if (withCategories) {
        s.categories = [...catBox.querySelectorAll<HTMLInputElement>("input[type=checkbox]")]
          .filter((c) => c.checked && catIds.includes(c.value))
          .map((c) => c.value);
      }
      const seen = new Set<string>();
      s.custom = custom.value
        .split("\n")
        .map((l) => l.trim().slice(0, 80))
        .filter((l) => l && !seen.has(l.toLowerCase()) && seen.add(l.toLowerCase()))
        .slice(0, 500);
      s.customOnly = customOnly.el.checked;
      s.ai = ai.el.checked;
      s.aiTheme = aiTheme.value.trim().slice(0, 60);
      return s;
    },
    setDisabled(d) {
      for (const el of root.querySelectorAll<HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement>("input,select,textarea")) el.disabled = d;
    },
  };
  api.set(base, []);
  return api;
}
