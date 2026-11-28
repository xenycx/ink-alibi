// "Your own words" as a chip editor. Type + Enter (or a comma), or paste a list; every word is a
// removable chip. Rules match the server: ONE word each (no spaces), 1–80 characters, no
// case-insensitive duplicates, 500 max. A typed entry with a space is refused with a gentle note
// (it stays in the field to fix); a pasted list is split on newlines, commas and spaces.
// With the host's "phrases" setting on, entries may contain spaces and a pasted list is split on
// newlines and commas only.
// AI helpers (host, lobby, when the server offers them): "Suggest more like these" merges new
// words through the normal add path; "Translate to …" replaces the list after a tap-again confirm.
import { confirmTwice, h, setText } from "../dom";
import { icon } from "../icons";
import { formatNum, t } from "../../i18n";
import type { Lang, RoomView } from "../../net/types";
import type { Ctx } from "../ctx";
import { glyph } from "./glyphs";
import { deckBar } from "./decks";

export const MAX_WORDS = 500;
export const MAX_WORD_LEN = 80;

let uid = 0;

const norm = (w: string) => w.trim().replace(/\s+/g, " ");
const oneWord = (w: string) => !/\s/.test(w);
/** Pasted lists: every newline, comma or (without phrases) space separates two entries. */
const splitList = (text: string, phrases: boolean) => text.split(phrases ? /[,\n]+/ : /[,\s]+/);
const len = (w: string) => [...w].length;

/** Server limit of one AI helper request. */
export const AI_MAX_WORDS = 100;
const AI_TIMEOUT_MS = 65_000; // server allows 60 s

/** Language of a word list by its letters: mostly Georgian ⇒ "ka". */
function listLang(words: string[]): Lang {
  let ka = 0;
  let latin = 0;
  for (const ch of words.join("")) {
    if (/[\u10A0-\u10FF\u1C90-\u1CBF\u2D00-\u2D2F]/.test(ch)) ka++;
    else if (/[A-Za-z\u00C0-\u024F]/.test(ch)) latin++;
  }
  return ka > latin ? "ka" : "en";
}

export class WordEditor {
  readonly el: HTMLElement;
  readonly input: HTMLInputElement;
  private words: string[] = [];
  private chips: HTMLUListElement;
  private count: HTMLElement;
  private msg: HTMLElement;
  private empty: HTMLElement;
  private clearBtn: HTMLButtonElement;
  private live: HTMLElement;
  private fresh = new Set<string>();
  private phrases = false;
  // AI helpers (attachAI)
  private ai: { ctx: Ctx; row: HTMLElement; suggest: HTMLButtonElement; translate: HTMLButtonElement; translateText: HTMLElement;
    status: HTMLElement; disarm: () => void; offs: (() => void)[] } | undefined;
  private aiBusy: "suggest" | "translate" | null = null;
  private aiTimer: ReturnType<typeof setTimeout> | undefined;
  private aiUsable = false;
  private aiSlot = h("div", { class: "words-ai-slot" });

  /** onChange(list, now): now = flush immediately (removals, clear) instead of debounced. */
  constructor(private onChange: (list: string[], now: boolean) => void, extra: HTMLElement) {
    const id = `words-${++uid}`;
    this.input = h("input", {
      class: "field words-input",
      id,
      type: "text",
      enterkeyhint: "done",
      autocomplete: "off",
      spellcheck: "false",
      placeholder: t("set.customInput"),
      "aria-describedby": `${id}-msg ${id}-count`,
    });
    const add = h("button", { class: "btn btn--soft words-add", type: "button", "aria-label": t("set.customAdd") }, glyph("plus"), h("span", { class: "words-add-t", text: t("set.customAdd") }));
    this.count = h("span", { class: "words-count", id: `${id}-count` });
    this.msg = h("p", { class: "words-msg", id: `${id}-msg`, "aria-live": "polite" });
    this.live = h("span", { class: "sr-only", "aria-live": "polite" });
    this.chips = h("ul", { class: "words-chips", "aria-label": t("set.custom") });
    this.clearBtn = h("button", { class: "btn btn--quiet btn--small words-clear", type: "button" }, h("span", { text: t("set.customClear") }));
    confirmTwice(this.clearBtn, () => t("set.customClearConfirm"), () => {
      this.words = [];
      this.render();
      this.say(t("set.customCleared"));
      this.onChange([], true);
      this.input.focus();
    });

    const example = h("button", { class: "words-example", type: "button" }, glyph("plus"), h("span", { text: t("set.customExampleWord") }));
    example.addEventListener("click", () => {
      this.addMany([t("set.customExampleWord")]);
      this.input.focus();
    });
    this.empty = h(
      "div",
      { class: "words-empty" },
      h("p", { class: "words-hint", text: t("set.customHint") }),
      h("p", { class: "words-try" }, h("span", { text: t("set.customExample") }), example),
    );

    this.input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        this.commitInput();
      } else if (e.key === "Backspace" && this.input.value === "" && this.words.length) {
        e.preventDefault();
        this.remove(this.words.length - 1, false);
      }
    });
    // phones often have no Enter in reach: a typed comma also commits
    this.input.addEventListener("input", () => {
      if (/[,\n]/.test(this.input.value)) {
        const parts = this.input.value.split(/[,\n]/);
        const rest = parts.pop() ?? "";
        this.addMany(parts);
        // a refused phrase goes back into the field so it can be fixed, not lost
        const refused = this.phrases ? [] : parts.map(norm).filter((w) => w && !oneWord(w));
        this.input.value = refused.length ? refused.join(" ") : rest;
      } else if (this.msg.textContent) this.setMsg("");
    });
    this.input.addEventListener("paste", (e) => {
      const text = e.clipboardData?.getData("text") ?? "";
      if (!(this.phrases ? /[,\n]/ : /[,\s]/).test(text.trim())) return; // a single entry pastes normally
      e.preventDefault();
      this.addMany(splitList(this.input.value + text, this.phrases));
      this.input.value = "";
    });
    add.addEventListener("click", () => {
      this.commitInput();
      this.input.focus();
    });

    this.el = h(
      "section",
      { class: "words", "aria-labelledby": `${id}-h` },
      h(
        "div",
        { class: "words-head" },
        h("label", { class: "words-h", id: `${id}-h`, for: id }, glyph("words", "icon words-ico"), h("span", { text: t("set.custom") })),
        // count + Clear travel together: on a narrow card they wrap as one row under the title
        h("div", { class: "words-meta" }, this.count, this.clearBtn),
      ),
      h("div", { class: "words-entry" }, this.input, add),
      this.msg,
      this.empty,
      this.chips,
      this.aiSlot,
      extra,
      deckBar(
        () => [...this.words],
        (words) => {
          this.set(words);
          this.onChange([...this.words], true);
        },
      ),
      this.live,
    );
    this.render();
  }

  list(): string[] {
    return this.words;
  }

  /** Adds the AI helper buttons (host only). Call updateAI with every room state. */
  attachAI(ctx: Ctx): void {
    if (this.ai) return;
    const suggest = h("button", { class: "btn btn--soft btn--small words-ai-btn", type: "button" }, icon("spark"), h("span", { text: t("set.aiSuggest") }));
    const translateText = h("span");
    const translate = h("button", { class: "btn btn--ghost btn--small words-ai-btn", type: "button" }, icon("globe"), translateText);
    const status = h("p", { class: "words-ai-status", "aria-live": "polite" });
    const row = h("div", { class: "words-ai", role: "group", "aria-label": t("set.aiHelpers") }, suggest, translate, status);
    suggest.addEventListener("click", () => this.askAI("suggest"));
    const disarm = confirmTwice(translate, () => t("set.aiTranslateConfirm"), () => this.askAI("translate"));
    const offs = [
      ctx.onAIWords((m) => {
        if (!this.aiBusy || m.action !== this.aiBusy) return;
        this.setAIBusy(null);
        if (m.action === "suggest") {
          if (!this.addMany(m.words)) this.setMsg(t("set.aiSuggestedNone"));
          else this.onChange([...this.words], true);
          return;
        }
        if (m.words.length === 0) return;
        const before = this.words;
        this.words = [];
        if (this.addMany(m.words)) {
          this.onChange([...this.words], true);
          this.say(t("set.aiTranslated"));
        } else this.words = before;
        this.render();
      }),
      ctx.onError(() => {
        if (this.aiBusy) this.setAIBusy(null); // the error itself is toasted by the app
      }),
    ];
    this.ai = { ctx, row, suggest, translate, translateText, status, disarm, offs };
    this.aiSlot.append(row);
    this.paintAI();
  }

  /** Shows the helpers only when the server offers them (lobby, AI on, admin switch on). */
  updateAI(room: RoomView): void {
    this.aiUsable = room.phase === "lobby" && !!room.ai.features?.helpers;
    this.paintAI();
  }

  private askAI(action: "suggest" | "translate"): void {
    const ai = this.ai;
    if (!ai || this.aiBusy || this.words.length === 0) return;
    const from = listLang(this.words);
    if (action === "translate") {
      if (this.words.length > AI_MAX_WORDS) return;
      ai.ctx.send({ t: "aiwords", action, words: [...this.words], lang: from === "ka" ? "en" : "ka" });
    } else {
      ai.ctx.send({ t: "aiwords", action, words: this.words.slice(-AI_MAX_WORDS), lang: from });
    }
    this.setAIBusy(action);
  }

  private setAIBusy(action: "suggest" | "translate" | null): void {
    this.aiBusy = action;
    clearTimeout(this.aiTimer);
    if (action) this.aiTimer = setTimeout(() => this.setAIBusy(null), AI_TIMEOUT_MS);
    this.paintAI();
  }

  private paintAI(): void {
    const ai = this.ai;
    if (!ai) return;
    const n = this.words.length;
    ai.row.hidden = !this.aiUsable || n === 0;
    const busy = this.aiBusy !== null;
    ai.suggest.disabled = busy;
    ai.translate.disabled = busy || n > AI_MAX_WORDS;
    ai.translate.title = n > AI_MAX_WORDS ? t("set.aiTranslateTooMany") : "";
    if (!ai.translate.classList.contains("is-armed")) {
      setText(ai.translateText, t(listLang(this.words) === "ka" ? "set.aiTranslateEn" : "set.aiTranslateKa"));
    }
    ai.row.classList.toggle("is-busy", busy);
    setText(ai.status, busy ? t("set.aiWorking") : n > AI_MAX_WORDS ? t("set.aiTranslateTooMany") : "");
  }

  destroy(): void {
    clearTimeout(this.aiTimer);
    this.ai?.disarm();
    this.ai?.offs.forEach((f) => f());
  }

  /** Host setting: entries may be phrases (contain spaces). */
  setPhrases(on: boolean): void {
    if (on === this.phrases) return;
    this.phrases = on;
    this.input.placeholder = t(on ? "set.customInputPhrase" : "set.customInput");
  }

  /** Server echo. Leaves the editor alone while the user is typing in it. */
  set(list: string[]): void {
    if (list.join("\n") === this.words.join("\n")) return;
    this.words = [...list];
    this.fresh.clear();
    this.render();
  }

  private commitInput(): void {
    const v = this.input.value;
    if (!norm(v)) return;
    if (this.addMany([v])) this.input.value = "";
  }

  /** Adds every valid word; returns true when at least one went in (or all were skipped quietly). */
  private addMany(raw: string[]): boolean {
    const seen = new Set(this.words.map((w) => w.toLowerCase()));
    let added = 0;
    let dup = 0;
    let long = 0;
    let full = 0;
    let multi = 0;
    for (const r of raw) {
      const w = norm(r);
      if (!w) continue;
      if (!this.phrases && !oneWord(w)) {
        multi++;
        continue;
      }
      if (len(w) > MAX_WORD_LEN) {
        long++;
        continue;
      }
      const k = w.toLowerCase();
      if (seen.has(k)) {
        dup++;
        continue;
      }
      if (this.words.length >= MAX_WORDS) {
        full++;
        continue;
      }
      seen.add(k);
      this.words.push(w);
      this.fresh.add(w);
      added++;
    }
    const skipped = dup + long + full + multi;
    if (skipped === 0) this.setMsg("");
    else if (added === 0 && skipped === 1)
      this.setMsg(t(full ? "set.customFull" : multi ? "set.customOneWord" : long ? "set.customLong" : "set.customDup"), true);
    else if (full) this.setMsg(t("set.customFull"), true);
    else this.setMsg(t("set.customSkipped", { added: formatNum(added), skipped: formatNum(skipped) }), true);
    if (added) {
      this.render();
      if (added > 1) this.say(t("set.customAdded", { n: formatNum(added) }));
      this.onChange([...this.words], false);
    }
    return added > 0;
  }

  private remove(i: number, focusNext: boolean): void {
    const [w] = this.words.splice(i, 1);
    if (w === undefined) return;
    this.render();
    this.say(t("set.customRemoved", { word: w }));
    this.onChange([...this.words], true);
    if (focusNext) {
      const xs = this.chips.querySelectorAll<HTMLButtonElement>(".wchip-x");
      (xs[Math.min(i, xs.length - 1)] ?? this.input).focus();
    }
  }

  private render(): void {
    const items = this.words.map((w, i) => {
      const x = h("button", { class: "wchip-x", type: "button", "aria-label": t("set.customRemove", { word: w }) }, icon("close"));
      x.addEventListener("click", () => this.remove(i, true));
      return h("li", { class: this.fresh.has(w) ? "wchip pop-in" : "wchip" }, h("span", { class: "wchip-text", text: w, title: w }), x);
    });
    this.fresh.clear();
    this.chips.replaceChildren(...items);
    const n = this.words.length;
    this.chips.hidden = n === 0;
    this.empty.hidden = n > 0;
    this.clearBtn.hidden = n === 0;
    setText(this.count, `${formatNum(n)} / ${formatNum(MAX_WORDS)}`);
    this.count.classList.toggle("is-full", n >= MAX_WORDS);
    this.paintAI();
  }

  private setMsg(text: string, warn = false): void {
    setText(this.msg, text);
    this.msg.classList.toggle("is-warn", warn);
    this.input.setAttribute("aria-invalid", String(warn && !!text));
  }

  private say(text: string): void {
    this.live.textContent = "";
    requestAnimationFrame(() => (this.live.textContent = text));
  }
}
