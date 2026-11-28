// Prompt packs: admin event packs. Generate ~40 English + ~40 Georgian words for a theme with
// the AI, review them (remove, add, rename), save. Saved packs show up as an "Event" category in
// every room's category picker (id "event-<id>"). List, rename, edit and delete them here.
import { api, ApiError, errorMessage } from "../api";
import { confirmDialog, fmtAgo, formDialog, h, icon, setText, toast, type View } from "../dom";

type Lang = "en" | "ka";
interface PackWords { words: string[]; twins: [string, string][] }
export interface EventPack {
  id: string; name: string; theme?: string; createdAt: number; updatedAt: number; en: PackWords; ka: PackWords;
}
interface PackDraft { theme: string; en: PackWords; ka: PackWords; failed?: Lang[] }

const MAX_NAME = 32;
const MAX_THEME = 60;
const MAX_WORD = 40;
const LANG_NAME: Record<Lang, string> = { en: "English", ka: "Georgian" };

function packError(err: unknown): string {
  if (err instanceof ApiError && err.code === "bad_name") return `Give the pack a name of 1–${MAX_NAME} characters.`;
  if (err instanceof ApiError && err.code === "rate_limited") return "Too many generations. Wait a minute, then try again.";
  if (err instanceof ApiError && err.code === "ai_unavailable") return "AI isn't available: set a DeepSeek key on the Server page first.";
  return errorMessage(err);
}

const clone = (w: PackWords | undefined): PackWords => ({ words: [...(w?.words ?? [])], twins: (w?.twins ?? []).map(([a, b]) => [a, b]) });

/** The review editor for one pack (a fresh draft or a saved pack). */
function editor(o: {
  title: string; name: string; theme: string; en: PackWords; ka: PackWords; note?: string;
  save(body: { name: string; theme: string; en: PackWords; ka: PackWords }): Promise<void>; close(): void;
}): HTMLElement {
  const data: Record<Lang, PackWords> = { en: clone(o.en), ka: clone(o.ka) };
  const name = h("input", { id: "pk-ed-name", type: "text", maxlength: MAX_NAME, autocomplete: "off", required: true, value: o.name });
  const theme = h("input", { id: "pk-ed-theme", type: "text", maxlength: MAX_THEME, autocomplete: "off", value: o.theme });

  const column = (lang: Lang): HTMLElement => {
    const count = h("span", { class: "muted small" });
    const list = h("ul", { class: "pk-words", "aria-label": `${LANG_NAME[lang]} words` });
    const pairs = h("ul", { class: "pk-words pk-words--pairs", "aria-label": `${LANG_NAME[lang]} twin pairs` });
    const pairsHead = h("h4", { class: "pk-sub" }, "Twin pairs");
    const input = h("input", { type: "text", autocomplete: "off", spellcheck: "false", lang, placeholder: lang === "ka" ? "სიტყვა, სიტყვა…" : "word, word…", "aria-label": `Add ${LANG_NAME[lang]} words` });
    const chip = (text: string, remove: () => void, label: string): HTMLElement =>
      h("li", { class: "pk-chip" }, h("span", { class: "pk-chip__t", lang }, text),
        h("button", { type: "button", class: "pk-chip__x", "aria-label": `Remove ${label}`, on: { click: remove } }, icon("close")));
    const render = (): void => {
      const d = data[lang];
      list.replaceChildren(...d.words.map((w, i) => chip(w, () => { d.words.splice(i, 1); render(); }, w)));
      pairs.replaceChildren(...d.twins.map(([a, b], i) => chip(`${a} / ${b}`, () => { d.twins.splice(i, 1); render(); }, `${a} / ${b}`)));
      pairs.hidden = pairsHead.hidden = d.twins.length === 0;
      setText(count, `${d.words.length} word${d.words.length === 1 ? "" : "s"}${d.twins.length ? ` · ${d.twins.length} pair${d.twins.length === 1 ? "" : "s"}` : ""}`);
    };
    const add = (): void => {
      const d = data[lang];
      const seen = new Set(d.words.map((w) => w.toLowerCase()));
      let skipped = 0;
      for (const raw of input.value.split(/[,\n]/)) {
        const w = raw.trim().replace(/\s+/g, " ");
        if (!w) continue;
        if ([...w].length > MAX_WORD || seen.has(w.toLowerCase())) {
          skipped++;
          continue;
        }
        seen.add(w.toLowerCase());
        d.words.push(w);
      }
      input.value = "";
      if (skipped) toast(`Skipped ${skipped}: repeated or longer than ${MAX_WORD} characters.`, "info");
      render();
      input.focus();
    };
    input.addEventListener("keydown", (e) => {
      if (e.key === "Enter") {
        e.preventDefault();
        add();
      }
    });
    render();
    return h("section", { class: "pk-col", "aria-label": LANG_NAME[lang] },
      h("div", { class: "panel__head" }, h("h3", null, LANG_NAME[lang]), count),
      list,
      h("div", { class: "pk-add" }, input, h("button", { type: "button", class: "btn btn--sm btn--soft", on: { click: add } }, icon("plus"), "Add")),
      pairsHead, pairs);
  };

  const saveBtn = h("button", { type: "submit", class: "btn btn--primary" }, "Save pack");
  const cancel = h("button", { type: "button", class: "btn btn--ghost", on: { click: () => o.close() } }, "Cancel");
  const form = h("form", { class: "form-stack pk-form" },
    h("div", { class: "grid-fields pk-meta" },
      h("div", { class: "field" }, h("label", { for: "pk-ed-name" }, "Pack name"), name,
        h("small", { class: "field__hint" }, `Shown to players as a category. Up to ${MAX_NAME} characters.`)),
      h("div", { class: "field" }, h("label", { for: "pk-ed-theme" }, "Theme (optional)"), theme)),
    o.note ? h("p", { class: "callout" }, o.note) : null,
    h("div", { class: "pk-cols" }, column("en"), column("ka")),
    h("p", { class: "note" }, "English rooms get the English words, Georgian rooms the Georgian ones. A language without words is left out of its rooms. Twin pairs are used in Twins mode."),
    h("div", { class: "form-actions" }, saveBtn, cancel));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!name.value.trim()) {
      toast(`Give the pack a name of 1–${MAX_NAME} characters.`, "error");
      name.focus();
      return;
    }
    if (data.en.words.length === 0 && data.ka.words.length === 0) {
      toast("Add at least one word in English or Georgian.", "error");
      return;
    }
    saveBtn.disabled = true;
    try {
      await o.save({ name: name.value.trim(), theme: theme.value.trim(), en: data.en, ka: data.ka });
    } catch (err) {
      toast(packError(err), "error");
    } finally {
      saveBtn.disabled = false;
    }
  });
  return h("section", { class: "panel", "aria-labelledby": "pk-ed-h" },
    h("div", { class: "panel__head" }, h("h2", { id: "pk-ed-h" }, o.title)), form);
}

export function packsView(): View {
  let alive = true;
  const status = h("span", { class: "muted small" }, "Loading…");
  const edSlot = h("div");
  const body = h("tbody");
  const empty = h("p", { class: "empty" }, "No prompt packs yet. Generate one above, for example for a holiday or a team event.");
  const table = h("table", { class: "table" },
    h("thead", null, h("tr", null, ["Name", "Id", "English", "Georgian", "Updated", ""].map((t) => h("th", { scope: "col" }, t)))),
    body);
  table.hidden = empty.hidden = true;

  const closeEditor = (): void => edSlot.replaceChildren();
  const openEditor = (el: HTMLElement): void => {
    edSlot.replaceChildren(el);
    el.scrollIntoView({ block: "start", behavior: "smooth" });
    el.querySelector<HTMLInputElement>("#pk-ed-name")?.focus({ preventScroll: true });
  };

  async function load(): Promise<void> {
    try {
      const r = await api<{ packs: EventPack[] }>("GET", "/packs");
      if (!alive) return;
      body.replaceChildren(...r.packs.map(row));
      table.hidden = r.packs.length === 0;
      empty.hidden = r.packs.length > 0;
      setText(status, `${r.packs.length} pack${r.packs.length === 1 ? "" : "s"}`);
    } catch (err) {
      setText(status, errorMessage(err));
    }
  }

  function row(p: EventPack): HTMLElement {
    const edit = h("button", { type: "button", class: "btn btn--sm btn--ghost" }, "Edit");
    edit.addEventListener("click", () => openEditor(editor({
      title: `Edit “${p.name}”`, name: p.name, theme: p.theme ?? "", en: p.en, ka: p.ka,
      close: closeEditor,
      save: async (b) => {
        await api<EventPack>("PUT", `/packs/${encodeURIComponent(p.id)}`, b);
        toast("Pack saved. Rooms see the change at once.", "ok");
        closeEditor();
        void load();
      },
    })));
    const rename = h("button", { type: "button", class: "btn btn--sm btn--ghost" }, "Rename");
    rename.addEventListener("click", async () => {
      const r = await formDialog({
        title: "Rename pack", confirm: "Rename",
        fields: [{ name: "name", label: "Pack name", value: p.name, maxLength: MAX_NAME, required: true, hint: "Rooms that picked this pack keep it." }],
      });
      if (!r) return;
      try {
        await api<EventPack>("PUT", `/packs/${encodeURIComponent(p.id)}`, { name: r["name"] ?? "" });
        toast("Pack renamed.", "ok");
        void load();
      } catch (err) {
        toast(packError(err), "error");
      }
    });
    const del = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Delete");
    del.addEventListener("click", async () => {
      if (!(await confirmDialog({ title: `Delete “${p.name}”?`, body: "It disappears from every room's categories. Games already running keep their words.", confirm: "Delete pack", danger: true }))) return;
      try {
        await api("DELETE", `/packs/${encodeURIComponent(p.id)}`);
        toast("Pack deleted.", "ok");
        void load();
      } catch (err) {
        toast(packError(err), "error");
      }
    });
    const n = (w: PackWords) => `${w.words.length}${w.twins.length ? ` + ${w.twins.length} pairs` : ""}`;
    return h("tr", null,
      h("td", null, h("strong", null, p.name), p.theme ? h("div", { class: "muted small" }, p.theme) : null),
      h("td", { class: "mono" }, `event-${p.id}`),
      h("td", null, n(p.en)),
      h("td", null, n(p.ka)),
      h("td", { class: "muted" }, fmtAgo(p.updatedAt)),
      h("td", { class: "actions-col" }, h("div", { class: "row-actions" }, edit, rename, del)));
  }

  // ---- generate ----
  const name = h("input", { id: "pk-name", type: "text", maxlength: MAX_NAME, autocomplete: "off", placeholder: "Halloween 2026" });
  const theme = h("input", { id: "pk-theme", type: "text", maxlength: MAX_THEME, autocomplete: "off", required: true, placeholder: "spooky Halloween night" });
  const genBtn = h("button", { type: "submit", class: "btn btn--primary" }, "Generate");
  const blank = h("button", { type: "button", class: "btn btn--ghost" }, icon("plus"), "Start empty");
  const genStatus = h("span", { class: "muted small", "aria-live": "polite" });
  const form = h("form", { class: "grid-fields pk-gen" },
    h("div", { class: "field" }, h("label", { for: "pk-name" }, "Pack name"), name),
    h("div", { class: "field" }, h("label", { for: "pk-theme" }, "Theme"), theme,
      h("small", { class: "field__hint" }, "The AI makes about 40 English and 40 Georgian words, plus up to 10 twin pairs each. Uses 2 AI calls.")),
    h("div", { class: "field field--end" }, h("div", { class: "row" }, genBtn, blank)));
  const create = (title: string, d: { theme: string; en: PackWords; ka: PackWords }, note?: string): void =>
    openEditor(editor({
      title, name: name.value.trim() || d.theme, theme: d.theme, en: d.en, ka: d.ka, ...(note ? { note } : {}),
      close: closeEditor,
      save: async (b) => {
        const p = await api<EventPack>("POST", "/packs", b);
        toast(`“${p.name}” saved. It now shows in every room's categories.`, "ok");
        closeEditor();
        name.value = theme.value = "";
        void load();
      },
    }));
  blank.addEventListener("click", () => create("New pack", { theme: theme.value.trim(), en: { words: [], twins: [] }, ka: { words: [], twins: [] } }));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!theme.value.trim()) {
      theme.focus();
      return;
    }
    genBtn.disabled = blank.disabled = true;
    setText(genStatus, "Generating… this can take up to half a minute.");
    try {
      const d = await api<PackDraft>("POST", "/packs/generate", { theme: theme.value.trim() });
      if (!alive) return;
      const failed = (d.failed ?? []).map((l) => LANG_NAME[l]);
      create("Review the new pack", d, failed.length
        ? `The ${failed.join(" and ")} words couldn't be generated. Add them by hand or generate again.`
        : "Remove anything that doesn't fit, add your own words, then save.");
      setText(genStatus, "");
    } catch (err) {
      setText(genStatus, packError(err));
    } finally {
      genBtn.disabled = blank.disabled = false;
    }
  });

  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Prompt packs"),
      h("button", { type: "button", class: "btn btn--ghost", on: { click: () => void load() } }, icon("refresh"), "Refresh")),
    h("section", { class: "panel", "aria-labelledby": "pk-gen-h" },
      h("div", { class: "panel__head" }, h("h2", { id: "pk-gen-h" }, "Make an event pack"), genStatus),
      h("p", { class: "note" }, "Event packs are extra word sets for a theme. They appear in every room's category picker with an “Event” tag, next to the built-in categories."),
      form),
    edSlot,
    h("section", { class: "panel" }, h("div", { class: "panel__head" }, h("h2", null, "Saved packs"), status), table, empty));
  void load();
  return { el, destroy() { alive = false; } };
}
