// Custom shop items: describe an idea, Cloudflare Workers AI draws it (or upload a picture),
// then publish it as a paper or badge with a name, price and rarity. Lives on the Economy page.
//
// Layout: head (title + connection status) · maker (form | preview + publish card) · item grid ·
// Cloudflare connection (collapsed once it works).
import { api, apiUpload, errorMessage } from "../api";
import { confirmDialog, h, icon, setText, toast } from "../dom";

type Slot = "paper" | "badge";
interface CustomItem {
  id: string; slot: Slot; name: string; price: number; currency: "ink" | "nib"; rarity: string;
  image: string; hidden?: boolean; prompt: string; model: string; createdAt: number;
}
interface ImageModel { id: string; name: string; note: string }
interface ShopItemsView {
  items: CustomItem[]; slots: string[]; models: ImageModel[];
  imagegen: { ready: boolean; fromEnv: boolean; accountId: string };
}
interface Draft { draft: string; image: string }

const RARITIES = ["common", "rare", "epic", "legendary"] as const;
const KINDS: Record<Slot, { label: string; hint: string; ideas: string[] }> = {
  paper: {
    label: "Paper",
    hint: "The background behind a player's strokes. Keep it light and calm so drawings stay readable.",
    ideas: ["cherry blossom petals on cream paper", "starry night sky, faint", "old treasure map parchment", "pastel watercolor clouds"],
  },
  badge: {
    label: "Badge",
    hint: "A small round picture in the player's level chip, next to their name.",
    ideas: ["golden crown", "sleepy cat", "rocket ship", "magic paintbrush"],
  },
};
const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
let uid = 0;

export function shopItemsPanel(): { el: HTMLElement; load(): Promise<void> } {
  const id = (p: string) => `si-${p}-${++uid}`;
  let slot: Slot = "paper";
  let draft: Draft | null = null;
  let ready = false;

  // ---------- head ----------
  const status = h("span", { class: "tag tag--muted" }, "Checking…");

  // ---------- maker: form ----------
  const kindName = id("kind");
  const kindHint = h("p", { class: "field__hint" });
  const kindSeg = h("div", { class: "seg seg--block si-kind", role: "radiogroup", "aria-label": "Kind" },
    (Object.keys(KINDS) as Slot[]).flatMap((k) => {
      const inId = id(k);
      const input = h("input", { type: "radio", name: kindName, id: inId, value: k, checked: k === slot });
      input.addEventListener("change", () => input.checked && setSlot(k));
      return [input, h("label", { for: inId }, KINDS[k].label)];
    }));

  const idea = h("textarea", { id: id("idea"), rows: 3, maxlength: 400, placeholder: "What should it look like?" });
  const chips = h("div", { class: "si-ideas", "aria-label": "Ideas" });
  const model = h("select", { id: id("model") });
  const modelHint = h("p", { class: "field__hint" });
  model.addEventListener("change", () => paintModelHint());

  const genBtn = h("button", { type: "submit", class: "btn btn--primary" }, icon("look"), "Generate");
  const upload = h("input", { type: "file", accept: "image/png,image/jpeg,image/webp", class: "sr-only", id: id("up") });
  const upBtn = h("label", { class: "btn btn--ghost", for: upload.id }, icon("upload"), "Upload picture");
  const genState = h("p", { class: "field__hint si-gen__state", role: "status" });

  const form = h("form", { class: "si-form" },
    h("div", { class: "field" }, h("span", { class: "field__label" }, "Kind"), kindSeg, kindHint),
    h("div", { class: "field" }, h("label", { for: idea.id }, "Describe it"), idea, chips),
    h("div", { class: "field" }, h("label", { for: model.id }, "Model"), model, modelHint),
    h("div", { class: "si-actions" }, genBtn, upBtn, upload),
    genState);

  // ---------- maker: preview + publish ----------
  const art = h("img", { class: "si-art__img", alt: "", hidden: true });
  const artEmpty = h("div", { class: "si-art__empty" }, icon("look"), h("span", null, "Your picture shows here"));
  const artBox = h("div", { class: "si-art", "data-slot": slot }, art, artEmpty);
  const chipDemo = h("span", { class: "si-chipdemo", hidden: true }, h("img", { alt: "" }), h("span", null, "Lv 12"));

  const name = h("input", { id: id("name"), type: "text", maxlength: 40, placeholder: "Shown in the shop" });
  const price = h("input", { id: id("price"), type: "number", min: 10, max: 100000, step: 10, value: 400 });
  const currency = h("select", { id: id("cur"), "aria-label": "Currency" }, h("option", { value: "ink" }, "Ink"), h("option", { value: "nib" }, "Golden Nibs"));
  const rarity = h("select", { id: id("rar") }, RARITIES.map((r) => h("option", { value: r }, cap(r))));
  const hiddenIn = h("input", { id: id("hid"), type: "checkbox" });
  const publish = h("button", { type: "submit", class: "btn btn--primary btn--block" }, icon("plus"), "Add to shop");
  currency.addEventListener("change", () => {
    const nib = currency.value === "nib";
    price.min = nib ? "1" : "10";
    price.max = nib ? "1000" : "100000";
    price.step = nib ? "1" : "10";
    price.value = nib ? "5" : "400";
  });
  const publishForm = h("form", { class: "si-publish", hidden: true },
    h("div", { class: "field" }, h("label", { for: name.id }, "Name"), name),
    h("div", { class: "si-publish__row" },
      h("div", { class: "field" }, h("label", { for: price.id }, "Price"), h("div", { class: "si-price" }, price, currency)),
      h("div", { class: "field" }, h("label", { for: rarity.id }, "Rarity"), rarity)),
    h("label", { class: "si-check", for: hiddenIn.id }, hiddenIn, h("span", null, "Keep out of the shop for now")),
    publish);

  const side = h("aside", { class: "si-side", "aria-label": "Preview" }, artBox, chipDemo, publishForm);

  function setSlot(k: Slot): void {
    slot = k;
    artBox.dataset.slot = k;
    setText(kindHint, KINDS[k].hint);
    chips.replaceChildren(...KINDS[k].ideas.map((t) =>
      h("button", { type: "button", class: "si-idea", on: { click: () => { idea.value = t; idea.focus(); } } }, t)));
    clearDraft();
  }
  function paintModelHint(): void {
    setText(modelHint, model.selectedOptions[0]?.dataset.note ?? "");
  }
  function clearDraft(): void {
    draft = null;
    art.hidden = true;
    art.removeAttribute("src");
    artEmpty.hidden = false;
    chipDemo.hidden = true;
    publishForm.hidden = true;
  }
  function showDraft(d: Draft): void {
    draft = d;
    art.src = d.image;
    art.hidden = false;
    artEmpty.hidden = true;
    (chipDemo.firstElementChild as HTMLImageElement).src = d.image;
    chipDemo.hidden = slot !== "badge";
    publishForm.hidden = false;
    if (!name.value.trim()) name.value = cap(idea.value.trim()).slice(0, 40);
  }

  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (idea.value.trim().length < 3) {
      setText(genState, "Describe it in a few words first.");
      idea.focus();
      return;
    }
    genBtn.disabled = true;
    setText(genState, "Drawing… this takes 5–40 seconds.");
    try {
      showDraft(await api<Draft>("POST", "/economy/items/generate", { prompt: idea.value.trim(), slot, model: model.value }));
      setText(genState, "Not quite right? Generate again for a new picture.");
    } catch (err) {
      setText(genState, errorMessage(err));
    } finally {
      genBtn.disabled = !ready;
    }
  });
  upload.addEventListener("change", async () => {
    const f = upload.files?.[0];
    upload.value = "";
    if (!f) return;
    try {
      showDraft(await apiUpload<Draft>("POST", `/economy/items/upload?slot=${slot}`, f, f.type || "application/octet-stream"));
      setText(genState, "Uploaded. Name it and add it to the shop.");
    } catch (err) {
      setText(genState, errorMessage(err));
    }
  });
  publishForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!draft) return;
    if (!name.value.trim()) {
      name.focus();
      return;
    }
    publish.disabled = true;
    try {
      await api<CustomItem>("POST", "/economy/items", {
        draft: draft.draft, name: name.value.trim(), price: Math.round(Number(price.value)), currency: currency.value,
        rarity: rarity.value, hidden: hiddenIn.checked,
      });
      toast(hiddenIn.checked ? "Saved. It isn't in the shop yet." : "Added to the shop.", "ok");
      clearDraft();
      name.value = "";
      idea.value = "";
      hiddenIn.checked = false;
      setText(genState, "");
      await load();
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      publish.disabled = false;
    }
  });

  // ---------- items ----------
  const count = h("span", { class: "tag tag--muted" }, "0");
  const grid = h("ul", { class: "si-grid" });
  function card(it: CustomItem): HTMLElement {
    const vis = h("button", { type: "button", class: "btn btn--ghost btn--sm" }, it.hidden ? "Put in shop" : "Retire");
    vis.addEventListener("click", async () => {
      vis.disabled = true;
      try {
        await api("PUT", `/economy/items/${it.id}`, { name: it.name, price: it.price, currency: it.currency, rarity: it.rarity, hidden: !it.hidden });
        await load();
      } catch (err) {
        toast(errorMessage(err), "error");
        vis.disabled = false;
      }
    });
    const del = h("button", { type: "button", class: "btn btn--quiet btn--sm btn--icon", "aria-label": `Delete ${it.name}`, title: "Delete" }, icon("close"));
    del.addEventListener("click", async () => {
      if (!(await confirmDialog({ title: `Delete “${it.name}”?`, body: "Only items nobody owns can be deleted. Owned items can be retired instead.", confirm: "Delete", danger: true }))) return;
      try {
        await api("DELETE", `/economy/items/${it.id}`);
        await load();
      } catch (err) {
        toast(errorMessage(err), "error");
      }
    });
    return h("li", { class: `si-card${it.hidden ? " is-retired" : ""}`, "data-slot": it.slot },
      h("div", { class: "si-card__art" }, h("img", { src: it.image, alt: "", loading: "lazy" })),
      h("div", { class: "si-card__body" },
        h("div", { class: "si-card__top" },
          h("strong", { class: "si-card__name" }, it.name),
          it.hidden ? h("span", { class: "tag tag--muted" }, "Retired") : null),
        h("span", { class: "si-card__meta" }, `${KINDS[it.slot]?.label ?? it.slot} · ${cap(it.rarity)}`),
        h("span", { class: "si-card__price" }, icon("coin"), `${it.price.toLocaleString("en")} ${it.currency === "nib" ? "Nibs" : "Ink"}`)),
      h("div", { class: "si-card__acts" }, vis, del));
  }

  // ---------- Cloudflare connection ----------
  const cfAcct = h("input", { id: id("acct"), type: "text", autocomplete: "off", spellcheck: "false", maxlength: 32, placeholder: "32 characters" });
  const cfTok = h("input", { id: id("tok"), type: "password", autocomplete: "off", maxlength: 200, placeholder: "Paste a new token" });
  const cfTokHint = h("p", { class: "field__hint" });
  const cfSave = h("button", { type: "submit", class: "btn btn--primary" }, "Save");
  const cfClear = h("button", { type: "button", class: "btn btn--danger-ghost" }, "Remove");
  const cfNote = h("p", { class: "field__hint" });
  const cfForm = h("form", { class: "si-cf__form" },
    h("div", { class: "field" }, h("label", { for: cfAcct.id }, "Account ID"), cfAcct),
    h("div", { class: "field" }, h("label", { for: cfTok.id }, "API token"), cfTok, cfTokHint),
    h("div", { class: "si-cf__btns" }, cfSave, cfClear));
  const cfSum = h("span", { class: "si-cf__sum" });
  const cf = h("details", { class: "si-cf" },
    h("summary", null, h("span", { class: "si-cf__title" }, "Cloudflare connection"), cfSum),
    h("div", { class: "si-cf__body" },
      h("p", { class: "field__hint" }, "Cloudflare dashboard → AI → Workers AI → Use REST API. Copy the account ID and create a Workers AI token there."),
      cfNote, cfForm));
  cfForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    cfSave.disabled = true;
    try {
      apply(await api<ShopItemsView>("POST", "/economy/imagegen", { accountId: cfAcct.value.trim(), token: cfTok.value.trim() }));
      cfTok.value = "";
      toast("Cloudflare connection saved.", "ok");
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      cfSave.disabled = false;
    }
  });
  cfClear.addEventListener("click", async () => {
    if (!(await confirmDialog({ title: "Remove the Cloudflare connection?", body: "You can't generate new pictures until you add it again. Existing items stay.", confirm: "Remove", danger: true }))) return;
    try {
      apply(await api<ShopItemsView>("POST", "/economy/imagegen", { clear: true }));
      cfAcct.value = "";
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  });

  function apply(v: ShopItemsView): void {
    ready = v.imagegen.ready;
    if (!model.options.length) {
      model.replaceChildren(...v.models.map((m) => h("option", { value: m.id, "data-note": m.note }, m.name)));
      paintModelHint();
    }
    status.className = `tag ${ready ? "tag--ok" : "tag--warn"}`;
    setText(status, ready ? "Workers AI ready" : "Workers AI not set up");
    genBtn.disabled = !ready;
    if (!ready) setText(genState, "Connect Cloudflare below to generate, or upload a picture.");
    else if (genState.textContent?.startsWith("Connect Cloudflare")) setText(genState, "");

    const env = v.imagegen.fromEnv;
    cfAcct.disabled = cfTok.disabled = cfSave.disabled = env;
    cfClear.hidden = env || !v.imagegen.accountId;
    if (!cfAcct.value) cfAcct.value = v.imagegen.accountId;
    setText(cfTokHint, ready && !env ? "A token is saved. Leave this empty to keep it." : "Needs Workers AI permission.");
    setText(cfSum, env ? "Set by environment" : ready ? "Connected" : "Not connected");
    cfSum.dataset.ok = String(ready);
    setText(cfNote, env ? "Set on the server with CF_ACCOUNT_ID and CF_API_TOKEN, so it can't be changed here." : "");
    cfNote.hidden = !env;
    if (!ready) cf.open = true;

    setText(count, String(v.items.length));
    grid.replaceChildren(...(v.items.length ? v.items.map(card) : [h("li", { class: "empty si-grid__empty" }, "No custom items yet. Make one above.")]));
  }

  async function load(): Promise<void> {
    try {
      apply(await api<ShopItemsView>("GET", "/economy/items"));
    } catch (err) {
      setText(status, "Unavailable");
      grid.replaceChildren(h("li", { class: "empty si-grid__empty" }, errorMessage(err)));
    }
  }

  setSlot("paper");
  const el = h("section", { class: "panel si" },
    h("div", { class: "panel__head" }, h("h2", null, "Custom shop items"), status),
    h("p", { class: "note si-intro" }, "Make papers and badges for the shop. Players buy them like any other item; retired items stay with their owners."),
    h("div", { class: "si-maker" }, form, side),
    h("div", { class: "si-items" },
      h("div", { class: "si-items__head" }, h("h3", null, "Items"), count),
      grid),
    cf);
  return { el, load };
}
