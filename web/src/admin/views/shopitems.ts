// Custom shop items: describe an idea, Cloudflare Workers AI draws it (or upload a picture),
// then publish it as a paper or badge with a name, price and rarity. Lives on the Economy page.
import { api, apiUpload, errorMessage } from "../api";
import { confirmDialog, h, icon, setText, toast } from "../dom";

interface CustomItem {
  id: string; slot: "paper" | "badge"; name: string; price: number; currency: "ink" | "nib"; rarity: string;
  image: string; hidden?: boolean; prompt: string; model: string; createdAt: number;
}
interface ImageModel { id: string; name: string; note: string }
interface ShopItemsView {
  items: CustomItem[]; slots: string[]; models: ImageModel[];
  imagegen: { ready: boolean; fromEnv: boolean; accountId: string };
}
interface Draft { draft: string; image: string }

const RARITIES = ["common", "rare", "epic", "legendary"] as const;
const SLOT_LABEL: Record<string, string> = { paper: "Paper (canvas background)", badge: "Badge (level chip picture)" };
const IDEAS: Record<string, string[]> = {
  paper: ["cherry blossom petals on cream paper", "starry night sky, faint", "old treasure map parchment", "pastel watercolor clouds"],
  badge: ["golden crown", "sleepy cat", "rocket ship", "magic paintbrush"],
};
let uid = 0;

export function shopItemsPanel(): { el: HTMLElement; load(): Promise<void> } {
  const id = (p: string) => `si-${p}-${++uid}`;
  let view: ShopItemsView | null = null;
  let draft: Draft | null = null;

  // ---- Cloudflare credentials ----
  const cfAcct = h("input", { id: id("acct"), type: "text", autocomplete: "off", spellcheck: "false", maxlength: 32, placeholder: "32-character account id" });
  const cfTok = h("input", { id: id("tok"), type: "password", autocomplete: "off", maxlength: 200, placeholder: "Leave empty to keep the saved token" });
  const cfSave = h("button", { type: "submit", class: "btn btn--primary" }, "Save Cloudflare");
  const cfClear = h("button", { type: "button", class: "btn btn--danger-ghost" }, "Remove");
  const cfState = h("p", { class: "muted small" });
  const cfForm = h("form", { class: "grid-fields" },
    h("div", { class: "field" }, h("label", { for: cfAcct.id }, "Account ID"), cfAcct),
    h("div", { class: "field" }, h("label", { for: cfTok.id }, "API token (Workers AI: Read)"), cfTok),
    h("div", { class: "field field--end" }, cfSave, cfClear));
  cfForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    cfSave.disabled = true;
    try {
      apply(await api<ShopItemsView>("POST", "/economy/imagegen", { accountId: cfAcct.value.trim(), token: cfTok.value.trim() }));
      cfTok.value = "";
      toast("Cloudflare saved.", "ok");
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      cfSave.disabled = false;
    }
  });
  cfClear.addEventListener("click", async () => {
    if (!(await confirmDialog({ title: "Remove the Cloudflare token?", body: "You can't generate new artwork until you add one again. Existing items stay.", confirm: "Remove", danger: true }))) return;
    try {
      apply(await api<ShopItemsView>("POST", "/economy/imagegen", { clear: true }));
      cfAcct.value = "";
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  });

  // ---- maker ----
  const slot = h("select", { id: id("slot") }, ["paper", "badge"].map((s) => h("option", { value: s }, SLOT_LABEL[s] ?? s)));
  const model = h("select", { id: id("model") });
  const idea = h("textarea", { id: id("idea"), rows: 2, maxlength: 400, placeholder: "e.g. cherry blossom petals on cream paper" });
  const chips = h("div", { class: "si-ideas" });
  const renderIdeas = () =>
    chips.replaceChildren(...(IDEAS[slot.value] ?? []).map((t) =>
      h("button", { type: "button", class: "chip", on: { click: () => { idea.value = t; idea.focus(); } } }, t)));
  slot.addEventListener("change", () => {
    renderIdeas();
    clearDraft();
    preview.dataset.slot = slot.value;
  });
  const genBtn = h("button", { type: "submit", class: "btn btn--primary" }, icon("look"), "Generate");
  const upload = h("input", { type: "file", accept: "image/png,image/jpeg,image/webp", class: "sr-only", id: id("up") });
  const upBtn = h("label", { class: "btn btn--ghost", for: upload.id }, icon("upload"), "Upload a picture");
  const genState = h("p", { class: "muted small", role: "status" });
  const img = h("img", { class: "si-preview__img", alt: "" });
  const preview = h("div", { class: "si-preview", "data-slot": "paper", hidden: true },
    h("div", { class: "si-preview__paper" }, img),
    h("span", { class: "si-preview__chip" }, h("img", { class: "si-preview__badge", alt: "" }), "Lv 12"));

  const name = h("input", { id: id("name"), type: "text", maxlength: 40, placeholder: "Shown in the shop" });
  const price = h("input", { id: id("price"), type: "number", min: 1, max: 100000, step: 10, value: 400 });
  const currency = h("select", { id: id("cur") }, h("option", { value: "ink" }, "Ink"), h("option", { value: "nib" }, "Golden Nibs"));
  const rarity = h("select", { id: id("rar") }, RARITIES.map((r) => h("option", { value: r }, r[0]!.toUpperCase() + r.slice(1))));
  const hidden = h("input", { id: id("hid"), type: "checkbox" });
  const publish = h("button", { type: "submit", class: "btn btn--primary" }, icon("plus"), "Add to shop");
  const publishForm = h("form", { class: "grid-fields", hidden: true },
    h("div", { class: "field" }, h("label", { for: name.id }, "Name"), name),
    h("div", { class: "field" }, h("label", { for: price.id }, "Price"), price),
    h("div", { class: "field" }, h("label", { for: currency.id }, "Currency"), currency),
    h("div", { class: "field" }, h("label", { for: rarity.id }, "Rarity"), rarity),
    h("label", { class: "field field--check" }, hidden, " Keep out of the shop for now"),
    h("div", { class: "field field--end" }, publish));
  currency.addEventListener("change", () => {
    price.step = currency.value === "nib" ? "1" : "10";
    if (currency.value === "nib" && Number(price.value) > 1000) price.value = "5";
    if (currency.value === "ink" && Number(price.value) < 10) price.value = "400";
  });

  function clearDraft(): void {
    draft = null;
    preview.hidden = true;
    publishForm.hidden = true;
  }
  function showDraft(d: Draft): void {
    draft = d;
    img.src = d.image;
    (preview.querySelector(".si-preview__badge") as HTMLImageElement).src = d.image;
    preview.dataset.slot = slot.value;
    preview.hidden = false;
    publishForm.hidden = false;
    if (!name.value) name.value = idea.value.trim().slice(0, 40).replace(/^\w/, (c) => c.toUpperCase());
  }

  const genForm = h("form", { class: "si-gen" },
    h("div", { class: "grid-fields" },
      h("div", { class: "field" }, h("label", { for: slot.id }, "Kind"), slot),
      h("div", { class: "field" }, h("label", { for: model.id }, "Model"), model)),
    h("div", { class: "field" }, h("label", { for: idea.id }, "Describe it"), idea, chips),
    h("div", { class: "row" }, genBtn, upBtn, upload),
    genState);
  genForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (idea.value.trim().length < 3) {
      idea.focus();
      return;
    }
    genBtn.disabled = true;
    setText(genState, "Drawing… (5–40 s)");
    try {
      showDraft(await api<Draft>("POST", "/economy/items/generate", { prompt: idea.value.trim(), slot: slot.value, model: model.value }));
      setText(genState, "Not happy? Generate again: each try is a new picture.");
    } catch (err) {
      setText(genState, errorMessage(err));
    } finally {
      genBtn.disabled = false;
    }
  });
  upload.addEventListener("change", async () => {
    const f = upload.files?.[0];
    upload.value = "";
    if (!f) return;
    try {
      showDraft(await apiUpload<Draft>("POST", `/economy/items/upload?slot=${slot.value}`, f, f.type || "application/octet-stream"));
      setText(genState, "Uploaded.");
    } catch (err) {
      toast(errorMessage(err), "error");
    }
  });
  publishForm.addEventListener("submit", async (e) => {
    e.preventDefault();
    if (!draft) return;
    publish.disabled = true;
    try {
      await api<CustomItem>("POST", "/economy/items", {
        draft: draft.draft, name: name.value.trim(), price: Math.round(Number(price.value)), currency: currency.value,
        rarity: rarity.value, hidden: hidden.checked,
      });
      toast(hidden.checked ? "Saved (not in the shop yet)." : "Added to the shop.", "ok");
      clearDraft();
      name.value = "";
      idea.value = "";
      await load();
    } catch (err) {
      toast(errorMessage(err), "error");
    } finally {
      publish.disabled = false;
    }
  });

  // ---- list ----
  const list = h("ul", { class: "si-list" });
  function row(it: CustomItem): HTMLElement {
    const vis = h("button", { type: "button", class: "btn btn--ghost btn--small" }, it.hidden ? "Put in shop" : "Retire");
    vis.addEventListener("click", async () => {
      try {
        await api("PUT", `/economy/items/${it.id}`, { name: it.name, price: it.price, currency: it.currency, rarity: it.rarity, hidden: !it.hidden });
        await load();
      } catch (err) {
        toast(errorMessage(err), "error");
      }
    });
    const del = h("button", { type: "button", class: "btn btn--danger-ghost btn--small" }, "Delete");
    del.addEventListener("click", async () => {
      if (!(await confirmDialog({ title: `Delete “${it.name}”?`, body: "Only items nobody owns can be deleted; owned ones can be retired instead.", confirm: "Delete", danger: true }))) return;
      try {
        await api("DELETE", `/economy/items/${it.id}`);
        await load();
      } catch (err) {
        toast(errorMessage(err), "error");
      }
    });
    return h("li", { class: `si-item${it.hidden ? " is-hidden" : ""}`, "data-slot": it.slot },
      h("img", { class: "si-item__img", src: it.image, alt: "", loading: "lazy" }),
      h("div", { class: "si-item__body" },
        h("strong", null, it.name),
        h("span", { class: "muted small" }, `${it.slot} · ${it.rarity} · ${it.price} ${it.currency === "nib" ? "Nibs" : "Ink"}${it.hidden ? " · retired" : ""}`),
        it.prompt ? h("span", { class: "muted small si-item__prompt" }, it.prompt) : null),
      h("div", { class: "row" }, vis, del));
  }

  function apply(v: ShopItemsView): void {
    view = v;
    if (!model.options.length) {
      model.replaceChildren(...v.models.map((m) => h("option", { value: m.id }, `${m.name} — ${m.note}`)));
    }
    cfAcct.disabled = cfTok.disabled = cfSave.disabled = v.imagegen.fromEnv;
    cfClear.hidden = v.imagegen.fromEnv || !v.imagegen.accountId;
    if (!cfAcct.value) cfAcct.value = v.imagegen.accountId;
    setText(cfState, v.imagegen.fromEnv
      ? "Set by environment (CF_ACCOUNT_ID / CF_API_TOKEN)."
      : v.imagegen.ready ? "Workers AI is ready." : "Not set up: you can still upload pictures.");
    genBtn.disabled = !v.imagegen.ready;
    list.replaceChildren(...(v.items.length ? v.items.map(row) : [h("li", { class: "empty" }, "No custom items yet.")]));
  }

  async function load(): Promise<void> {
    try {
      apply(await api<ShopItemsView>("GET", "/economy/items"));
    } catch (err) {
      list.replaceChildren(h("li", { class: "empty" }, errorMessage(err)));
    }
  }

  renderIdeas();
  const el = h("section", { class: "panel" },
    h("h2", null, "Custom shop items"),
    h("p", { class: "small" }, "Make papers and badges with Cloudflare Workers AI. Players buy them like any other item; retired items stay with their owners."),
    h("details", { class: "si-cf", open: false },
      h("summary", null, "Cloudflare Workers AI"), cfState,
      h("p", { class: "small" }, "Cloudflare dashboard → AI → Workers AI → Use REST API: copy the account id and create a token with Workers AI permission."),
      cfForm),
    genForm, preview, publishForm,
    h("h3", null, "Items"), list);
  void view;
  return { el, load };
}
