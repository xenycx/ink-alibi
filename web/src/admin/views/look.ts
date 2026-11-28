import { AVATAR_STYLE_INFO, avatarDataUri, setAvatarStyle } from "../../avatars";
import { sound } from "../../audio";
import { SOUND_EVENTS, type AdminLook, type AnimationLevel, type SoundEvent, type SoundPackInfo } from "../../net/types";
import { api, apiUpload, ApiError, errorMessage } from "../api";
import { confirmDialog, h, icon, setText, toast, type View } from "../dom";

/** PackInfo as served: the server also sends versioned file URLs for previews. */
type PackInfo = SoundPackInfo & { urls?: Partial<Record<SoundEvent, string>> };
type Look = Omit<AdminLook, "packs"> & { packs: PackInfo[] };

const MAX_FILE = 512 * 1024;
const MAX_ZIP = 8 * 1024 * 1024;
const MAX_PACKS = 20;
const PREVIEW_SEEDS = ["Ada", "Basil", "Coco", "Dmitri", "Eko", "Fern"];

const EVENT_LABEL: Record<SoundEvent, string> = {
  join: "Player joins", leave: "Player leaves", start: "Game starts", reveal: "Prompt reveal",
  tick: "Timer tick (last seconds)", drawEnd: "Drawing ends", vote: "Vote cast", eliminated: "Player ejected",
  night: "Night falls", turn: "Your turn (One Canvas)", chat: "Chat message", win: "You win", lose: "You lose",
  click: "UI click",
};

const ANIMATIONS: [AnimationLevel, string, string][] = [
  ["off", "Off", "No decorative motion. Players with reduced motion get this anyway."],
  ["subtle", "Subtle", "Gentle transitions and avatar reactions."],
  ["lively", "Lively", "Bouncier reactions and celebrations."],
];

function fmtBytes(n: number): string {
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(0)} KiB`;
  return `${(n / 1024 / 1024).toFixed(1)} MiB`;
}

let uid = 0;
const nextId = (p: string): string => `${p}-${++uid}`;

/** "Look & sound": avatar style, animation level, active sound pack and pack management. */
export function lookView(): View {
  const status = h("span", { class: "muted small" }, "Loading…");
  const avatarPanel = h("section", { class: "panel", "aria-labelledby": "lk-av" });
  const animPanel = h("section", { class: "panel", "aria-labelledby": "lk-anim" });
  const soundPanel = h("section", { class: "panel", "aria-labelledby": "lk-snd" });
  const packsPanel = h("section", { class: "panel", "aria-labelledby": "lk-packs" });
  let alive = true;
  let state: Look | null = null;
  let syncPrefs: () => void = () => {};
  const player = new Audio();
  player.preload = "none";

  async function load(): Promise<void> {
    try {
      const l = await api<Look>("GET", "/look");
      if (!alive) return;
      render(l);
      setText(status, "");
    } catch (err) {
      setText(status, errorMessage(err));
    }
  }

  function render(l: Look): void {
    state = l;
    sound.setLook(l.look.sounds);
    setAvatarStyle(l.look.avatarStyle);
    renderAvatars(l);
    renderAnimation(l);
    renderSound(l);
    renderPacks(l);
  }

  async function saveLook(patch: Partial<{ avatarStyle: string; animation: AnimationLevel; soundPack: string }>, done: string): Promise<boolean> {
    try {
      const l = await api<Look>("POST", "/look", patch);
      if (alive) render(l);
      toast(done, "ok");
      return true;
    } catch (err) {
      toast(errorMessage(err), "error");
      if (state && alive) render(state); // put the controls back
      return false;
    }
  }

  // ---- avatars ----
  function renderAvatars(l: Look): void {
    const name = `lk-style-${++uid}`;
    const cards = l.avatarStyles.map((id) => {
      const info = AVATAR_STYLE_INFO.find((s) => s.id === id);
      const inputId = nextId("lk-style");
      const input = h("input", { type: "radio", name, id: inputId, value: id, checked: id === l.look.avatarStyle, class: "visually-hidden" });
      input.addEventListener("change", () => {
        if (input.checked) void saveLook({ avatarStyle: id }, `Avatar style set to ${info?.name ?? id}. Players see it right away.`);
      });
      const faces = h("span", { class: "lk-faces", "aria-hidden": "true" });
      for (const seed of PREVIEW_SEEDS) {
        const img = h("img", { class: "lk-face", alt: "", width: 40, height: 40, decoding: "async" });
        faces.appendChild(img);
        void avatarDataUri(id, seed).then((uri) => {
          if (uri.startsWith("data:image/")) img.src = uri;
        }).catch(() => img.classList.add("lk-face--missing"));
      }
      return h("label", { class: "lk-style", for: inputId },
        input,
        h("span", { class: "lk-style__head" },
          h("span", { class: "lk-style__name" }, info?.name ?? id),
          h("span", { class: "tag tag--accent lk-style__on" }, "Active")),
        faces,
        h("small", { class: "field__hint" }, info ? `License: ${info.license}` : id));
    });
    avatarPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "lk-av" }, "Avatar style"),
        h("span", { class: "muted small" }, "Each player keeps their own seed; the style applies to everyone.")),
      h("fieldset", { class: "lk-styles" }, h("legend", { class: "visually-hidden" }, "Avatar style"), cards));
  }

  // ---- animation ----
  function renderAnimation(l: Look): void {
    const name = `lk-anim-${++uid}`;
    const hint = h("small", { class: "field__hint" });
    const seg = h("div", { class: "seg lk-seg", role: "radiogroup", "aria-label": "Animation level" });
    for (const [v, label, desc] of ANIMATIONS) {
      const id = nextId("lk-anim");
      const input = h("input", { type: "radio", name, id, value: v, checked: v === l.look.animation });
      input.addEventListener("change", () => {
        if (!input.checked) return;
        setText(hint, desc);
        void saveLook({ animation: v }, `Animation set to ${label.toLowerCase()}.`);
      });
      seg.append(input, h("label", { for: id }, label));
      if (v === l.look.animation) setText(hint, desc);
    }
    animPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "lk-anim" }, "Animation")),
      seg, hint);
  }

  // ---- active pack + local preview volume ----
  function renderSound(l: Look): void {
    const selId = nextId("lk-pack");
    const sel = h("select", { id: selId },
      h("option", { value: "builtin" }, "Built-in (synthesised)"),
      l.packs.map((p) => h("option", { value: p.id }, `${p.name} (${p.files.length}/${SOUND_EVENTS.length} sounds)`)));
    sel.value = l.look.sounds.pack;
    sel.addEventListener("change", () => {
      const label = sel.selectedOptions[0]?.textContent ?? sel.value;
      void saveLook({ soundPack: sel.value }, `Sound pack set to ${label}. Missing events use the built-in sounds.`);
    });

    const muteId = nextId("lk-mute");
    const mute = h("input", { type: "checkbox", id: muteId, checked: sound.muted });
    mute.addEventListener("change", () => sound.setMuted(mute.checked));
    const volId = nextId("lk-vol");
    const vol = h("input", { type: "range", id: volId, min: 0, max: 100, step: 5, value: Math.round(sound.volume * 100) });
    vol.addEventListener("input", () => sound.setVolume(Number(vol.value) / 100));
    syncPrefs = () => {
      mute.checked = sound.muted;
      if (document.activeElement !== vol) vol.value = String(Math.round(sound.volume * 100));
    };

    const builtinRows = SOUND_EVENTS.map((ev) =>
      h("li", { class: "lk-chip" },
        playButton(ev, () => previewBuiltin(ev)),
        h("span", null, EVENT_LABEL[ev])));

    soundPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "lk-snd" }, "Sound")),
      h("div", { class: "field field--inline" }, h("label", { for: selId }, "Active pack"), sel),
      h("p", { class: "note" }, "Players can mute sounds and set their own volume. Events a custom pack doesn't cover use the built-in sound."),
      h("div", { class: "row row--wrap" },
        h("div", { class: "check" }, mute, h("label", { for: muteId }, "Mute previews in this browser")),
        h("div", { class: "field field--inline lk-vol" }, h("label", { for: volId }, "Preview volume"), vol)),
      h("h3", { class: "lk-sub" }, "Built-in sounds"),
      h("ul", { class: "lk-chips" }, builtinRows));
  }

  function playButton(ev: SoundEvent, fn: () => void, label = "Play"): HTMLButtonElement {
    return h("button", {
      type: "button", class: "btn btn--sm btn--ghost btn--icon", "aria-label": `${label}: ${EVENT_LABEL[ev]}`, title: label,
      on: { click: fn },
    }, icon("play"));
  }

  function previewBuiltin(ev: SoundEvent): void {
    if (sound.muted) {
      toast("Previews are muted in this browser. Untick “Mute previews” to listen.", "info");
      return;
    }
    // Play the builtin version even while a custom pack is active.
    const active = state?.look.sounds;
    sound.unlock();
    sound.setLook({ pack: "builtin", version: 0, files: {} });
    sound.play(ev);
    if (active) sound.setLook(active);
  }

  function previewFile(url: string): void {
    if (sound.muted) {
      toast("Previews are muted in this browser. Untick “Mute previews” to listen.", "info");
      return;
    }
    if (!url.startsWith("/sounds/")) return;
    player.pause();
    player.src = url;
    player.volume = sound.volume;
    void player.play().catch(() => toast("This browser can't play that file.", "error"));
  }

  // ---- pack management ----
  function renderPacks(l: Look): void {
    const nameId = nextId("lk-new");
    const nameIn = h("input", { id: nameId, type: "text", maxlength: 40, autocomplete: "off", placeholder: "e.g. Retro arcade", required: true });
    const createBtn = h("button", { type: "submit", class: "btn btn--primary", disabled: l.packs.length >= MAX_PACKS }, icon("plus"), "Create pack");
    const form = h("form", { class: "row row--wrap" },
      h("div", { class: "field field--inline" }, h("label", { for: nameId }, "New pack"), nameIn), createBtn);
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      const name = nameIn.value.trim();
      if (!name) {
        nameIn.focus();
        return;
      }
      createBtn.disabled = true;
      try {
        const r = await api<{ id: string }>("POST", "/sounds/packs", { name });
        nameIn.value = "";
        toast(`Pack “${name}” created (id ${r.id}). Upload sounds below.`, "ok");
        await load();
      } catch (err) {
        toast(err instanceof ApiError && err.code === "bad_name" ? "Pack names are 1–40 characters." : errorMessage(err), "error");
      } finally {
        createBtn.disabled = (state?.packs.length ?? 0) >= MAX_PACKS;
      }
    });

    const cards = l.packs.map((p) => packCard(p, l));
    packsPanel.replaceChildren(
      h("div", { class: "panel__head" }, h("h2", { id: "lk-packs" }, "Sound packs"),
        h("span", { class: "muted small" }, `${l.packs.length} / ${MAX_PACKS} packs`)),
      h("p", { class: "note" }, "MP3, OGG or WAV, up to 512 KiB per sound and 10 MiB per pack. A zip may hold files named after the events (join.mp3, tick.ogg, …) at its top level."),
      form,
      cards.length ? h("div", { class: "lk-packs" }, cards) : h("p", { class: "empty" }, "No custom packs yet. The built-in sounds are used."));
  }

  function packCard(p: PackInfo, l: Look): HTMLElement {
    const active = l.look.sounds.pack === p.id;
    const filled = new Set(p.files);

    const zipIn = h("input", { type: "file", accept: ".zip,application/zip", class: "visually-hidden", tabindex: -1 });
    const zipBtn = h("button", { type: "button", class: "btn btn--sm" }, "Upload zip…");
    zipBtn.addEventListener("click", () => zipIn.click());
    zipIn.addEventListener("change", async () => {
      const f = zipIn.files?.[0];
      zipIn.value = "";
      if (!f) return;
      if (f.size > MAX_ZIP) {
        toast(errorMessage(new ApiError(413, "too_large")), "error");
        return;
      }
      zipBtn.disabled = true;
      try {
        const r = await apiUpload<{ added: string[]; skipped: string[] }>("POST", `/sounds/packs/${encodeURIComponent(p.id)}/zip`, f, "application/zip");
        const skipped = r.skipped.length ? ` Ignored: ${r.skipped.slice(0, 5).join(", ")}${r.skipped.length > 5 ? "…" : ""}.` : "";
        toast(`Added ${r.added.length} sound${r.added.length === 1 ? "" : "s"} to “${p.name}”.${skipped}`, "ok");
        await load();
      } catch (err) {
        toast(errorMessage(err), "error");
      } finally {
        zipBtn.disabled = false;
      }
    });

    const delPack = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Delete pack");
    delPack.addEventListener("click", async () => {
      const body = active
        ? "It's the active pack: players switch to the built-in sounds. The files are removed from the server."
        : "Its sound files are removed from the server.";
      if (!(await confirmDialog({ title: `Delete “${p.name}”?`, body, confirm: "Delete pack", danger: true }))) return;
      delPack.disabled = true;
      try {
        const nl = await api<Look>("DELETE", `/sounds/packs/${encodeURIComponent(p.id)}`);
        toast(`Pack “${p.name}” deleted.`, "ok");
        if (alive) render(nl);
      } catch (err) {
        toast(errorMessage(err), "error");
        delPack.disabled = false;
      }
    });

    const rows = SOUND_EVENTS.map((ev) => {
      const has = filled.has(ev);
      const url = p.urls?.[ev];
      const fileIn = h("input", { type: "file", accept: ".mp3,.ogg,.wav,audio/mpeg,audio/ogg,audio/wav", class: "visually-hidden", tabindex: -1 });
      const up = h("button", { type: "button", class: "btn btn--sm" }, has ? "Replace…" : "Upload…");
      up.setAttribute("aria-label", `${has ? "Replace" : "Upload"} sound: ${EVENT_LABEL[ev]}`);
      up.addEventListener("click", () => fileIn.click());
      fileIn.addEventListener("change", async () => {
        const f = fileIn.files?.[0];
        fileIn.value = "";
        if (!f) return;
        if (f.size > MAX_FILE) {
          toast(errorMessage(new ApiError(413, "too_large")), "error");
          return;
        }
        up.disabled = true;
        try {
          const nl = await apiUpload<Look>("PUT", `/sounds/packs/${encodeURIComponent(p.id)}/${ev}`, f);
          toast(`${EVENT_LABEL[ev]}: sound saved.`, "ok");
          if (alive) render(nl);
        } catch (err) {
          toast(errorMessage(err), "error");
          up.disabled = false;
        }
      });
      const actions: Node[] = [fileIn, up];
      if (has && url) actions.unshift(playButton(ev, () => previewFile(url)));
      else actions.unshift(playButton(ev, () => previewBuiltin(ev), "Play built-in"));
      if (has) {
        const del = h("button", { type: "button", class: "btn btn--sm btn--danger-ghost" }, "Remove");
        del.setAttribute("aria-label", `Remove sound: ${EVENT_LABEL[ev]}`);
        del.addEventListener("click", async () => {
          if (!(await confirmDialog({ title: `Remove “${EVENT_LABEL[ev]}” from ${p.name}?`, body: "Players hear the built-in sound for this event instead.", confirm: "Remove sound", danger: true }))) return;
          del.disabled = true;
          try {
            const nl = await api<Look>("DELETE", `/sounds/packs/${encodeURIComponent(p.id)}/${ev}`);
            toast(`${EVENT_LABEL[ev]}: sound removed.`, "ok");
            if (alive) render(nl);
          } catch (err) {
            toast(errorMessage(err), "error");
            del.disabled = false;
          }
        });
        actions.push(del);
      }
      return h("tr", null,
        h("td", null, h("span", { class: "lk-ev" }, EVENT_LABEL[ev]), " ", h("span", { class: "mono muted small" }, ev)),
        h("td", null, has ? h("span", { class: "tag tag--ok" }, "Custom") : h("span", { class: "tag tag--muted" }, "Built-in")),
        h("td", { class: "actions-col" }, h("div", { class: "row-actions" }, actions)));
    });

    return h("article", { class: "lk-pack", "aria-label": `Sound pack ${p.name}` },
      h("div", { class: "panel__head" },
        h("h3", { class: "lk-sub" }, p.name, " ", h("span", { class: "mono muted small" }, p.id)),
        h("div", { class: "row" },
          active ? h("span", { class: "tag tag--accent" }, "Active") : null,
          h("span", { class: "muted small" }, `${p.files.length}/${SOUND_EVENTS.length} sounds · ${fmtBytes(p.bytes)}`))),
      h("div", { class: "row row--wrap" }, zipBtn, zipIn, delPack),
      h("table", { class: "table" },
        h("thead", null, h("tr", null, h("th", { scope: "col" }, "Event"), h("th", { scope: "col" }, "Sound"), h("th", { scope: "col" }, h("span", { class: "visually-hidden" }, "Actions")))),
        h("tbody", null, rows)));
  }

  const offSound = sound.onChange(() => syncPrefs());

  const el = h("div", { class: "page" },
    h("header", { class: "page__head" }, h("h1", null, "Look & sound"),
      h("div", { class: "row" }, status,
        h("button", { type: "button", class: "btn btn--ghost", on: { click: () => void load() } }, icon("refresh"), "Refresh"))),
    avatarPanel,
    h("div", { class: "server-cols" }, animPanel, soundPanel),
    packsPanel);
  void load();
  return {
    el,
    destroy() {
      alive = false;
      offSound();
      player.pause();
      player.removeAttribute("src");
    },
  };
}
