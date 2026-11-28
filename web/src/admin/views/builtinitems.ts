// Built-in shop items: reprice, change rarity or retire any item that ships with the game.
// Free defaults and earned badges are not listed (the server refuses them). Lives on the
// Economy page under the custom item maker.
import { api, errorMessage } from "../api";
import { h, setText, toast } from "../dom";

type Currency = "ink" | "nib";
interface Listing { price: number; currency: Currency; rarity: string; hidden: boolean }
interface BuiltinItem {
  id: string; slot: string; price: number; currency: Currency; rarity: string; hidden?: boolean;
  default: Listing; overridden: boolean;
}

const RARITIES = ["common", "rare", "epic", "legendary"] as const;
const SLOT_LABEL: Record<string, string> = {
  paper: "Paper", pen: "Pen tip", palette: "Palette", frame: "Frame", fx: "Elimination effect",
  stickers: "Sticker pack", theme: "Room theme", deckslot: "Word-deck slot",
};
const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
/** "palette.neon" → "Neon", "deckslot.3" → "Slot 3". */
const nameOf = (id: string) => {
  const tail = id.slice(id.indexOf(".") + 1);
  return /^\d+$/.test(tail) ? `Slot ${tail}` : cap(tail.replace(/[-_]/g, " "));
};
const priceText = (l: { price: number; currency: Currency }) =>
  `${l.price.toLocaleString("en")} ${l.currency === "nib" ? "Nibs" : "Ink"}`;

export function builtinItemsPanel(): { el: HTMLElement; load(): Promise<void> } {
  const status = h("span", { class: "tag tag--muted" }, "Loading…");
  const filter = h("select", { "aria-label": "Show" },
    h("option", { value: "all" }, "All items"),
    h("option", { value: "changed" }, "Changed only"),
    h("option", { value: "retired" }, "Retired only"));
  const body = h("tbody");
  const table = h("table", { class: "table bi-table" },
    h("thead", null, h("tr", null,
      h("th", { scope: "col" }, "Item"),
      h("th", { scope: "col", class: "num-col" }, "Price"),
      h("th", { scope: "col" }, "Currency"),
      h("th", { scope: "col" }, "Rarity"),
      h("th", { scope: "col" }, "In shop"),
      h("th", { scope: "col" }, ""))),
    body);
  let items: BuiltinItem[] = [];

  function row(it: BuiltinItem): HTMLTableRowElement {
    const price = h("input", { type: "number", min: 1, max: 100000, step: 1, value: String(it.price), class: "bi-price", "aria-label": `Price of ${it.id}` });
    const cur = h("select", { "aria-label": `Currency of ${it.id}` },
      h("option", { value: "ink", selected: it.currency === "ink" }, "Ink"),
      h("option", { value: "nib", selected: it.currency === "nib" }, "Nibs"));
    const rar = h("select", { "aria-label": `Rarity of ${it.id}` },
      ...RARITIES.map((r) => h("option", { value: r, selected: it.rarity === r }, cap(r))));
    const shop = h("input", { type: "checkbox", checked: !it.hidden, "aria-label": `${it.id} in shop` });
    const save = h("button", { type: "button", class: "btn btn--primary btn--sm", disabled: true }, "Save");
    const reset = h("button", { type: "button", class: "btn btn--ghost btn--sm", hidden: !it.overridden, title: `Default: ${priceText(it.default)}, ${it.default.rarity}` }, "Reset");
    const dirty = () => {
      const changed = Number(price.value) !== it.price || cur.value !== it.currency || rar.value !== it.rarity || shop.checked === !!it.hidden;
      save.disabled = !changed;
    };
    for (const el of [price, cur, rar, shop]) {
      el.addEventListener("input", dirty);
      el.addEventListener("change", dirty);
    }

    async function send(method: "PUT" | "DELETE", payload?: Listing): Promise<void> {
      save.disabled = reset.disabled = true;
      try {
        const next = await api<BuiltinItem>(method, `/economy/builtin/${encodeURIComponent(it.id)}`, payload);
        items = items.map((x) => (x.id === next.id ? next : x));
        paint();
        toast(method === "DELETE" ? `${nameOf(it.id)} reset to default.` : `${nameOf(it.id)} saved.`, "ok");
      } catch (err) {
        toast(errorMessage(err), "error");
        reset.disabled = false;
        dirty();
      }
    }
    save.addEventListener("click", () => void send("PUT", {
      price: Math.round(Number(price.value)), currency: cur.value as Currency, rarity: rar.value, hidden: !shop.checked,
    }));
    reset.addEventListener("click", () => void send("DELETE"));

    return h("tr", { class: it.hidden ? "is-retired" : "" },
      h("td", null,
        h("div", { class: "bi-name" }, h("strong", null, nameOf(it.id)),
          it.overridden ? h("span", { class: "tag tag--warn" }, "Changed") : null,
          it.hidden ? h("span", { class: "tag tag--muted" }, "Retired") : null),
        h("span", { class: "small mono" }, it.id)),
      h("td", { class: "num-col" }, price),
      h("td", null, cur),
      h("td", null, rar),
      h("td", null, shop),
      h("td", null, h("div", { class: "row-actions" }, save, reset)));
  }

  function paint(): void {
    const f = filter.value;
    const shown = items.filter((it) => f === "all" || (f === "changed" ? it.overridden : it.hidden));
    const rows: HTMLElement[] = [];
    let slot = "";
    for (const it of shown) {
      if (it.slot !== slot) {
        slot = it.slot;
        rows.push(h("tr", { class: "bi-group" }, h("th", { scope: "rowgroup", colSpan: 6 }, SLOT_LABEL[slot] ?? cap(slot))));
      }
      rows.push(row(it));
    }
    if (!rows.length) rows.push(h("tr", null, h("td", { colSpan: 6, class: "empty" }, "Nothing here.")));
    body.replaceChildren(...rows);
    const changed = items.filter((i) => i.overridden).length;
    status.className = `tag ${changed ? "tag--warn" : "tag--muted"}`;
    setText(status, changed ? `${changed} changed` : `${items.length} items`);
  }
  filter.addEventListener("change", paint);

  async function load(): Promise<void> {
    try {
      items = (await api<{ items: BuiltinItem[] }>("GET", "/economy/builtin")).items;
      paint();
    } catch (err) {
      setText(status, "Unavailable");
      body.replaceChildren(h("tr", null, h("td", { colSpan: 6, class: "empty" }, errorMessage(err))));
    }
  }

  const el = h("section", { class: "panel bi" },
    h("div", { class: "panel__head" }, h("h2", null, "Built-in shop items"), status),
    h("p", { class: "note" }, "Change the price, currency or rarity of any item that ships with the game, or take it out of the shop. Owners keep retired items. Reset puts the shipped listing back."),
    h("div", { class: "bi-tools" }, filter),
    h("div", { class: "bi-scroll" }, table));
  return { el, load };
}
