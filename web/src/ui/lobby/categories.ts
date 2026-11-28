// Categories: one compact row ("All (14)" / "Animals, Food, Sport +2") that opens a sheet
// (modal <dialog>: focus stays inside, Esc and a backdrop click close it; a bottom sheet on phones).
// Same data and messages as before: [] means "all", otherwise the chosen ids.
import type { RoomView } from "../../net/types";
import { h, setText } from "../dom";
import { icon } from "../icons";
import { formatNum, t, tn } from "../../i18n";
import { glyph } from "./glyphs";

type Cat = RoomView["categories"][number];

let uid = 0;

export class CategoryPicker {
  readonly el: HTMLElement;
  private btn: HTMLButtonElement;
  private btnText: HTMLElement;
  private btnWords: HTMLElement;
  private dialog: HTMLDialogElement;
  private list: HTMLElement;
  private total: HTMLElement;
  private warn: HTMLElement;
  private boxes = new Map<string, HTMLInputElement>();
  private cats: Cat[] = [];
  private catKey = "";
  /** ids ticked in the sheet; equal to every id when the setting is "all" */
  private picked = new Set<string>();

  constructor(private onChange: (ids: string[]) => void) {
    const hid = `cats-h-${++uid}`;
    const lid = `cats-l-${uid}`;
    this.btnText = h("span", { class: "cats-val" });
    this.btnWords = h("span", { class: "cats-words" });
    this.btn = h(
      "button",
      { class: "cats-btn", type: "button", "aria-haspopup": "dialog", "aria-describedby": lid },
      glyph("tag", "icon cats-ico"),
      this.btnText,
      this.btnWords,
      glyph("chevron", "icon cats-chev"),
    );
    this.el = h("div", { class: "cats-row" }, h("span", { class: "field-label", id: lid, text: t("set.categories") }), this.btn);

    const close = h("button", { class: "btn btn--icon btn--quiet cats-x", type: "button", "aria-label": t("set.close") }, icon("close"));
    const all = h("button", { class: "btn btn--soft btn--small", type: "button" }, h("span", { text: t("set.categoriesAll") }));
    const none = h("button", { class: "btn btn--ghost btn--small", type: "button" }, h("span", { text: t("set.categoriesNone") }));
    const done = h("button", { class: "btn btn--accent cats-done", type: "button" }, h("span", { text: t("set.done") }));
    this.list = h("div", { class: "cats-list", role: "group", "aria-labelledby": hid });
    this.total = h("span", { class: "cats-total", "aria-live": "polite" });
    this.warn = h("p", { class: "cats-warn", hidden: true, text: t("set.categoriesPickOne") });
    this.dialog = h(
      "dialog",
      { class: "cats-sheet", "aria-labelledby": hid },
      h(
        "div",
        { class: "cats-in" },
        h("div", { class: "cats-head" }, h("h3", { class: "cats-h", id: hid, text: t("set.categoriesPick") }), close),
        h("div", { class: "cats-tools" }, all, none, this.total),
        this.list,
        h("div", { class: "cats-foot" }, this.warn, done),
      ),
    );

    this.btn.addEventListener("click", () => this.open());
    close.addEventListener("click", () => this.dialog.close());
    done.addEventListener("click", () => this.dialog.close());
    all.addEventListener("click", () => this.apply(new Set(this.cats.map((c) => c.id))));
    none.addEventListener("click", () => this.apply(new Set()));
    // a click on the backdrop lands on the <dialog> itself (the content box fills it)
    this.dialog.addEventListener("click", (e) => {
      if (e.target === this.dialog) this.dialog.close();
    });
    // closing with nothing ticked falls back to "all" (an empty list means "all" on the wire)
    this.dialog.addEventListener("close", () => {
      if (this.picked.size === 0) this.apply(new Set(this.cats.map((c) => c.id)));
      this.btn.focus();
    });
    this.el.append(this.dialog);
  }

  private open(): void {
    if (this.dialog.open) return;
    this.dialog.showModal();
    // focus the first ticked box (or the first box) instead of the close button
    const first = [...this.boxes.values()].find((b) => b.checked) ?? this.boxes.values().next().value;
    first?.focus();
  }

  /** Commit a new ticked set: send it (unless empty) and redraw. */
  private apply(next: Set<string>): void {
    this.picked = next;
    this.paint();
    if (next.size === 0) return; // wait for at least one before telling the server
    this.onChange(next.size === this.cats.length ? [] : this.cats.filter((c) => next.has(c.id)).map((c) => c.id));
  }

  update(room: RoomView, selected: string[]): void {
    const key = room.categories.map((c) => `${c.id}:${c.name}:${c.count}:${c.event ? 1 : 0}`).join("|");
    if (key !== this.catKey) {
      this.catKey = key;
      this.cats = room.categories;
      this.build();
    }
    // while the sheet is open with nothing ticked, the local "none" wins over the echo
    if (this.dialog.open && this.picked.size === 0) return;
    this.picked = new Set(selected.length === 0 ? this.cats.map((c) => c.id) : selected.filter((id) => this.cats.some((c) => c.id === id)));
    this.paint();
  }

  private build(): void {
    this.boxes.clear();
    const rows = this.cats.map((c) => {
      const input = h("input", { class: "check-input cat-input", type: "checkbox", value: c.id });
      input.addEventListener("change", () => {
        const next = new Set(this.picked);
        if (input.checked) next.add(c.id);
        else next.delete(c.id);
        this.apply(next);
      });
      this.boxes.set(c.id, input);
      return h(
        "label",
        { class: "cat-opt" },
        input,
        h("span", { class: "cat-name", text: c.name }),
        // admin event packs (special word sets for an event) get a small tag
        c.event ? h("span", { class: "cat-tag", text: t("set.categoryEvent") }) : null,
        h("span", { class: "cat-n", text: formatNum(c.count) }),
      );
    });
    this.list.replaceChildren(...rows);
  }

  private paint(): void {
    const all = this.cats.length > 0 && this.picked.size === this.cats.length;
    for (const [id, b] of this.boxes) b.checked = this.picked.has(id);
    const words = this.cats.reduce((n, c) => n + (this.picked.has(c.id) ? c.count : 0), 0);
    setText(this.total, tn("count.prompts", words));
    this.warn.hidden = this.picked.size > 0;
    this.dialog.classList.toggle("is-none", this.picked.size === 0);

    // closed row: "All (14)" or up to three names, then "+N"
    if (all || this.picked.size === 0) {
      setText(this.btnText, t("set.categoriesAllN", { n: formatNum(this.cats.length) }));
    } else {
      const names = this.cats.filter((c) => this.picked.has(c.id)).map((c) => c.name);
      const shown = names.slice(0, 3).join(", ");
      setText(this.btnText, names.length > 3 ? `${shown} +${formatNum(names.length - 3)}` : shown);
    }
    const total = all || this.picked.size === 0 ? this.cats.reduce((n, c) => n + c.count, 0) : words;
    setText(this.btnWords, tn("count.prompts", total));
  }

  destroy(): void {
    if (this.dialog.open) this.dialog.close();
  }
}
