// Saved word lists (economy profile): load a list into the custom words, or save the current
// words into a slot. Everyone has one slot; more slots are sold for Golden Nibs.
import { h } from "../dom";
import { t, formatNum } from "../../i18n";
import { economy, ApiError } from "../../net/profile";
import type { WordDeck } from "../../net/types";
import { toast } from "../toast";
import { errorText } from "../../i18n";
import { openShop } from "../shop/shop";

let uid = 0;

export function deckBar(get: () => string[], load: (words: string[]) => void): HTMLElement {
  const id = `decks-${++uid}`;
  const select = h("select", { class: "field select decks-sel", id: `${id}-sel`, "aria-label": t("decks.title") });
  const name = h("input", { class: "field decks-name", type: "text", maxlength: 32, placeholder: t("decks.namePrompt"), "aria-label": t("decks.namePrompt") });
  const loadBtn = h("button", { class: "btn btn--soft btn--small", type: "button", text: t("decks.load") });
  const saveBtn = h("button", { class: "btn btn--soft btn--small", type: "button" });
  const more = h("button", { class: "btn btn--quiet btn--small decks-more", type: "button", text: t("decks.more") });
  more.addEventListener("click", () => openShop("catalog"));
  let decks: WordDeck[] = [];
  let slots = 1;
  const slot = () => Number(select.value) || 1;
  const paint = () => {
    const cur = slot();
    select.replaceChildren(
      ...Array.from({ length: slots }, (_, i) => {
        const d = decks.find((x) => x.slot === i + 1);
        return h("option", { value: i + 1, text: d ? `${formatNum(i + 1)} · ${d.name} (${formatNum(d.words.length)})` : `${formatNum(i + 1)} · ${t("decks.empty")}` });
      }),
    );
    select.value = String(Math.min(cur, slots));
    const d = decks.find((x) => x.slot === slot());
    loadBtn.disabled = !d;
    saveBtn.textContent = t("decks.save", { n: formatNum(slot()) });
    if (d && !name.value) name.value = d.name;
  };
  const fail = (e: unknown) => toast(e instanceof ApiError ? errorText(e.code) : t("shop.offline"), "error");
  const fetch = async () => {
    try {
      const r = await economy.decks();
      decks = r.decks;
      slots = r.slots;
      paint();
    } catch (e) {
      fail(e);
    }
  };
  select.addEventListener("change", () => {
    name.value = decks.find((x) => x.slot === slot())?.name ?? "";
    paint();
  });
  loadBtn.addEventListener("click", () => {
    const d = decks.find((x) => x.slot === slot());
    if (!d) return;
    load(d.words);
    toast(t("decks.loaded", { name: d.name }), "ok", 2500);
  });
  saveBtn.addEventListener("click", async () => {
    const words = get();
    if (!words.length) return toast(t("decks.nothing"), "error");
    saveBtn.disabled = true;
    try {
      const r = await economy.saveDeck({ slot: slot(), name: name.value.trim() || t("decks.title"), words });
      decks = r.decks;
      slots = r.slots;
      paint();
      toast(t("decks.saved"), "ok", 2000);
    } catch (e) {
      fail(e);
    } finally {
      saveBtn.disabled = false;
    }
  });
  const box = h(
    "details",
    { class: "decks" },
    h("summary", { class: "decks-sum", text: t("decks.title") }),
    h("div", { class: "decks-row" }, select, loadBtn),
    h("div", { class: "decks-row" }, name, saveBtn),
    more,
  );
  box.addEventListener("toggle", () => {
    if (box.open) void fetch();
  });
  paint();
  return box;
}
