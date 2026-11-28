// Shop & Locker: one modal sheet (a bottom sheet on phones) with four tabs.
//   Today    — the 4 featured items (20 % off, rotating at Tbilisi midnight), the Mystery Sketchbook
//              and today's bounties.
//   Catalog  — every item by slot; select one to preview it (paper / pen / palette / frame on a
//              live test canvas, elimination effects on a card, stickers, themes).
//   Locker   — what I own, by slot, with "Use".
//   Profile  — level, stats, recovery code, Discord link, delete.
// Data comes from the shared economy store (net/profile.ts); every purchase is server-checked.
import { economy, ApiError } from "../../net/profile";
import type { Item, MeProfile, ShopView, Slot } from "../../net/types";
import { h, setText, setVar } from "../dom";
import { icon } from "../icons";
import { t, tn, formatNum, errorText, type Key } from "../../i18n";
import { toast } from "../toast";
import { applyPaper, customArt, itemName, playFx, STICKERS } from "../cosmetics";
import { PALETTE, PALETTE_BLOCKS } from "../../canvas/palette";
import { CanvasModel, hexToRgba } from "../../canvas/model";
import { CanvasView } from "../../canvas/view";
import { DrawInput } from "../../canvas/input";
import { blockIndices } from "../../canvas/palette";
import { sound } from "../../audio";
import { profilePanel } from "./profilepanel";

type Tab = "today" | "catalog" | "locker" | "profile";
const TABS: readonly Tab[] = ["today", "catalog", "locker", "profile"];
const SLOT_ORDER: readonly Slot[] = ["paper", "pen", "palette", "frame", "fx", "stickers", "theme", "badge", "deckslot"];

/** "1h 20m" until ms. */
export function untilText(ms: number): string {
  const s = Math.max(0, Math.round((ms - Date.now()) / 1000));
  const hh = Math.floor(s / 3600);
  const mm = Math.floor((s % 3600) / 60);
  return hh > 0 ? `${formatNum(hh)}h ${formatNum(mm)}m` : `${formatNum(Math.max(1, mm))}m`;
}

/** "450 Ink" / "3 Golden Nibs". */
export function priceText(price: number, currency: string | undefined): string {
  return currency === "nib" ? tn("eco.nibs", price) : t("eco.inkN", { n: formatNum(price) });
}

/** Small visual of an item (pure CSS keyed on data attributes, plus glyphs). */
export function itemThumb(it: Item): HTMLElement {
  const el = h("span", { class: "thumb", "data-slot": it.slot, "data-item": it.id, "data-rarity": it.rarity, "aria-hidden": "true" });
  switch (it.slot) {
    case "paper":
      if (!it.free) applyPaper(el, it.id);
      break;
    case "palette": {
      const cols = it.block ? (PALETTE_BLOCKS[it.block] ?? []) : ["#1b1b1f", "#e23b2e", "#f6c935", "#2a62d6"];
      for (const c of cols.slice(0, 8)) {
        const d = h("i", { class: "thumb-dot" });
        setVar(d, "--c", c);
        el.appendChild(d);
      }
      break;
    }
    case "stickers":
      el.textContent = (it.stickers ?? []).map((s) => STICKERS[s] ?? "").join("");
      break;
    case "badge": {
      const art = customArt(it.id);
      if (art) el.appendChild(h("img", { class: "thumb-art", src: art, alt: "", loading: "lazy", draggable: false }));
      else el.textContent = it.level ? String(it.level) : "–";
      break;
    }
    case "deckslot":
      el.appendChild(icon("menu"));
      break;
    case "fx":
      el.appendChild(h("i", { class: "thumb-card" }));
      break;
  }
  return el;
}

class ShopDialog {
  readonly dialog: HTMLDialogElement;
  private tab: Tab = "today";
  private tabBtns = new Map<Tab, HTMLButtonElement>();
  private body: HTMLElement;
  private inkEl: HTMLElement;
  private nibEl: HTMLElement;
  private lvlEl: HTMLElement;
  private selected: string | undefined;
  private preview: Preview | undefined;
  private off: () => void;
  private busy = false;

  constructor() {
    const hid = "shop-h";
    this.inkEl = h("span", { class: "wal-n" });
    this.nibEl = h("span", { class: "wal-n" });
    this.lvlEl = h("span", { class: "wal-lvl" });
    const close = h("button", { class: "btn btn--icon btn--quiet shop-x", type: "button", "aria-label": t("eco.close") }, icon("close"));
    const tabs = h("div", { class: "shop-tabs", role: "tablist", "aria-labelledby": hid });
    for (const id of TABS) {
      const b = h("button", { class: "shop-tab", type: "button", role: "tab", id: `shop-tab-${id}`, "aria-controls": "shop-body", text: t(`shop.tab.${id}` as Key) });
      b.addEventListener("click", () => this.show(id));
      b.addEventListener("keydown", (e) => {
        if (e.key !== "ArrowRight" && e.key !== "ArrowLeft") return;
        const i = (TABS.indexOf(id) + (e.key === "ArrowRight" ? 1 : TABS.length - 1)) % TABS.length;
        const next = TABS[i] ?? "today";
        this.show(next);
        this.tabBtns.get(next)?.focus();
      });
      this.tabBtns.set(id, b);
      tabs.appendChild(b);
    }
    this.body = h("div", { class: "shop-body", id: "shop-body", role: "tabpanel", tabindex: -1 });
    this.dialog = h(
      "dialog",
      { class: "shop-sheet", "aria-labelledby": hid },
      h(
        "div",
        { class: "shop-in" },
        h(
          "div",
          { class: "shop-head" },
          h("h2", { class: "shop-h", id: hid }, icon("bag"), h("span", { text: t("eco.open") })),
          h(
            "div",
            { class: "wallet", "aria-label": t("eco.wallet") },
            h("span", { class: "wal wal--ink", title: t("eco.ink") }, icon("drop"), this.inkEl),
            h("span", { class: "wal wal--nib", title: t("eco.nibsName") }, icon("nib"), this.nibEl),
            this.lvlEl,
          ),
          close,
        ),
        tabs,
        this.body,
      ),
    );
    close.addEventListener("click", () => this.dialog.close());
    this.dialog.addEventListener("click", (e) => {
      if (e.target === this.dialog) this.dialog.close();
    });
    this.dialog.addEventListener("close", () => {
      this.preview?.destroy();
      this.preview = undefined;
    });
    this.off = economy.on(() => {
      if (this.dialog.open && !this.busy) this.render();
    });
    document.body.appendChild(this.dialog);
  }

  open(tab: Tab): void {
    this.tab = tab;
    if (!this.dialog.open) this.dialog.showModal();
    this.render();
    void economy.refresh();
  }

  private show(tab: Tab): void {
    this.tab = tab;
    this.selected = undefined;
    this.render();
  }

  private render(): void {
    const me = economy.me;
    const shop = economy.shop;
    setText(this.inkEl, formatNum(me?.ink ?? 0));
    setText(this.nibEl, formatNum(me?.nibs ?? 0));
    setText(this.lvlEl, me ? t("eco.lvShort", { n: formatNum(me.level) }) : "");
    for (const [id, b] of this.tabBtns) {
      b.setAttribute("aria-selected", String(id === this.tab));
      b.tabIndex = id === this.tab ? 0 : -1;
    }
    this.body.setAttribute("aria-labelledby", `shop-tab-${this.tab}`);
    this.preview?.destroy();
    this.preview = undefined;
    const scroll = this.body.scrollTop;
    if (!shop || !me) {
      this.body.replaceChildren(h("p", { class: "shop-note", text: t("shop.offline") }));
      return;
    }
    const parts: HTMLElement[] = [];
    if (!shop.enabled) parts.push(h("p", { class: "shop-note shop-note--warn", text: t("shop.disabled") }));
    if (me.frozen) parts.push(h("p", { class: "shop-note shop-note--warn", text: t("profile.frozen") }));
    switch (this.tab) {
      case "today":
        parts.push(...this.today(me, shop));
        break;
      case "catalog":
        parts.push(...this.catalog(me, shop, false));
        break;
      case "locker":
        parts.push(...this.catalog(me, shop, true));
        break;
      case "profile":
        parts.push(profilePanel(me));
        break;
    }
    this.body.replaceChildren(...parts);
    this.body.scrollTop = scroll;
  }

  // ---- today ----

  private today(me: MeProfile, shop: ShopView): HTMLElement[] {
    const feat = h("div", { class: "shop-grid shop-grid--feat" });
    for (const id of shop.featured) {
      const it = economy.item(id);
      if (it) feat.appendChild(this.card(it, me, shop));
    }
    const left = me.sketchbookLeft;
    const sbBtn = h("button", { class: "btn btn--accent", type: "button", disabled: left === 0 || me.ink < shop.sketchbook || !shop.enabled },
      icon("gift"), h("span", { text: left === 0 ? t("shop.sketchbook.none") : t("shop.sketchbook.open", { price: priceText(shop.sketchbook, "ink") }) }));
    sbBtn.addEventListener("click", () => void this.sketchbook(sbBtn));
    const sketch = h(
      "section",
      { class: "sketchbook" },
      h("div", { class: "sb-cover", "aria-hidden": "true" }, "?"),
      h(
        "div",
        { class: "sb-text" },
        h("h3", { class: "shop-sec", text: t("shop.sketchbook.title") }),
        h("p", { text: t("shop.sketchbook.body") }),
        h("p", { class: "muted", text: tn("shop.sketchbook.left", left) }),
        sbBtn,
      ),
    );
    return [
      h("div", { class: "shop-sechead" }, h("h3", { class: "shop-sec", text: t("shop.featured") }),
        h("span", { class: "muted", text: t("shop.refresh", { time: untilText(shop.nextDay) }) })),
      feat,
      sketch,
      bountyList(me),
      h("p", { class: "shop-note", text: t("shop.earnHint") }),
    ];
  }

  private async sketchbook(btn: HTMLButtonElement): Promise<void> {
    btn.disabled = true;
    this.busy = true;
    try {
      const got = await economy.sketchbook();
      sound.play("win");
      toast(t("shop.sketchbook.got", { item: itemName(got) }), "ok", 6000);
      this.tab = "catalog";
      this.selected = got;
    } catch (e) {
      toast(e instanceof ApiError ? errorText(e.code) : t("shop.offline"), "error");
    } finally {
      this.busy = false;
      this.render();
    }
  }

  // ---- catalog / locker ----

  private catalog(me: MeProfile, shop: ShopView, lockerOnly: boolean): HTMLElement[] {
    const out: HTMLElement[] = [];
    const sel = this.selected ? economy.item(this.selected) : undefined;
    if (sel && (!lockerOnly || me.owned.includes(sel.id))) {
      this.preview = new Preview(sel, me);
      out.push(this.preview.el);
    }
    for (const slot of SLOT_ORDER) {
      // retired custom items stay in the owners' lockers only
      let items = shop.items.filter((i) => i.slot === slot && (!i.hidden || me.owned.includes(i.id)));
      if (lockerOnly) items = items.filter((i) => me.owned.includes(i.id) && i.slot !== "deckslot");
      else if (slot === "badge") items = items.filter((i) => !i.free);
      if (items.length === 0) continue;
      const grid = h("div", { class: "shop-grid" });
      for (const it of items) grid.appendChild(this.card(it, me, shop));
      out.push(h("section", { class: "shop-slot" }, h("h3", { class: "shop-sec", text: t(`slot.${slot}` as Key) }), grid));
    }
    if (out.length === 0) out.push(h("p", { class: "shop-note", text: t("shop.empty") }));
    return out;
  }

  private card(it: Item, me: MeProfile, shop: ShopView): HTMLElement {
    const owned = me.owned.includes(it.id);
    const equipped = me.equipped[it.slot] === it.id;
    const price = shop.prices[it.id] ?? it.price;
    const sale = shop.prices[it.id] !== undefined && price < it.price;
    const name = itemName(it.id);
    const pick = h("button", { class: "item-pick", type: "button", "aria-label": `${name}: ${t("shop.preview")}`, "aria-pressed": String(this.selected === it.id) },
      itemThumb(it), h("span", { class: "item-name", text: name }), h("span", { class: "item-rar", text: t(`rarity.${it.rarity}` as Key) }));
    pick.addEventListener("click", () => {
      this.selected = this.selected === it.id ? undefined : it.id;
      if (this.tab === "today") this.tab = "catalog";
      this.render();
    });
    let action: HTMLElement;
    if (owned) {
      if (it.slot === "deckslot") action = h("span", { class: "item-state", text: t("shop.owned") });
      else if (equipped) action = h("span", { class: "item-state item-state--on" }, icon("check"), h("span", { text: t("shop.equipped") }));
      else {
        const b = h("button", { class: "btn btn--soft btn--small", type: "button", text: t("shop.equip") });
        b.addEventListener("click", () => void this.equip(it, b));
        action = b;
      }
    } else if (it.earned) {
      action = h("span", { class: "item-state", text: t("shop.locked", { n: formatNum(it.level ?? 0) }) });
    } else if (it.requires && !me.owned.includes(it.requires)) {
      action = h("span", { class: "item-state", text: t("shop.needs", { item: itemName(it.requires) }) });
    } else {
      const bal = it.currency === "nib" ? me.nibs : me.ink;
      const poor = bal < price;
      const b = h("button", { class: `btn btn--small ${poor ? "btn--ghost" : "btn--accent"}`, type: "button", disabled: poor || !shop.enabled || !!me.frozen },
        icon(it.currency === "nib" ? "nib" : "drop"),
        h("span", { text: formatNum(price) }),
        sale ? h("s", { class: "item-was", text: formatNum(it.price) }) : null);
      b.setAttribute("aria-label", poor ? `${t("shop.poor")}: ${priceText(price, it.currency)}` : t("shop.buyFor", { price: priceText(price, it.currency) }));
      b.addEventListener("click", () => void this.buy(it, b));
      action = b;
    }
    const card = h("div", { class: "item", "data-rarity": it.rarity, "data-owned": owned ? "true" : false }, pick, h("div", { class: "item-act" }, action));
    if (sale) card.appendChild(h("span", { class: "item-sale", text: "−20%" }));
    return card;
  }

  private async buy(it: Item, b: HTMLButtonElement): Promise<void> {
    b.disabled = true;
    this.busy = true;
    try {
      await economy.buy(it.id);
      sound.play("win");
      toast(t("shop.bought", { item: itemName(it.id) }), "ok");
      if (it.slot !== "deckslot" && it.slot !== "badge") await economy.equip(it.id);
    } catch (e) {
      toast(e instanceof ApiError ? errorText(e.code) : t("shop.offline"), "error");
    } finally {
      this.busy = false;
      this.render();
    }
  }

  private async equip(it: Item, b: HTMLButtonElement): Promise<void> {
    b.disabled = true;
    try {
      await economy.equip(it.id);
      sound.play("click");
      toast(t("shop.equippedToast", { item: itemName(it.id) }), "ok", 2500);
    } catch (e) {
      toast(e instanceof ApiError ? errorText(e.code) : t("shop.offline"), "error");
      void economy.refresh();
    }
  }

  destroy(): void {
    this.off();
    this.preview?.destroy();
    this.dialog.remove();
  }
}

/** Today's bounties with progress bars. */
export function bountyList(me: MeProfile): HTMLElement {
  const list = h("ul", { class: "bounties" });
  for (const b of me.bounties) {
    const bar = h("span", { class: "bounty-bar" });
    setVar(bar, "--p", String(Math.min(1, b.progress / b.goal)));
    list.appendChild(
      h(
        "li",
        { class: "bounty", "data-done": b.done ? "true" : false },
        h("span", { class: "bounty-t", text: t(`bounty.${b.id}` as Key, { goal: formatNum(b.goal) }) }),
        h("span", { class: "bounty-r" }, icon("drop"), h("span", { text: formatNum(b.reward) })),
        bar,
        h("span", { class: "bounty-p", text: b.done ? t("bounty.done") : t("bounty.progress", { p: formatNum(b.progress), g: formatNum(b.goal) }) }),
      ),
    );
  }
  return h(
    "section",
    { class: "bounty-box" },
    h("div", { class: "shop-sechead" }, h("h3", { class: "shop-sec", text: t("profile.bounties") }),
      h("span", { class: "muted", text: t("profile.bountyResets", { time: untilText(me.nextDay) }) })),
    list,
    h("p", { class: "muted small", text: t("profile.bountySweep") }),
  );
}

/** Live test area for the selected item: a scratch canvas, an FX card, or the sticker set. */
class Preview {
  readonly el: HTMLElement;
  private view: CanvasView | undefined;
  private input: DrawInput | undefined;

  constructor(it: Item, me: MeProfile) {
    const head = h("div", { class: "pv-head" }, itemThumb(it), h("div", null,
      h("h3", { class: "shop-sec", text: itemName(it.id) }),
      h("p", { class: "muted small", text: `${t(`slot.${it.slot}` as Key)} · ${t(`rarity.${it.rarity}` as Key)}` })));
    this.el = h("section", { class: "preview", "aria-label": t("shop.preview") }, head);
    if (it.slot === "paper" || it.slot === "pen" || it.slot === "palette" || it.slot === "frame") {
      const board = new CanvasModel().board(0);
      const canvas = h("canvas", { class: "board-canvas pv-canvas", "aria-label": t("shop.previewHint"), role: "img" });
      const paper = h("div", { class: "tile-paper pv-paper" }, canvas);
      const tile = h("div", { class: "tile pv-tile" }, paper);
      this.view = new CanvasView(canvas, board);
      const eq = (slot: Slot) => (it.slot === slot ? it.id : me.equipped[slot]);
      const paperId = eq("paper");
      this.view.setPaper(paperId && paperId !== "paper.plain" ? paperId : undefined);
      const frame = eq("frame");
      if (frame && frame !== "frame.none") tile.dataset.frame = frame;
      this.input = new DrawInput(canvas, board, { slot: 0, send: () => {} });
      this.input.navigable = false;
      const pal = economy.item(eq("palette"))?.block ?? 0;
      const colors = [1, 4, 10, 7, ...blockIndices(pal)];
      const sw = h("div", { class: "pv-colors" });
      const pick = (c: number, b: HTMLButtonElement) => {
        if (this.input) this.input.rgba = hexToRgba(PALETTE[c] ?? "#1b1b1f");
        sw.querySelectorAll("button").forEach((x) => x.setAttribute("aria-pressed", String(x === b)));
      };
      for (const c of colors) {
        const b = h("button", { class: "swatch", type: "button", "aria-label": t("draw.color", { n: formatNum(c) }), "aria-pressed": "false" });
        setVar(b, "--sw", PALETTE[c] ?? "#000");
        b.addEventListener("click", () => pick(c, b));
        sw.appendChild(b);
      }
      const first = sw.querySelector("button");
      const startColor = pal ? (blockIndices(pal)[0] ?? 1) : 1;
      if (first) pick(startColor, (sw.querySelectorAll("button")[colors.indexOf(startColor)] as HTMLButtonElement | undefined) ?? first);
      const pen = eq("pen");
      if (pen && pen !== "pen.pencil") paper.dataset.pen = pen;
      this.el.append(h("div", { class: "pv-stage" }, tile, sw), h("p", { class: "muted small", text: t("shop.previewHint") }));
    } else if (it.slot === "fx") {
      const card = h("div", { class: "pv-fx" }, h("span", { class: "pv-fx-face", "aria-hidden": "true" }, "🙂"));
      const play = h("button", { class: "btn btn--soft btn--small", type: "button" }, icon("play"), h("span", { text: t("shop.playFx") }));
      play.addEventListener("click", () => playFx(card, it.id));
      this.el.append(h("div", { class: "pv-stage" }, card, play));
      setTimeout(() => playFx(card, it.id), 200);
    } else if (it.slot === "stickers") {
      const row = h("div", { class: "pv-stickers" });
      for (const s of it.stickers ?? []) row.appendChild(h("span", { class: "sticker", title: t(`sticker.${s}` as Key) }, STICKERS[s] ?? "", h("small", { text: t(`sticker.${s}` as Key) })));
      this.el.append(row);
    } else if (it.slot === "theme") {
      this.el.append(h("div", { class: "pv-theme", "data-theme": it.id }, h("span", { text: t("slot.theme") })));
    }
  }

  destroy(): void {
    this.input?.destroy();
    this.view?.destroy();
  }
}

let dlg: ShopDialog | undefined;

/** Opens the Shop & Locker sheet. */
export function openShop(tab: Tab = "today"): void {
  if (!dlg || !dlg.dialog.isConnected) dlg = new ShopDialog();
  dlg.open(tab);
}

/** Removes the sheet (language change rebuilds it). */
export function resetShop(): void {
  dlg?.destroy();
  dlg = undefined;
}

/** A compact "Shop & Locker" button with the wallet. */
export function shopButton(cls = ""): HTMLButtonElement {
  const n = h("span", { class: "shop-btn-n" });
  const b = h("button", { class: `btn btn--soft shop-btn ${cls}`, type: "button", "aria-haspopup": "dialog" }, icon("bag"), h("span", { class: "shop-btn-t", text: t("eco.open") }), n);
  const sync = () => {
    const me = economy.me;
    setText(n, me ? formatNum(me.ink) : "");
    n.hidden = !me;
    b.hidden = !!economy.shop && !economy.shop.enabled && !me?.owned.length;
  };
  // Unsubscribes itself on the first change after the button left the document.
  let seen = false;
  const off = economy.on(() => {
    if (seen && !b.isConnected) {
      off();
      return;
    }
    seen ||= b.isConnected;
    sync();
  });
  sync();
  b.addEventListener("click", () => openShop());
  return b;
}
